package appdata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const metaSchema = "appmeta"

// Migrator applies schema changes to apps. DB must connect as the migrator role (the one that
// provisions apps and owns their tables), never as the pooled API login.
//
// The desired schema and the migration ledger live in the app database, in the appmeta schema,
// which no app role can see. DDL is transactional in PostgreSQL, so a change and its ledger
// entry commit or roll back together, and a failed step leaves nothing half-applied.
type Migrator struct {
	DB        *gorm.DB
	LoginRole string
	Now       func() time.Time
}

// Stored is an app's current schema and how many changes it has had.
type Stored struct {
	Schema  Schema
	Version int
}

// Plan is a dry run: the steps, and what each would do to the data.
type Plan struct {
	FromVersion int
	Steps       []Step
	Highest     Class
}

// ApplyOptions control one Apply.
type ApplyOptions struct {
	// ExpectedVersion is the version the caller edited. A mismatch means someone else changed
	// the schema meanwhile (optimistic concurrency).
	ExpectedVersion int
	// ConfirmDestructive must be set to apply a plan that hides tables or columns.
	ConfirmDestructive bool
}

// Result describes an applied change.
type Result struct {
	Version  int
	NoChange bool
	Plan     Plan
}

var (
	// ErrVersionConflict means the schema changed since the caller loaded it.
	ErrVersionConflict = errors.New("appdata: the schema was changed by someone else")
	// ErrNeedsConfirmation means the plan has destructive steps and ConfirmDestructive was not set.
	ErrNeedsConfirmation = errors.New("appdata: destructive changes need confirmation")
)

// PrecheckError is returned when existing data blocks a step.
type PrecheckError struct {
	Step    Step
	Count   int64
	Message string
}

func (e *PrecheckError) Error() string {
	return fmt.Sprintf("appdata: %s (%d rows)", e.Message, e.Count)
}

// ConfirmationError carries the plan that needs confirming.
type ConfirmationError struct{ Plan Plan }

func (e *ConfirmationError) Error() string { return ErrNeedsConfirmation.Error() }
func (e *ConfirmationError) Unwrap() error { return ErrNeedsConfirmation }

func (m *Migrator) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// EnsureMeta creates the appmeta schema and its tables. It is idempotent.
func (m *Migrator) EnsureMeta(ctx context.Context) error {
	return quiet(ctx, m.DB).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('appdata:ensure-meta'))`).Error; err != nil {
			return err
		}
		login, err := quoteLogin(m.LoginRole)
		if err != nil {
			return err
		}
		for _, stmt := range []string{
			`CREATE SCHEMA IF NOT EXISTS ` + metaSchema,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.apps (
				project_id text PRIMARY KEY,
				schema     jsonb NOT NULL,
				version    integer NOT NULL,
				updated_at timestamptz NOT NULL DEFAULT now())`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.migrations (
				project_id text NOT NULL,
				version    integer NOT NULL,
				class      text NOT NULL,
				steps      jsonb NOT NULL,
				checksum   text NOT NULL,
				applied_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, version))`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.payment_configs (
				project_id text NOT NULL,
				provider   text NOT NULL,
				sealed     bytea NOT NULL,
				hint       text NOT NULL DEFAULT '',
				updated_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, provider))`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.order_codes (
				project_id text NOT NULL,
				order_code bigint NOT NULL,
				order_id   text NOT NULL,
				amount     bigint NOT NULL,
				provider   text NOT NULL,
				created_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, order_code))`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.payment_events (
				project_id  text NOT NULL,
				provider    text NOT NULL,
				event_key   text NOT NULL,
				order_id    text NOT NULL,
				amount      bigint NOT NULL,
				status      text NOT NULL,
				received_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, provider, event_key))`,
			// The pooled API login reads schemas to compile queries. App roles get nothing here.
			// payment_configs, order_codes and payment_events are admin-only and never granted to api_login.
			`GRANT USAGE ON SCHEMA ` + metaSchema + ` TO ` + login,
			`GRANT SELECT ON ` + metaSchema + `.apps TO ` + login,
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("appdata: ensure meta: %w", err)
			}
		}
		return nil
	})
}

// Load returns the stored schema of an app, or an empty schema at version 0.
func (m *Migrator) Load(ctx context.Context, projectID string) (Stored, error) {
	return loadStored(quiet(ctx, m.DB), projectID, false)
}

func loadStored(db *gorm.DB, projectID string, forUpdate bool) (Stored, error) {
	query := `SELECT schema, version FROM ` + metaSchema + `.apps WHERE project_id = ?`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	rows, err := db.Raw(query, projectID).Rows()
	if err != nil {
		return Stored{}, fmt.Errorf("appdata: load schema: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return Stored{Schema: Schema{Tables: []Table{}}}, rows.Err()
	}
	var raw []byte
	var out Stored
	if err := rows.Scan(&raw, &out.Version); err != nil {
		return Stored{}, fmt.Errorf("appdata: load schema: %w", err)
	}
	if err := json.Unmarshal(raw, &out.Schema); err != nil {
		return Stored{}, fmt.Errorf("appdata: stored schema is corrupt: %w", err)
	}
	return out, nil
}

// Plan shows what Apply would do, by running every step in a transaction and rolling it back.
// Pre-checks and row counts therefore reflect the real data. If a pre-check fails, the plan up
// to that step is returned together with the *PrecheckError.
func (m *Migrator) Plan(ctx context.Context, projectID string, desired Schema) (Plan, error) {
	var plan Plan
	err := m.inTx(ctx, projectID, func(tx *gorm.DB, st Stored) error {
		var err error
		plan, err = m.runSteps(ctx, tx, projectID, st, desired)
		return err
	}, false)
	return plan, err
}

// Apply changes the app's schema to desired.
func (m *Migrator) Apply(ctx context.Context, projectID string, desired Schema, opts ApplyOptions) (Result, error) {
	var res Result
	err := m.retryLocks(ctx, func() error {
		return m.inTx(ctx, projectID, func(tx *gorm.DB, st Stored) error {
			if st.Version != opts.ExpectedVersion {
				return fmt.Errorf("%w (have version %d, you edited version %d)", ErrVersionConflict, st.Version, opts.ExpectedVersion)
			}
			plan, err := m.runSteps(ctx, tx, projectID, st, desired)
			if err != nil {
				return err
			}
			res.Plan = plan
			if len(plan.Steps) == 0 {
				res.NoChange = true
				res.Version = st.Version
				return errRollbackOK
			}
			if plan.Highest == ClassDestructive && !opts.ConfirmDestructive {
				return &ConfirmationError{Plan: plan}
			}
			next := st.Version + 1
			if err := writeLedger(tx, projectID, next, desired, plan); err != nil {
				return err
			}
			res.Version = next
			return nil
		}, true)
	})
	return res, err
}

// errRollbackOK ends a transaction without committing and without reporting a failure.
var errRollbackOK = errors.New("rollback, not an error")

// inTx provisions the app, then runs fn in a transaction holding a per-app lock. It commits
// only if commit is set and fn returns nil. fn may return errRollbackOK to end without
// committing and without an error.
func (m *Migrator) inTx(ctx context.Context, projectID string, fn func(*gorm.DB, Stored) error, commit bool) error {
	if err := m.EnsureMeta(ctx); err != nil {
		return err
	}
	if err := Provision(ctx, m.DB, projectID, m.LoginRole); err != nil {
		return err
	}
	err := quiet(ctx, m.DB).Transaction(func(tx *gorm.DB) error {
		for _, stmt := range []string{
			`SET LOCAL lock_timeout = '3s'`,
			`SET LOCAL statement_timeout = '60s'`,
			`SET LOCAL standard_conforming_strings = on`,
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, "appdata:migrate:"+projectID).Error; err != nil {
			return err
		}
		st, err := loadStored(tx, projectID, true)
		if err != nil {
			return err
		}
		if err := fn(tx, st); err != nil {
			return err
		}
		if !commit {
			return errRollbackOK // a dry run: roll back
		}
		return nil
	})
	if errors.Is(err, errRollbackOK) {
		return nil
	}
	return err
}

// runSteps diffs and executes the steps inside tx, running each pre-check just before its step.
func (m *Migrator) runSteps(ctx context.Context, tx *gorm.DB, projectID string, st Stored, desired Schema) (Plan, error) {
	steps, err := Diff(SchemaName(projectID), st.Schema, desired, m.now())
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{FromVersion: st.Version, Steps: steps, Highest: Highest(steps)}
	for i := range plan.Steps {
		s := &plan.Steps[i]
		if s.countSQL != "" {
			var n int64
			if err := tx.Raw(s.countSQL).Scan(&n).Error; err != nil {
				return plan, fmt.Errorf("appdata: counting rows for %q: %w", s.Description, err)
			}
			s.AffectedRows = &n
		}
		if s.Check != nil {
			var n int64
			if err := tx.Raw(s.Check.SQL).Scan(&n).Error; err != nil {
				return plan, fmt.Errorf("appdata: pre-check for %q: %w", s.Description, err)
			}
			if n > 0 {
				plan.Steps = plan.Steps[:i+1]
				return plan, &PrecheckError{Step: *s, Count: n, Message: s.Check.Message}
			}
		}
		for _, stmt := range s.SQL {
			if err := tx.Exec(stmt).Error; err != nil {
				return plan, fmt.Errorf("appdata: %s: %w", s.Description, err)
			}
		}
	}
	return plan, nil
}

type ledgerStep struct {
	Kind        string   `json:"kind"`
	Class       string   `json:"class"`
	Description string   `json:"description"`
	SQL         []string `json:"sql"`
}

func writeLedger(tx *gorm.DB, projectID string, version int, desired Schema, plan Plan) error {
	steps := make([]ledgerStep, len(plan.Steps))
	h := sha256.New()
	for i, s := range plan.Steps {
		steps[i] = ledgerStep{Kind: s.Kind, Class: s.Class.String(), Description: s.Description, SQL: s.SQL}
		h.Write([]byte(strings.Join(s.SQL, "\n")))
		h.Write([]byte{0})
	}
	stepsJSON, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	schemaJSON, err := json.Marshal(desired)
	if err != nil {
		return err
	}
	if err := tx.Exec(
		`INSERT INTO `+metaSchema+`.migrations (project_id, version, class, steps, checksum) VALUES (?, ?, ?, ?::jsonb, ?)`,
		projectID, version, plan.Highest.String(), string(stepsJSON), hex.EncodeToString(h.Sum(nil))).Error; err != nil {
		return fmt.Errorf("appdata: write ledger: %w", err)
	}
	if err := tx.Exec(
		`INSERT INTO `+metaSchema+`.apps (project_id, schema, version) VALUES (?, ?::jsonb, ?)
		 ON CONFLICT (project_id) DO UPDATE SET schema = EXCLUDED.schema, version = EXCLUDED.version, updated_at = now()`,
		projectID, string(schemaJSON), version).Error; err != nil {
		return fmt.Errorf("appdata: write schema: %w", err)
	}
	return nil
}

// retryLocks retries fn a few times when it fails only because a lock could not be taken in
// time (SQLSTATE 55P03), so a busy table does not turn a schema edit into an error at once.
func (m *Migrator) retryLocks(ctx context.Context, fn func() error) error {
	delay := 200 * time.Millisecond
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if err = fn(); err == nil || !isLockTimeout(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			delay *= 2
		}
	}
	return err
}

func isLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// PurgeTrash permanently drops tables and columns that were removed more than olderThan ago.
// It returns what it dropped. Trashed objects are named _trash_<unix seconds>_<name>.
func (m *Migrator) PurgeTrash(ctx context.Context, projectID string, olderThan time.Duration) ([]string, error) {
	schema := SchemaName(projectID)
	cutoff := m.now().Add(-olderThan).Unix()
	expired := func(name string) bool {
		rest, ok := strings.CutPrefix(name, "_trash_")
		if !ok {
			return false
		}
		tsText, _, ok := strings.Cut(rest, "_")
		if !ok {
			return false
		}
		ts, err := strconv.ParseInt(tsText, 10, 64)
		return err == nil && ts <= cutoff
	}
	var dropped []string
	err := quiet(ctx, m.DB).Transaction(func(tx *gorm.DB) error {
		dropped = nil
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, "appdata:migrate:"+projectID).Error; err != nil {
			return err
		}
		type colRef struct{ table, column string }
		var cols []colRef
		rows, err := tx.Raw(`SELECT table_name, column_name FROM information_schema.columns
			WHERE table_schema = ? AND column_name LIKE '\_trash\_%' ORDER BY table_name, column_name`, schema).Rows()
		if err != nil {
			return err
		}
		for rows.Next() {
			var x colRef
			if err := rows.Scan(&x.table, &x.column); err != nil {
				_ = rows.Close()
				return err
			}
			cols = append(cols, x)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, x := range cols {
			if !expired(x.column) {
				continue
			}
			if err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s DROP COLUMN %s`, qualified(schema, x.table), ident(x.column))).Error; err != nil {
				return fmt.Errorf("appdata: purge column: %w", err)
			}
			dropped = append(dropped, x.table+"."+x.column)
		}
		var tables []string
		if err := tx.Raw(`SELECT table_name FROM information_schema.tables
			WHERE table_schema = ? AND table_name LIKE '\_trash\_%' ORDER BY table_name`, schema).Scan(&tables).Error; err != nil {
			return err
		}
		for _, n := range tables {
			if !expired(n) {
				continue
			}
			if err := tx.Exec(fmt.Sprintf(`DROP TABLE %s CASCADE`, qualified(schema, n))).Error; err != nil {
				return fmt.Errorf("appdata: purge table: %w", err)
			}
			dropped = append(dropped, n)
		}
		return nil
	})
	return dropped, err
}
