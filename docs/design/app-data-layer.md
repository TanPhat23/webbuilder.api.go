# App data layer (draft)

Status: **draft; milestone 0 (the isolation spike) is implemented in `internal/appdata`.** Nothing
beyond M0 is built. Statements about the current code were checked on 2026-12-11. The Postgres
behaviour under a transaction-mode pooler was verified by the M0 tests on Postgres 17 and PgBouncer
1.26.1 (section 12); it has not been run against a production-like host.

## 1. Goal

Let a user build software, not only websites, with the editor: define their own tables, relate them,
query them from the UI without code, protect them with permissions, and later attach server logic and
payments on top. A shop, a CRM and an inventory tool are templates on this layer, not special features.

Three kinds of user must be served by one core:

- **Non-technical creators** (internal tools): templates, generated screens, no SQL visible.
- **Business owners** (shops, portals): the same layer plus payments, orders and inventory.
- **Developers**: the same layer with escape hatches (code mode, raw SQL, their own database).

### Non-goals for this document

- Server-side actions and triggers, and the payment provider interface. They sit on top of this layer
  and get their own documents. This layer only has to leave room for them (section 9).
- Replacing the CMS. It stays for content (blog, marketing pages).
- Realtime collaboration on app data. Editor realtime (Redis documents) is unrelated and unchanged.

## 2. What exists today

- **CMS v2:** `ContentType` / `ContentField` / `ContentItem`. Item values live in a `Data` JSONB column.
  The public list endpoint sorts only by a fixed whitelist of columns, and each list query joins
  `ContentType` and `Project` and preloads `FieldValues.Field`. No JSON indexes were found in the
  migrations. This is why it is not a base for transactional data (stock, orders, price filters).
- **Access policy:** four operations, each with a mode of `none`, `public`, `authenticated`, `owner`
  or `roles` (plus a role list). Items carry a `SiteUserId`. The new layer keeps these modes.
- **Site users:** per-project auth through Supabase (OAuth, magic link), configured in
  `Project.AuthConfig`. App users are not rows in our database.
- **Workflows:** `EventWorkflow` (canvas and handlers as JSONB) linked to elements through
  `ElementEventWorkflow`. It appears to be UI-event logic. Whether anything runs it server-side was
  not verified.
- **Database access:** the API talks to Postgres through PgBouncer in **transaction mode**, using
  pgx's simple protocol (`PreferSimpleProtocol`). Migrations use goose and run under an advisory lock.
  This matters: session state (`SET search_path`, `SET ROLE`) does not survive between statements
  unless it is set inside the same transaction.
- **Secrets:** an AES-256-GCM `SecretBox` with a single key, no key versioning. See
  `docs/integration-encryption-key.md`.

## 3. Decisions

### D1. Where app data lives: real tables, in a separate database, one schema per app

Rejected: **JSONB generic tables** (the CMS approach): slow filtering, no real constraints, unsafe
stock updates. Rejected: **shared physical tables with an `AppId` column**: cannot give each app its
own typed columns without falling back to JSONB or EAV.

Chosen: each app gets a Postgres schema `app_<id>` holding ordinary typed tables with foreign keys,
constraints and indexes.

The app data goes in a **separate database (and cluster)** from the platform database (`Project`,
`Element`, users, billing). Reasons: a runaway user query must not starve the editor, backups and
retention differ, and a tenant-data incident must not reach platform tables. Config:
`APPDATA_DATABASE_URL`, independent of `DATABASE_URL`.

Every project records a `DataShardId` from day one (initially always `0`). Tens of thousands of apps
means hundreds of thousands of relations in one catalog, which slows `pg_dump`, autovacuum and
planning. Sharding across clusters is then a mapping change, not a rewrite.

### D2. Isolation: one database role per app, set per transaction

- Each app has a role `app_<id>` with `USAGE` on its own schema and DML on the tables in it, and nothing
  else (`NOLOGIN`, `NOINHERIT`, nothing granted to `PUBLIC`, no access to other schemas). It does **not** get
  `CREATE`: tables are created by the migrator role, so the app role does not own them, and row-level
  security applies to it without `FORCE`. Default privileges grant the app role DML on future tables
  created by the migrator. This needs PostgreSQL 16 or later (`GRANT ... WITH INHERIT FALSE, SET TRUE`).
- The API connects as one pooled login role that is a member of every app role, with no privileges of its own
  (`NOINHERIT`, or on Postgres 16+ `GRANT app_<id> TO api_login WITH INHERIT FALSE, SET TRUE`). For each request it
  opens a transaction and runs, with `SET LOCAL` so it is scoped to that transaction and safe behind a
  transaction-mode pooler:

  ```sql
  SET LOCAL ROLE app_<id>;
  SET LOCAL search_path = app_<id>;
  SET LOCAL statement_timeout = '5s';
  SET LOCAL lock_timeout = '3s';
  SELECT set_config('app.user_id', $1, true), set_config('app.roles', $2, true);
  ```

- Generated SQL still schema-qualifies every identifier, so isolation never depends on `search_path`.
- Limits per app are enforced **in the API**, not by Postgres: a concurrency cap per app (a semaphore),
  a result-size cap, and the `SET LOCAL` timeouts above. Postgres `CONNECTION LIMIT` and `ALTER ROLE ... SET`
  do not help here: the first counts login connections, and the second applies at login, while every request
  shares the pooled login role and only switches role with `SET LOCAL ROLE`.
- Each request also sets `SET LOCAL application_name = 'app_<id>'`, so `pg_stat_activity` and slow-query logs
  show which app a query belongs to.

This is the highest-risk assumption in the design (section 12, M0).

### D3. Names: validated slugs are the physical names

Tables and columns use user-visible names constrained to `^[a-z][a-z0-9_]{0,40}$`, checked against a
reserved-word list, and always quoted in generated SQL. No identifier is ever built from unvalidated
input. A rename is `ALTER ... RENAME` (metadata-only in Postgres). Developers, and the bring-your-own
database case (D9), see the same names the UI shows. Display labels are separate metadata.

### D4. Metadata is the source of truth; the physical schema is derived

The platform database holds the definition of each app (section 4). Editing a table in the designer
produces a **diff**, which is compiled into migration steps and applied to the app schema, and each
applied step is recorded in a per-app ledger with its SQL and checksum. No schema change happens any
other way.

### D5. Permissions are enforced by Postgres row-level security, generated from the rules

The four-operation access policy of each table is compiled into RLS policies on that table, using the
session values from D2:

| Mode | Policy predicate |
|---|---|
| `none` | no policy (denied) |
| `public` | `true` |
| `authenticated` | `current_setting('app.user_id', true) <> ''` |
| `owner` | `owner_id = current_setting('app.user_id', true)` |
| `roles` | `string_to_array(current_setting('app.roles', true), ',') && ARRAY[...]` |

The app role is not the table owner and tables use `FORCE ROW LEVEL SECURITY`, so no code path can
skip the rules by mistake. The API layer does not re-implement them. The owner-only editing path (the
person building the app) uses the same role but a separate `app.is_builder` setting that a policy can
allow. Cross-database foreign keys to site users do not exist; `owner_id` is a plain text column that
holds the site user id.

### D6. End-user queries are structured, never raw SQL

`POST /apps/:id/query` and `/apps/:id/mutate` accept JSON: a filter tree, sort, field selection,
one-level relation expansion, aggregates, and keyset or offset pagination. A query builder compiles it
to parameterized SQL against known columns from the metadata. Unknown columns and operators are
rejected. The page code hook (`useTable(...)`) and the generated CRUD screens call these endpoints.

Developers may get a raw-SQL endpoint later, available only to the app's builders and never to visitors. It
**cannot** run on the shared pooled login role: any session that can run `SET ROLE app_x` can also run
`RESET ROLE` or `SET ROLE app_other`, which would break isolation. Raw SQL therefore needs its own login per
app (`app_<id>_login`, member of nothing else), reached through a separate pooler pool. Until that exists,
there is no raw SQL (open question 2). The structured query path is safe on the shared role because the user
never supplies SQL text, only parameters.

### D7. Migrations are classified by risk

| Class | Examples | Behaviour |
|---|---|---|
| Safe | create table, add nullable column, rename, add index | applied directly; indexes use `CONCURRENTLY` (outside a transaction) |
| Guarded | add `NOT NULL`, add unique, widen a type | pre-check against the data first; fail with the offending row count |
| Destructive | drop column or table, narrow a type | require confirmation, show affected row count, and move to `_trash_<name>_<ts>` for 7 days before the real drop |

All DDL runs with `lock_timeout` and a bounded retry, so a schema change cannot queue behind a long
query and block the app.

### D8. Relationship to the CMS

The CMS is unchanged and keeps serving content. There is no automatic migration. A later tool can
convert a collection into a table. New commerce and app templates build on tables only.

### D9. A `DataSource` interface, so hosted and bring-your-own are the same thing

```go
type DataSource interface {
    Introspect(ctx) (Schema, error)
    Query(ctx, Query, Session) (Rows, error)
    Mutate(ctx, Mutation, Session) (Result, error)
    Migrate(ctx, []Step) error   // may be unsupported on external sources
}
```

Phase 1 ships one implementation (hosted). Phase 3 adds an external Postgres source: it introspects
existing tables into metadata, treats migrations as opt-in, stores credentials with the `SecretBox`,
and must handle SSRF (an allowlist, no private ranges), read-only roles by default, and connection
limits. The interface exists from the start so nothing else needs to change later.

## 4. Metadata model

Changed from the first draft: the desired schema and the migration ledger live **in the app database**, in
an `appmeta` schema that no app role can see, not in the platform database. PostgreSQL DDL is transactional,
so a schema change and its ledger entry commit or roll back together, and moving an app to another host
moves its metadata with it. The platform database keeps only the project-to-data-source mapping
(`AppDataSource`: project, shard, kind, and for an external source an encrypted connection secret).

| Object (in `appmeta`) | Columns |
|---|---|
| `apps` | `project_id` (key), `schema` (JSON document of every table, column, index and relation), `version`, `updated_at` |
| `migrations` | `project_id`, `version`, `class`, `steps` (the SQL actually run), `checksum`, `applied_at` |

The schema document gives every table, column and index a stable 32-hex ID, so a rename can be told apart
from a drop plus an add, and generated constraint and index names (`uq_`, `fk_`, `ck_`, `ix_` plus the ID)
do not change when something is renamed.

Every generated table gets `id uuid primary key default gen_random_uuid()`, `created_at`, `updated_at` and
`owner_id text`, which user columns cannot redefine, and starts with row-level security enabled and **no
policy**, so a new table is private until access rules are generated for it.

Column types: `text` (optional max length), `longtext`, `int`, `bigint`, `decimal(p,s)`, `money` (`bigint`
minor units, with the currency fixed per column in its config), `bool`, `date`, `timestamptz`, `uuid`,
`json`, `enum` (text plus a CHECK, so changing the values never needs a type migration), `file` (a text
reference to stored media), and `relation` (a `uuid` foreign key to another table's `id`, with
restrict, cascade or set-null on delete, and an automatic index on the key). Many-to-many is a user-made
join table with two relations.

## 5. API surface (sketch)

- `GET/POST/PATCH/DELETE /projects/:id/data/tables[/...]`: designer operations. These produce diffs;
  `POST .../migrations/preview` returns the classified steps and row counts, `.../apply` runs them.
- `POST /apps/:id/query`, `POST /apps/:id/mutate`: end-user data access (D6).
- `POST /apps/:id/sql`: builders only.

## 6. Editor and runtime

- A **table designer** (columns, relations, access) and a **data grid** for editing rows.
- **Generated CRUD screens** (list, detail, form) from a table's metadata, written as ordinary elements
  so they stay editable.
- A `useTable` hook in `site-runtime` calling the query endpoint. It must work on the sites origin and
  must not rely on the editor context.
- The public render path stays free of editor imports (the architecture rules already enforce this).

## 7. Limits (initial, to be revisited with pricing)

100 tables per app, 100 columns per table, 5,000 rows per response, `statement_timeout` 5 s for
visitors and 30 s for builders, per-role connection limit, and per-app request rate limits.

## 8. Backup and recovery

Cluster-level point-in-time recovery. A per-app logical export (`pg_dump -n app_<id>`) for user
exports and for moving an app between shards. The 7-day `_trash_` window covers user mistakes.

## 9. Room left for what comes next

- **Server actions** run inside one transaction through the same session setup (D2), so they obey the
  same permissions and can use `SELECT ... FOR UPDATE` and atomic stock updates.
- **Payments**: orders and payments are ordinary tables in a shop template, with a unique constraint on
  the provider event id for idempotent webhooks. The provider interface is a separate document.
- **Secrets** for integrations reuse the `SecretBox`, which needs key versioning before it holds
  payment credentials.

## 10. Risks

- **Isolation bugs are the worst possible bug here.** A cross-tenant read is a data breach. Mitigation:
  role-per-app, RLS with `FORCE`, schema-qualified SQL, and a dedicated adversarial test suite (section 11).
- **Catalog growth and noisy neighbours** at scale: shard id from day one, per-role limits.
- **Pooler behaviour:** `SET LOCAL ROLE` under PgBouncer transaction mode is assumed to work and has not
  been tested here.
- **DDL on live apps** can lock tables: bounded `lock_timeout`, risk classes (D7).
- **Scope.** This is a platform, not a feature. Phase 1 below is deliberately only the data layer.

## 11. Testing

- A Postgres **service container in CI**. The Go CI added on 2026-12-10 runs `go test` without a
  database, so none of this can be tested there yet.
- **Isolation tests:** with two apps, every query and mutation path, including malformed filters and
  every column type, must fail to read or write the other app. This suite gates every merge touching
  this area.
- Migration tests against real Postgres for each class in D7, including a concurrent-lock case.
- Query builder fuzzing: random filter trees must always produce parameterized SQL.

## 12. Plan

- **M0, spike (done, see results below):** create an app schema and role, run `SET LOCAL ROLE` plus RLS
  through PgBouncer in transaction mode. **Exit:** it works, or this design changes (the fallback is
  schema-qualified SQL with API-enforced permissions, and no RLS).
- **M1, metadata and migrations:** the tables in section 4, the diff engine, risk classes, the ledger.
- **M2, query and permissions:** the structured query builder, RLS generation, the isolation suite.
- **M3, editor:** table designer, data grid, generated CRUD screens, `useTable`.
- **M4, first template:** a shop schema (products, variants, inventory, orders, payments) built entirely
  on M1 to M3, as the proof that the layer is enough.

Phases after this: server actions and the payment interface, then bring-your-own database (D9).

### M2 results

`access.go` (rules and policy generation), `query.go` (structured queries), `mutate.go` (insert, update,
delete and the runners).

- Access modes are compiled to row-level security policies per operation. `none` is not "no policy": it is
  a policy that admits builders only, because with no policy at all row-level security would also lock out
  the people who build the app. The zero `Access` therefore opens nothing. Changing a table's access is a
  safe step that drops and recreates its four policies in the same transaction as the rest of the change.
- Queries are structured (table, select, filter tree, sort, limit, expand, count), never SQL. Every table
  and column name is resolved against the stored schema, every value is coerced to its column's type, and
  values travel only as parameters. Limits: 1000 rows per page, filters nest 8 deep with at most 50
  conditions, 100 values in an `in`. `contains`/`starts_with`/`ends_with` escape `%`, `_` and `\`.
  Pages are ordered by the requested sort and then `id`, so they do not overlap.
- Mutations never accept `id`, timestamps or `owner_id` from the client; `owner_id` is taken from the
  session. An update or delete without a filter is refused. A row another user owns is not an error: it is
  simply not visible, so the statement affects zero rows.

### API and configuration

Builder routes (all under `/api/v1/projects/:projectid/app-data`, behind the project permission check,
`cms:view` to read and `cms:edit` to change): `GET /schema`, `POST /schema/plan`, `PUT /schema`
(`{schema, expectedVersion, confirmDestructive}`), `POST /query`, `POST|PATCH|DELETE /tables/:table/rows[/:id]`.
Builders act with `IsBuilder` set, so they pass every row policy, including tables nobody has opened.
Responses: 400 invalid input, 403 refused by a policy, 404 row not found or not visible (the same answer on
purpose), 409 `version_conflict` or `needs_confirmation` (with the plan), 422 `data_conflict` (a pre-check
found rows that break the change), 503 when no app database is configured. Plans are returned as class,
kind, description and affected rows, never as SQL. Unrecognized errors are logged and shown generically.

Environment (all optional; without `APP_DATABASE_URL` the routes answer 503):

| Variable | Meaning |
|---|---|
| `APP_DATABASE_URL` | Owner connection of the app database; used for migrations only (pool of 5). |
| `APP_DATABASE_POOLED_URL` | The low-privilege login through the pooler; used for all app data (pool of 20). Falls back to the owner URL, which is only acceptable in development. |
| `APP_DATABASE_LOGIN_ROLE` | The login's role name; default `api_login`. |

Visitor routes, for published sites, under `/api/v1/public/projects/:projectId/app-data`: `POST /query` and
`POST|PATCH|DELETE /tables/:table/rows[/:id]`. The visitor is identified the way the public collections already
do it: an assertion signed by the sites app (`X-Site-User-Assertion`) or the visitor's own Supabase token
(`X-Site-Auth-Token`), verified against the project's auth configuration. Their user id and roles become the
session; `IsBuilder` is never set on this path, and nothing in a request body can change the session.
Credentials that are present but do not verify get 401 rather than being treated as anonymous, so an expired
token cannot silently make rows disappear from a page. Each app may have 25 requests in flight at once (429
with `Retry-After` beyond that), request bodies are capped at 256 KB, and `expand` reads the linked row under
the same role, so a closed table stays closed. Row-level security is per row, not per column: a value that
visitors must never see belongs in a table they cannot read.

**Known limits of row policies (found while designing the shop template):**
- One mode per operation, so "customer sees own orders, staff see all" needs the combined `owner_or_roles`
  mode, which exists for this.
- A policy sees the row, not the request: there are no conditions such as "only published products". A
  draft/published split needs a row condition (a later addition) or two tables.
- An insert returns the new row, and PostgreSQL only returns rows the role may read. A table that anyone may
  add to but only owners may read therefore refuses anonymous inserts. Guest checkout needs a server action
  (which can also compute prices, so a client cannot choose them); until those exist, order creation should
  require sign-in, and prices written by a client must not be trusted.

### M1 results

Code: `schema.go` (model and validation), `sqlgen.go`, `diff.go` (steps and risk classes), `apply.go`
(`Migrator`: `Plan`, `Apply`, `PurgeTrash`). Everything that touches the database goes through GORM
(`*gorm.DB`), like the rest of the service, using `Exec` and `Raw` for the generated SQL, because user-defined
tables cannot be GORM models. Each call runs on a session with GORM's logger off: its default logger prints
statements with their parameter values on errors, which would put visitors' data in the logs
(`TestFailedStatementsAreNotLogged` fails if that is switched back on).

- `Plan` is a real dry run: it applies every step inside a transaction and rolls it back, so the pre-checks
  and the affected-row counts of destructive steps reflect the actual data.
- Classes: **safe** (new objects, renames, loosening), **guarded** (pre-check against the data first, or a
  table rewrite: required column without default, `NOT NULL`, unique, tighter enum or length, int to bigint),
  **destructive** (drop column or table: moved to `_trash_<unix>_<name>`, constraints and indexes dropped,
  data kept, requires `ConfirmDestructive`, purged by `PurgeTrash` after the trash period).
- Unsupported edits (changing a type other than int to bigint or text to longtext, narrowing a decimal,
  changing a currency or a relation's target) are rejected with `ErrUnsupportedChange` instead of guessed.
- Concurrency: a per-app advisory lock plus an expected-version check; of eight simultaneous edits of the same
  version exactly one applies and seven get `ErrVersionConflict`. `lock_timeout` is 3 s with a bounded retry.
- A failing step rolls back everything before it, including the tables it had already created.
- Generated SQL never carries user text other than validated names and quoted literals: names are slugs
  (`^[a-z][a-z0-9_]{0,40}$`, not reserved), defaults are rendered from typed values, and characters GORM treats
  specially (`?`, `@`) in values are tested to arrive intact.

Found while testing: PgBouncer in transaction mode does **not** reset a server connection between clients, so
a session-level `SET ROLE` that is committed stays on it and the next client acts as that role. The test that
documents the raw-SQL escape originally did exactly that and poisoned the pool for later tests. It now rolls
back. In production this is one more reason raw builder SQL must not share the pooled login.

### M0 results

Code: `internal/appdata` (`Provision`, `WithApp`, name validation). Tests: `isolation_test.go`, run
against `compose.test.yml` (Postgres 17, PgBouncer 1.26.1 in transaction mode, pool size 5, the API
connecting as a non-superuser `api_login`). They also run in the Go CI.

Verified:

- An app's role can read and write its own tables, and gets `permission denied` (42501) for `SELECT`,
  `INSERT`, `DELETE` and `CREATE TABLE` in another app's schema, and for `CREATE TABLE` in its own.
- Under 100 concurrent requests alternating between two apps on a 5-connection pool, every request saw its
  own role, `search_path`, `app.user_id` and `application_name`, and plain statements afterwards saw none of
  that state.
- Row-level security driven by `app.user_id`, `app.roles` and `app.is_builder` works: owners see only their
  rows, anonymous sees none, builders see all, and a forged-owner insert is rejected by the policy.
- `statement_timeout` set with `SET LOCAL` cancels a slow query (57014).
- Provisioning is idempotent and safe under 8 concurrent calls.
- The tests can fail: replacing `SET LOCAL ROLE` with a session-level `SET ROLE` is caught by the leak test,
  and removing the role switch is caught by the isolation and RLS tests. A session-level `SET` also leaves
  stale state on PgBouncer's server connections for other clients until the pooler restarts, so nothing
  in this layer may ever use session-level settings.
- Limitation, recorded as a test: a session that may run arbitrary SQL on the shared login can `RESET ROLE`
  and leave its app. `WithApp` is only for SQL we generate.

The same 11 tests also pass against the real Railway Postgres 18.7 (SSL, non-superuser `api_login`), reached
directly through a temporary public proxy that was deleted afterwards. That run did **not** go through a
pooler: no PgBouncer sits in front of the app database yet, so pooler behaviour is covered only by the local
PgBouncer 1.26.1 run.

Not measured: query overhead of the role switch, behaviour through a PgBouncer on Railway, and thousands of
schemas.

## 13. Open questions

1. ~~Which Postgres host?~~ Decided for now: a second Railway Postgres service in the production
   environment (currently named `Postgres-FxIx`, Postgres 18, one replica, no HA or PITR, no public proxy).
   This is a prototype and may move to self-hosting; nothing in `internal/appdata` depends on Railway, only
   on a connection URL. Still open: PITR, a PgBouncer in front of it, and the per-app nightly dumps.
2. Do we expose raw SQL to builders at all in phase 1, or only after the isolation suite is mature?
3. Plan limits and pricing (rows, tables, requests).
4. Soft delete by default, or opt in per table?
5. Do app users need to be queryable as a table (a profile table keyed by site user id), and who owns
   that mapping?
6. Do we need regional data placement (for example data kept in Vietnam)?

## 14. Payments with payOS (research, December 2026)

Read from payOS's own pages (payos.vn/docs, the API reference, the signature and webhook pages, the FAQ and the developer program). Nothing here has been tried against a real payOS account.

What is documented:

- A payment link is `POST https://api-merchant.payos.vn/v2/payment-requests` with the headers `x-client-id` and `x-api-key`. Required body fields: integer `orderCode`, integer `amount`, `description`, `returnUrl`, `cancelUrl` and a `signature`. The request signature is HMAC-SHA256 (hex) with the channel's checksum key over `amount=..&cancelUrl=..&description=..&orderCode=..&returnUrl=..`.
- A webhook carries a `signature`: HMAC-SHA256 with the checksum key over the `data` object, keys sorted alphabetically, joined as `key=value` with `&`, null and undefined as empty strings. The server answers 2xx to acknowledge. The two sample signatures on the webhook page and the signature page differ for the same data, so check against the official SDK before trusting either.
- The only currency is VND, paid by Napas bank transfer (VietQR). No cards, wallets or foreign currencies were found.
- There is no refund endpoint. Cancel only works on unpaid links. Refunds are the merchant's own bank transfer.
- No fee schedule is published on the pages read. Errors mention "packages", so plans exist.

What this means for the design:

- **One payOS channel per shop owner.** Each integration has its own client id, API key and checksum key, and the webhook URL is set per channel. No sub-merchant or marketplace model is documented, and the `x-partner-code` is affiliate attribution only. The platform therefore stores each owner's three credentials (encrypted, like the existing integration keys) and must not pool payments into one platform account without confirming the model with payOS.
- **Prices must be computed on the server.** An order's total and its `orderCode` are made by a server action that reads product prices from the app database, never from the page. This is the server-actions work that does not exist yet.
- **The webhook is the source of truth for "paid".** The `returnUrl` page only displays; marking an order paid happens in the webhook handler after the signature checks out, using a constant-time comparison, and matching amount and order code against the stored order. Payment status must be settable only by that handler, not by a visitor or by staff through the open mutation route (today `orders.status` is staff-writable, which is fine for shipping, not for marking paid).
- **Replay and duplicates:** the docs state no timestamp or retry rules, so the handler must be idempotent on `orderCode`.
- **Shop owners need to know:** VND only, bank transfer only, refunds are manual, and fees were not found.

Open: confirm the fee plans, whether a platform may hold many merchants' channels under one partner agreement, and the right `orderCode` range, by asking payOS directly or by opening a test channel.
