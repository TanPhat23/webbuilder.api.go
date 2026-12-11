package media

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"my-go-app/internal/models"
	"my-go-app/pkg/configs"

	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

var (
	errBoom     = errors.New("boom")
	errInternal = errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)
)

const leakMarker = "10.0.0.5"

func wantErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("expected error containing %q, got %q", substr, err.Error())
	}
}

func wantNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func newKitApp(userID string, register func(app *fiber.App)) *fiber.App {
	app := fiber.New(configs.Fiber())
	app.Use(func(c fiber.Ctx) error {
		if userID != "" {
			c.Locals("userId", userID)
		}
		return c.Next()
	})
	register(app)
	return app
}

type kitReply struct {
	status int
	body   string
}

func kitSend(t *testing.T, app *fiber.App, method, target, body string) kitReply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return kitReply{status: res.StatusCode, body: string(raw)}
}

func kitExpect(t *testing.T, r kitReply, status int, fragments ...string) {
	t.Helper()
	if status == 0 {
		if r.status < 400 {
			t.Fatalf("status = %d, want a rejection (body %s)", r.status, r.body)
		}
	} else if r.status != status {
		t.Fatalf("status = %d, want %d (body %s)", r.status, status, r.body)
	}
	for _, f := range fragments {
		if !strings.Contains(r.body, f) {
			t.Errorf("body %s does not contain %q", r.body, f)
		}
	}
	if strings.Contains(r.body, leakMarker) && r.status >= 500 {
		t.Errorf("5xx body leaks internal error: %s", r.body)
	}
}

type fkImageRepo struct {
	Calls           []string
	OnCreate        func(ctx context.Context, image models.Image) (*models.Image, error)
	OnListByUser    func(ctx context.Context, userID string) ([]models.Image, error)
	OnGetByID       func(ctx context.Context, imageID string, userID string) (*models.Image, error)
	OnGetPublicByID func(ctx context.Context, imageID string) (*models.Image, error)
	OnDelete        func(ctx context.Context, imageID string, userID string) error
	OnSoftDelete    func(ctx context.Context, imageID string, userID string) error
	OnListAll       func(ctx context.Context, limit int, offset int) ([]models.Image, error)
}

func (f *fkImageRepo) Create(ctx context.Context, image models.Image) (*models.Image, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkImageRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, image)
}

func (f *fkImageRepo) ListByUser(ctx context.Context, userID string) ([]models.Image, error) {
	f.Calls = append(f.Calls, "ListByUser")
	if f.OnListByUser == nil {
		panic("fkImageRepo: unexpected call to ListByUser")
	}
	return f.OnListByUser(ctx, userID)
}

func (f *fkImageRepo) GetByID(ctx context.Context, imageID string, userID string) (*models.Image, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkImageRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, imageID, userID)
}

func (f *fkImageRepo) GetPublicByID(ctx context.Context, imageID string) (*models.Image, error) {
	f.Calls = append(f.Calls, "GetPublicByID")
	if f.OnGetPublicByID == nil {
		panic("fkImageRepo: unexpected call to GetPublicByID")
	}
	return f.OnGetPublicByID(ctx, imageID)
}

func (f *fkImageRepo) Delete(ctx context.Context, imageID string, userID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkImageRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, imageID, userID)
}

func (f *fkImageRepo) SoftDelete(ctx context.Context, imageID string, userID string) error {
	f.Calls = append(f.Calls, "SoftDelete")
	if f.OnSoftDelete == nil {
		panic("fkImageRepo: unexpected call to SoftDelete")
	}
	return f.OnSoftDelete(ctx, imageID, userID)
}

func (f *fkImageRepo) ListAll(ctx context.Context, limit int, offset int) ([]models.Image, error) {
	f.Calls = append(f.Calls, "ListAll")
	if f.OnListAll == nil {
		panic("fkImageRepo: unexpected call to ListAll")
	}
	return f.OnListAll(ctx, limit, offset)
}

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
func (c *fakeConn) Begin() (driver.Tx, error)         { return c.BeginTx(context.Background(), driver.TxOptions{}) }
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
