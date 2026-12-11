package figma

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

func TestRepositoryGetUpsertDelete(t *testing.T) {
	db, f := newFakeDB(t)
	repo := NewRepository(db)

	// Not found returns nil, nil.
	got, err := repo.Get(context.Background(), "u1", Provider)
	if err != nil || got != nil {
		t.Fatalf("not found: got=%v err=%v", got, err)
	}

	// Found returns row.
	f.on(`FROM "public"."UserIntegration"`, []string{"Id", "UserId", "Provider", "AccountHandle"},
		[]driver.Value{"i1", "u1", Provider, "ada"})
	got, err = repo.Get(context.Background(), "u1", Provider)
	if err != nil || got == nil || got.AccountHandle == nil || *got.AccountHandle != "ada" {
		t.Fatalf("found: got=%+v err=%v", got, err)
	}

	// Upsert uses ON CONFLICT (UserId, Provider).
	f.onExec("INSERT INTO", 1)
	now := time.Now()
	if err := repo.Upsert(context.Background(), &models.UserIntegration{
		Id: "i1", UserId: "u1", Provider: Provider, SecretCipher: []byte("cipher"), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if !f.sawQuery(`ON CONFLICT ("UserId","Provider") DO UPDATE`) {
		t.Errorf("expected ON CONFLICT upsert query, got %v", f.queries)
	}

	// Delete deletes by UserId and Provider.
	f.onExec("DELETE FROM", 1)
	if err := repo.Delete(context.Background(), "u1", Provider); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if !f.sawQuery(`DELETE FROM "public"."UserIntegration"`, `"UserId" = $1 AND "Provider" = $2`) {
		t.Errorf("expected delete query, got %v", f.queries)
	}

	// Errors propagate.
	dbErr := errors.New("db error")
	db2, f2 := newFakeDB(t)
	f2.onErr("SELECT", dbErr)
	if _, err := NewRepository(db2).Get(context.Background(), "u1", Provider); !errors.Is(err, dbErr) {
		t.Errorf("Get err = %v, want %v", err, dbErr)
	}
}
