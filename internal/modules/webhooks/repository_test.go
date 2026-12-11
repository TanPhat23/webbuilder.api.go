package webhooks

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
	contains string
	cols     []string
	rows     [][]driver.Value
	affected int64
	err      error
}

func (f *fakeDB) on(contains string, cols []string, rows ...[]driver.Value) {
	f.mu.Lock()
	f.rules = append(f.rules, &fakeRule{contains: contains, cols: cols, rows: rows})
	f.mu.Unlock()
}

func (f *fakeDB) onExec(contains string, affected int64) {
	f.mu.Lock()
	f.rules = append(f.rules, &fakeRule{contains: contains, affected: affected})
	f.mu.Unlock()
}

func (f *fakeDB) onErr(contains string, err error) {
	f.mu.Lock()
	f.rules = append(f.rules, &fakeRule{contains: contains, err: err})
	f.mu.Unlock()
}

func (f *fakeDB) match(query string, args []driver.NamedValue) *fakeRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	for _, r := range f.rules {
		if strings.Contains(query, r.contains) {
			return r
		}
	}
	return nil
}

type fakeConnector struct{ db *fakeDB }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) { return &fakeConn{db: c.db}, nil }
func (c fakeConnector) Driver() driver.Driver                        { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use connector") }

type fakeConn struct{ db *fakeDB }

func (*fakeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*fakeConn) Close() error                        { return nil }
func (*fakeConn) Begin() (driver.Tx, error)           { return fakeTx{}, nil }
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

func (fakeTx) Commit() error   { return nil }
func (fakeTx) Rollback() error { return nil }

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

func TestWebhookRepository(t *testing.T) {
	ctx := context.Background()
	whCols := []string{"Id", "ProjectId", "Name", "Url", "Secret", "Events", "Enabled"}

	t.Run("Create assigns ID and timestamps", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.onExec("INSERT", 1)
		repo := NewRepository(db)
		created, err := repo.Create(ctx, &models.ProjectWebhook{
			ProjectId: "p1", Name: "Hook", Url: "https://example.com", Secret: "sec",
			Events: models.StringSlice{models.WebhookEventItemCreated}, Enabled: true,
		})
		if err != nil || created.Id == "" || created.CreatedAt.IsZero() {
			t.Fatalf("got %+v, err=%v", created, err)
		}
		if _, err := repo.Create(ctx, nil); err == nil {
			t.Fatal("expected error on nil webhook")
		}
	})

	t.Run("GetByID and Delete not found", func(t *testing.T) {
		db, f := newFakeDB(t)
		repo := NewRepository(db)
		if _, err := repo.GetByID(ctx, "missing"); !errors.Is(err, ErrWebhookNotFound) {
			t.Fatalf("expected ErrWebhookNotFound, got %v", err)
		}
		if err := repo.Delete(ctx, "missing"); !errors.Is(err, ErrWebhookNotFound) {
			t.Fatalf("expected ErrWebhookNotFound on delete, got %v", err)
		}
		f.onExec("DELETE", 1)
		if err := repo.Delete(ctx, "wh1"); err != nil {
			t.Fatalf("expected delete ok, got %v", err)
		}
	})

	t.Run("Update maps missing rows to ErrWebhookNotFound", func(t *testing.T) {
		db, f := newFakeDB(t)
		repo := NewRepository(db)
		if _, err := repo.Update(ctx, "missing", map[string]any{"Name": "New"}); !errors.Is(err, ErrWebhookNotFound) {
			t.Fatalf("expected ErrWebhookNotFound, got %v", err)
		}
		f.onExec("UPDATE", 1)
		f.on("SELECT", whCols, []driver.Value{"wh1", "p1", "New", "https://example.com", "sec", `["item.created"]`, true})
		got, err := repo.Update(ctx, "wh1", map[string]any{"Name": "New"})
		if err != nil || got.Name != "New" {
			t.Fatalf("got %+v, err=%v", got, err)
		}
	})

	t.Run("ListMatchingForEvent filters by subscribed event", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on("SELECT", whCols,
			[]driver.Value{"wh1", "p1", "CreatedOnly", "https://a.com", "s1", `["item.created"]`, true},
			[]driver.Value{"wh2", "p1", "UpdatedOnly", "https://b.com", "s2", `["item.updated"]`, true},
		)
		repo := NewRepository(db)
		matched, err := repo.ListMatchingForEvent(ctx, "p1", "ct1", models.WebhookEventItemCreated)
		if err != nil || len(matched) != 1 || matched[0].Id != "wh1" {
			t.Fatalf("got %+v, err=%v", matched, err)
		}
	})

	t.Run("Deliveries CRUD and pending retries", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.onExec("INSERT", 1)
		repo := NewRepository(db)
		del, err := repo.CreateDelivery(ctx, &models.WebhookDelivery{
			WebhookId: "wh1", ProjectId: "p1", Event: models.WebhookEventItemCreated,
			Payload: []byte(`{}`), Status: models.WebhookDeliveryStatusPending,
		})
		if err != nil || del.Id == "" {
			t.Fatalf("got %+v, err=%v", del, err)
		}
		f.on("SELECT", []string{"Id", "WebhookId", "Status"}, []driver.Value{"d1", "wh1", "pending"})
		dels, err := repo.ListDeliveriesByWebhook(ctx, "wh1", 500)
		if err != nil || len(dels) != 1 {
			t.Fatalf("ListDeliveriesByWebhook: %+v, %v", dels, err)
		}
		retries, err := repo.ListPendingRetries(ctx, time.Now(), 0)
		if err != nil || len(retries) != 1 {
			t.Fatalf("ListPendingRetries: %+v, %v", retries, err)
		}
		errDB, errFake := newFakeDB(t)
		errFake.onErr("SELECT", errors.New("db down"))
		if _, err := NewRepository(errDB).ListByProject(ctx, "p1"); err == nil {
			t.Fatal("expected db error")
		}
	})
}
