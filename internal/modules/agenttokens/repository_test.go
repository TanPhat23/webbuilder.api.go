package agenttokens

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"my-go-app/internal/models"
)

type fakeDB struct {
	mu      sync.Mutex
	rules   []*fakeRule
	queries []string
	args    [][]driver.NamedValue
}

type fakeRule struct {
	contains  string
	cols      []string
	rows      [][]driver.Value
	affected  int64
	err       error
	remaining int
}

func (f *fakeDB) on(contains string, cols []string, rows ...[]driver.Value) *fakeRule {
	r := &fakeRule{contains: contains, cols: cols, rows: rows, remaining: -1}
	f.mu.Lock()
	f.rules = append(f.rules, r)
	f.mu.Unlock()
	return r
}

func (f *fakeDB) onExec(contains string, affected int64) *fakeRule {
	r := &fakeRule{contains: contains, affected: affected, remaining: -1}
	f.mu.Lock()
	f.rules = append(f.rules, r)
	f.mu.Unlock()
	return r
}

func (f *fakeDB) onErr(contains string, err error) *fakeRule {
	r := &fakeRule{contains: contains, err: err, remaining: -1}
	f.mu.Lock()
	f.rules = append(f.rules, r)
	f.mu.Unlock()
	return r
}

func (r *fakeRule) once() *fakeRule { r.remaining = 1; return r }

func (f *fakeDB) lastQuery() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return ""
	}
	return f.queries[len(f.queries)-1]
}

func (f *fakeDB) sawQuery(fragments ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
next:
	for _, q := range f.queries {
		for _, frag := range fragments {
			if !strings.Contains(q, frag) {
				continue next
			}
		}
		return true
	}
	return false
}

func (f *fakeDB) match(query string, args []driver.NamedValue) *fakeRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	for _, r := range f.rules {
		if r.remaining == 0 || !strings.Contains(query, r.contains) {
			continue
		}
		if r.remaining > 0 {
			r.remaining--
		}
		return r
	}
	return nil
}

type fakeConnector struct{ db *fakeDB }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) { return &fakeConn{db: c.db}, nil }
func (c fakeConnector) Driver() driver.Driver                        { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use the connector") }

type fakeConn struct{ db *fakeDB }

func (*fakeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)         { return &fakeTx{}, nil }
func (c *fakeConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &fakeTx{}, nil
}

func (c *fakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	r := c.db.match(query, args)
	if r == nil {
		return &fakeRows{}, nil
	}
	if r.err != nil {
		return nil, r.err
	}
	return &fakeRows{cols: r.cols, rows: r.rows}, nil
}

func (c *fakeConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	r := c.db.match(query, args)
	if r == nil {
		return driver.RowsAffected(0), nil
	}
	if r.err != nil {
		return nil, r.err
	}
	return driver.RowsAffected(r.affected), nil
}

type fakeTx struct{}

func (*fakeTx) Commit() error   { return nil }
func (*fakeTx) Rollback() error { return nil }

type fakeRows struct {
	cols []string
	rows [][]driver.Value
	pos  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.pos])
	r.pos++
	return nil
}

func newFakeDB(t testing.TB) (*gorm.DB, *fakeDB) {
	t.Helper()
	f := &fakeDB{}
	sqlDB := sql.OpenDB(fakeConnector{db: f})
	t.Cleanup(func() { sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return db, f
}

var errAgentTokenBoom = errors.New("agent token boom")

func TestAgentTokenCreateInsertsAndPropagatesErrors(t *testing.T) {
	db, f := newFakeDB(t)
	f.onExec("INSERT INTO", 1)
	repo := NewRepository(db)
	tok := &models.AgentToken{Id: "t1", UserId: "u1", Name: "cli", Prefix: "wb_", TokenHash: "h"}
	if err := repo.Create(context.Background(), tok); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !f.sawQuery("INSERT INTO", "AgentToken") {
		t.Errorf("no insert into AgentToken: %q", f.lastQuery())
	}
	if tok.CreatedAt.IsZero() {
		t.Error("CreatedAt should be populated on create")
	}

	db2, f2 := newFakeDB(t)
	f2.onErr("INSERT INTO", errAgentTokenBoom)
	if err := NewRepository(db2).Create(context.Background(), tok); !errors.Is(err, errAgentTokenBoom) {
		t.Errorf("Create error = %v, want %v", err, errAgentTokenBoom)
	}
}

func TestAgentTokenListActiveByUser(t *testing.T) {
	db, f := newFakeDB(t)
	now := time.Now()
	f.on(`FROM "public"."AgentToken"`, []string{"Id", "UserId", "Name", "CreatedAt"},
		[]driver.Value{"t2", "u1", "newer", now},
		[]driver.Value{"t1", "u1", "older", now.Add(-time.Hour)})
	got, err := NewRepository(db).ListActiveByUser(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Id != "t2" || got[1].Name != "older" {
		t.Fatalf("unexpected tokens: %+v", got)
	}
	if !f.sawQuery(`"RevokedAt" IS NULL`, `ORDER BY "CreatedAt" DESC`) {
		t.Errorf("query should filter revoked tokens and sort newest first: %q", f.lastQuery())
	}
	if args := f.args[0]; len(args) == 0 || args[0].Value != "u1" {
		t.Errorf("user id not bound: %+v", args)
	}

	db2, f2 := newFakeDB(t)
	f2.onErr("SELECT", errAgentTokenBoom)
	if _, err := NewRepository(db2).ListActiveByUser(context.Background(), "u1"); !errors.Is(err, errAgentTokenBoom) {
		t.Errorf("error = %v", err)
	}
}

func TestAgentTokenRevoke(t *testing.T) {
	db, f := newFakeDB(t)
	f.onExec("UPDATE", 1).once()
	repo := NewRepository(db)
	ok, err := repo.Revoke(context.Background(), "u1", "t1")
	if err != nil || !ok {
		t.Fatalf("Revoke = %v, %v; want true, nil", ok, err)
	}
	if !f.sawQuery("UPDATE", `"RevokedAt"`, `"RevokedAt" IS NULL`) {
		t.Errorf("unexpected update: %q", f.lastQuery())
	}

	// Nothing matched (unknown, other user's or already revoked token).
	f.onExec("UPDATE", 0)
	ok, err = repo.Revoke(context.Background(), "u1", "missing")
	if err != nil || ok {
		t.Errorf("Revoke missing = %v, %v; want false, nil", ok, err)
	}

	db2, f2 := newFakeDB(t)
	f2.onErr("UPDATE", errAgentTokenBoom)
	ok, err = NewRepository(db2).Revoke(context.Background(), "u1", "t1")
	if ok || !errors.Is(err, errAgentTokenBoom) {
		t.Errorf("Revoke error = %v, %v", ok, err)
	}
}

func TestAgentTokenGetActiveByHashAndTouch(t *testing.T) {
	db, f := newFakeDB(t)
	repo := NewRepository(db)

	// Missing token returns nil, nil.
	got, err := repo.GetActiveByHash(context.Background(), "missing")
	if err != nil || got != nil {
		t.Fatalf("missing: got=%v err=%v", got, err)
	}

	// Found active token.
	f.on(`FROM "public"."AgentToken"`, []string{"Id", "UserId", "TokenHash"},
		[]driver.Value{"t1", "u1", "hash1"})
	got, err = repo.GetActiveByHash(context.Background(), "hash1")
	if err != nil || got == nil || got.Id != "t1" {
		t.Fatalf("found: got=%+v err=%v", got, err)
	}
	if !f.sawQuery(`"TokenHash" = $1 AND "RevokedAt" IS NULL`) {
		t.Errorf("expected active hash query, got %q", f.lastQuery())
	}

	// Touch updates LastUsedAt.
	f.onExec("UPDATE", 1)
	if err := repo.Touch(context.Background(), "t1", time.Now()); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if !f.sawQuery("UPDATE", `"LastUsedAt"`, `"Id" = $2`) {
		t.Errorf("expected LastUsedAt update, got %q", f.lastQuery())
	}
}
