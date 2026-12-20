# WebBuilder Go API — Modular Monolith Architecture Spec

Status: **Draft for approval** (2026-12-11)  
Scope: `webbuilder.api.go` — all 3 phases end-to-end, keeping `/api/v1` 100% backward-compatible for `webbuilderv2` (editor & sites) and `webbuilder.mcp.go`.

---

## 1. Goals & Constraints

### Goals
1. **Eliminate the Fiber auth/group footgun:** Remove `isPublicRoute()` and `isAppDataVisitorRoute()` from `pkg/middleware/authenticate.middleware.go` by declaring auth per-route through a shared `platform/httpx.Router`.
2. **Cohesive Modular Monolith:** Replace the split-brain layout (`internal/handlers`, `internal/services`, `internal/repositories`, `internal/dto`, `internal/routes` mixed with `internal/appdata`, `internal/figma`) with a clean two-layer architecture:
   - `internal/platform/*` — shared technical infrastructure (zero domain logic).
   - `internal/modules/*` — self-contained business modules (one folder = one bounded context, owning its HTTP transport, domain service, repository/storage, and narrow exported contract).
3. **Decompose `internal/appdata`:** Separate the relational database engine (`modules/appdata`), payment providers & webhook ledger (`modules/payments`), and transactional shop actions (`modules/commerce`).
4. **Enforce boundaries permanently:** Add `internal/arch_test.go` using Go's `go/parser` so illegal cross-module or platform→module imports fail `go test`.

### Hard Constraints
- **Zero `/api/v1` URL or payload breakage:** Every existing endpoint path, HTTP method, status code, and JSON shape used by `webbuilderv2` and `webbuilder.mcp.go` stays identical.
- **Keep `internal/models` as shared GORM schema types** where multiple modules reference the same platform DB entities (e.g., `Project`, `User`), OR keep module-private DB structs inside each module (`appdata`, `payments`, `commerce`). This avoids unnecessary GORM relation rewrites while still enforcing strict module-to-module service boundaries.
- **Keep `internal/realtime` untouched** (it already has its own self-contained clean architecture).
- **Zero `isPublicRoute()` string matching:** Public vs. private auth is determined exclusively by which `httpx.Router` method registers the route.

---

## 2. Target Architecture

```text
webbuilder.api.go/
├── cmd/api/main.go                 # Thin composition root: opens DB/Redis/AppDB, constructs modules, registers routes
├── pkg/
│   ├── configs/
│   ├── middleware/                 # Auth middleware (NO isPublicRoute string allowlist!)
│   └── utils/
└── internal/
    ├── arch_test.go                # Static import-boundary enforcement test
    ├── models/                     # Shared platform DB GORM schemas (Project, User, Page, Element, etc.)
    ├── database/                   # Platform Postgres connection & goose migrations
    ├── auth/                       # Identity context helpers
    ├── authz/                      # RBAC policy & permission resolver
    ├── siteauth/                   # Published-site visitor JWT/assertion verification
    ├── agentproto/                 # Realtime agent wire protocol
    ├── grpcserver/                 # Internal gRPC server
    ├── realtime/                   # Self-contained WebSocket realtime engine (unchanged)
    │
    ├── platform/                   # Shared technical infrastructure ONLY (never imports internal/modules/*)
    │   ├── httpx/
    │   │   ├── router.go           # Router: Public(), Private(), Project(perm) -> route-level middleware
    │   │   ├── response.go         # Standard JSON/error helpers
    │   │   └── visitor.go          # Shared SiteVisitorResolver (replaces handlers/siteVisitorResolver)
    │   ├── security/
    │   │   ├── secretbox.go        # AES-256-GCM Sealer interface + SecretBox (moved from internal/figma)
    │   │   └── secretbox_test.go
    │   ├── events/
    │   │   └── bus.go              # Lightweight typed in-process event bus (PaymentSucceeded, AccessChanged, ItemMutated)
    │   ├── storage/                # ObjectStorage interface + R2/S3 adapter (moved from services/storage.service.go)
    │   └── email/                  # EmailSender interface + SMTP/Resend adapter (moved from services/email.service.go)
    │
    └── modules/                    # Self-contained business modules
        ├── appdata/                # Core per-app relational DB engine (schema, diff, migrator, RLS, query/mutate, HTTP)
        ├── payments/               # PaymentProvider, PayOSProvider, encrypted config store, idempotent webhook handler
        ├── commerce/               # PlaceOrder transactional action + PaymentSucceeded settlement subscriber
        ├── projects/               # Projects, collaborators, invitations, preview tickets, WS tickets
        ├── editor/                 # Pages, elements, custom elements, snapshots, UI event workflows
        ├── cms/                    # ContentType, ContentField, ContentItem, public collections
        ├── collab/                 # Comment threads, notifications
        ├── media/                  # Images upload/metadata
        ├── users/                  # User profiles/lookup
        ├── figma/                  # Figma OAuth/import (uses platform/security.SecretBox + platform/storage)
        ├── webhooks/               # Outbound CMS webhooks (subscribes to events.ItemMutated)
        └── agenttokens/            # API/agent token management
```

---

## 3. Core Design Details

### 3.1 Route-Level Auth (`internal/platform/httpx/router.go`)
Currently, `internal/routes/routes.go` mounts both `publicGroup` and `privateGroup` on `/api/v1`, causing `NewAuthenticate` to intercept every request and forcing `isPublicRoute()` string matching.

In the new design:
```go
type Router struct {
    api        fiber.Router
    auth       fiber.Handler
    authorizer ProjectAuthorizer
}

// Public mounts a route with NO builder authentication middleware.
func (r *Router) Public(method, path string, handlers ...fiber.Handler)

// Private mounts a route requiring builder authentication (Zitadel JWT or Agent Token).
func (r *Router) Private(method, path string, handlers ...fiber.Handler)

// Project mounts a route requiring builder auth AND a project RBAC permission on paramName.
func (r *Router) Project(method, path, paramName string, perm authz.Permission, handlers ...fiber.Handler)
```
- `pkg/middleware/authenticate.middleware.go` no longer checks `isPublicRoute(c)` at all; it simply authenticates every request that reaches it.
- Because `r.Public` never attaches `r.auth`, public routes are inherently public by registration, and private routes are inherently protected.

### 3.2 Module Standard Anatomy
Every module under `internal/modules/<name>/` follows the same predictable layout:
- `module.go` — `Module` struct, `Deps` struct, `New(deps) *Module`, `RegisterRoutes(r *httpx.Router)`.
- `service.go` (or domain files) — core business logic.
- `repository.go` (or `store.go`) — DB access scoped to this module.
- `http.go` (or `http_builder.go` / `http_visitor.go`) — HTTP handlers, request/response DTOs, and domain-to-HTTP error mapping.
- `*_test.go` — unit & HTTP tests colocated with the module.

### 3.3 `appdata` / `payments` / `commerce` Clean Split
- **`modules/appdata`:**
  - Owns: `schema.go`, `diff.go`, `sqlgen.go`, `apply.go`, `provision.go`, `access.go`, `session.go`, `query.go`, `mutate.go`, `limiter.go`, `identifier.go`, `gormdb.go`, `service.go`, `http_builder.go`, `http_visitor.go`.
  - Exports a focused `Runner` interface (`Stored`, `WithAppTx`, `CompileInsert`, `RunMutation`, `SchemaName`, `Qualified`) for higher-level transactional modules.
  - Zero knowledge of `products`, `orders`, `payOS`, or `SecretBox`.
- **`modules/payments`:**
  - Owns: `PaymentProvider` interface, `PayOSProvider`, encrypted `appmeta.payment_configs`, `appmeta.order_codes`, `appmeta.payment_events`, builder config HTTP routes (`/projects/:projectid/app-data/integrations/payos`), and public webhook route (`/public/projects/:projectId/app-data/webhooks/payos`).
  - Uses `platform/security.Sealer` (no dependency on `figma`).
  - Emits `events.PaymentSucceeded{ProjectID, OrderID, OrderCode, Amount, Provider}` on verified non-duplicate webhooks (no dependency on `commerce` or `appdata` tables).
- **`modules/commerce`:**
  - Owns: `PlaceOrder` (`SELECT ... FOR UPDATE`, atomic stock decrement, server-side pricing, optional payment link via `payments.LinkCreator`) and `POST /public/projects/:projectId/app-data/actions/place-order`.
  - Subscribes to `events.PaymentSucceeded` to mark `orders.status = 'paid'` via `appdata.Runner.WithAppTx`.

### 3.4 Architecture Boundary Test (`internal/arch_test.go`)
Enforces via `go/parser` on every `go test ./...`:
1. `internal/platform/...` must NEVER import `internal/modules/...`.
2. `internal/modules/appdata` must NEVER import `internal/modules/commerce` or `internal/modules/payments`.
3. `internal/modules/payments` must NEVER import `internal/modules/commerce` or `internal/modules/appdata`.
4. No package in `internal/modules/...` may import `internal/handlers`, `internal/services`, or `internal/routes`.

---

## 4. Phased Execution & Subagent Delegation Plan

Because each module is self-contained with explicit interfaces, execution parallelizes cleanly using **`flash` subagents** (with the primary agent reviewing boundaries, running full `go test ./...`, and verifying `arch_test.go`):

1. **Phase 1 — Platform & Core Data/Commerce/Payments (Sequential Foundation):**
   - Build `internal/platform/{httpx,security,events,storage,email}`.
   - Remove `isPublicRoute()` from `pkg/middleware/authenticate.middleware.go` and switch `internal/routes/routes.go` to `httpx.Router`.
   - Split `internal/appdata` into `internal/modules/{appdata,payments,commerce}` and delete `internal/handlers/appdata*.go` + `internal/routes/appdata.routes.go`.
   - Add `internal/arch_test.go` and verify all Go tests + Postgres/PgBouncer integration tests pass.
2. **Phase 2 — Leaf Modules (Parallel `flash` Subagents):**
   - Subagent A: `modules/figma` + `modules/agenttokens`
   - Subagent B: `modules/webhooks` + `modules/users`
   - Subagent C: `modules/media` (`images`) + `modules/collab` (`commentThreads`, `notifications`)
3. **Phase 3 — Core Platform Modules & Legacy Removal (Parallel `flash` Subagents):**
   - Subagent D: `modules/cms` (`contentType`, `contentField`, `contentItem`, `publicCollection`)
   - Subagent E: `modules/projects` (`projects`, `collaborators`, `invitations`, `preview_ticket`, WS tickets)
   - Subagent F: `modules/editor` (`pages`, `elements`, `customElements`, `snapshots`, `workflows`)
   - Final cleanup: wire all modules in `cmd/api/main.go`, delete empty legacy `internal/{handlers,services,repositories,dto,routes}`, run full `go test ./...`, `go vet ./...`, and `go build ./cmd/api`.

---

## 5. Verification Criteria
- `go test -count=1 ./...` passes with 0 failures (including `internal/arch_test.go`).
- Real Postgres 17 + PgBouncer 1.26.1 integration suite passes on `internal/modules/appdata`, `internal/modules/payments`, and `internal/modules/commerce`.
- Auth middleware tests confirm every public route is open and every private/builder route rejects unauthenticated requests—without `isPublicRoute()`.
- `go vet ./...` and `go build ./cmd/api` succeed cleanly.
