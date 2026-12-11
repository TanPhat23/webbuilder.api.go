package cms

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"my-go-app/internal/models"
	"my-go-app/pkg/configs"
)

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

var (
	errBoom     = errors.New("boom")
	errInternal = errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)
)

const leakMarker = "10.0.0.5"

func strp(s string) *string { return &s }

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

// fakeDB is a scripted database/sql driver for repository unit tests.
type fakeDB struct {
	mu      sync.Mutex
	rules   []*fakeRule
	queries []string
	args    [][]driver.NamedValue
	begins  int
	commits int
	aborts  int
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

func (f *fakeDB) queryCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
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
	c.db.mu.Lock()
	c.db.begins++
	c.db.mu.Unlock()
	return &fakeTx{db: c.db}, nil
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

type fakeTx struct{ db *fakeDB }

func (t *fakeTx) Commit() error {
	t.db.mu.Lock()
	t.db.commits++
	t.db.mu.Unlock()
	return nil
}

func (t *fakeTx) Rollback() error {
	t.db.mu.Lock()
	t.db.aborts++
	t.db.mu.Unlock()
	return nil
}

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

func (r kitReply) decode(t *testing.T, into any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.body), into); err != nil {
		t.Fatalf("response is not the expected JSON (%v): %s", err, r.body)
	}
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

type fkContentTypeRepo struct {
	Calls                     []string
	OnList                    func(ctx context.Context) ([]models.ContentType, error)
	OnListByProject           func(ctx context.Context, projectID string) ([]models.ContentType, error)
	OnListByUser              func(ctx context.Context, userID string) ([]models.ContentType, error)
	OnGetByID                 func(ctx context.Context, id string) (*models.ContentType, error)
	OnGetByProjectAndSlugOrID func(ctx context.Context, projectID, slugOrID string) (*models.ContentType, error)
	OnCreate                  func(ctx context.Context, ct *models.ContentType) (*models.ContentType, error)
	OnUpdate                  func(ctx context.Context, id string, updates map[string]any) (*models.ContentType, error)
	OnDelete                  func(ctx context.Context, id string) error
}

func (f *fkContentTypeRepo) List(ctx context.Context) ([]models.ContentType, error) {
	f.Calls = append(f.Calls, "List")
	if f.OnList == nil {
		panic("fkContentTypeRepo: unexpected call to List")
	}
	return f.OnList(ctx)
}

func (f *fkContentTypeRepo) ListByProject(ctx context.Context, projectID string) ([]models.ContentType, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkContentTypeRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkContentTypeRepo) ListByUser(ctx context.Context, userID string) ([]models.ContentType, error) {
	f.Calls = append(f.Calls, "ListByUser")
	if f.OnListByUser == nil {
		panic("fkContentTypeRepo: unexpected call to ListByUser")
	}
	return f.OnListByUser(ctx, userID)
}

func (f *fkContentTypeRepo) GetByID(ctx context.Context, id string) (*models.ContentType, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkContentTypeRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkContentTypeRepo) GetByProjectAndSlugOrID(ctx context.Context, projectID, slugOrID string) (*models.ContentType, error) {
	f.Calls = append(f.Calls, "GetByProjectAndSlugOrID")
	if f.OnGetByProjectAndSlugOrID == nil {
		panic("fkContentTypeRepo: unexpected call to GetByProjectAndSlugOrID")
	}
	return f.OnGetByProjectAndSlugOrID(ctx, projectID, slugOrID)
}

func (f *fkContentTypeRepo) Create(ctx context.Context, ct *models.ContentType) (*models.ContentType, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkContentTypeRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, ct)
}

func (f *fkContentTypeRepo) Update(ctx context.Context, id string, updates map[string]any) (*models.ContentType, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkContentTypeRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, updates)
}

func (f *fkContentTypeRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkContentTypeRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

type fkContentFieldRepo struct {
	Calls               []string
	OnListByContentType func(ctx context.Context, contentTypeID string) ([]models.ContentField, error)
	OnGetByID           func(ctx context.Context, id string) (*models.ContentField, error)
	OnCreate            func(ctx context.Context, cf *models.ContentField) (*models.ContentField, error)
	OnUpdate            func(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error)
	OnDelete            func(ctx context.Context, id string) error
}

func (f *fkContentFieldRepo) ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentField, error) {
	f.Calls = append(f.Calls, "ListByContentType")
	if f.OnListByContentType == nil {
		panic("fkContentFieldRepo: unexpected call to ListByContentType")
	}
	return f.OnListByContentType(ctx, contentTypeID)
}

func (f *fkContentFieldRepo) GetByID(ctx context.Context, id string) (*models.ContentField, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkContentFieldRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkContentFieldRepo) Create(ctx context.Context, cf *models.ContentField) (*models.ContentField, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkContentFieldRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, cf)
}

func (f *fkContentFieldRepo) Update(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkContentFieldRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, updates)
}

func (f *fkContentFieldRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkContentFieldRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

type fkContentItemRepo struct {
	Calls                   []string
	OnListByContentType     func(ctx context.Context, contentTypeID string) ([]models.ContentItem, error)
	OnGetByID               func(ctx context.Context, id string) (*models.ContentItem, error)
	OnGetBySlug             func(ctx context.Context, contentTypeID string, slug string) (*models.ContentItem, error)
	OnListPublic            func(ctx context.Context, contentTypeID string, limit int, sortBy string, sortOrder string) ([]models.ContentItem, error)
	OnListScopedPublic      func(ctx context.Context, contentTypeID string, limit, offset int, sortBy, sortOrder, siteUserID string) ([]models.ContentItem, int, error)
	OnDeleteOwnedBySiteUser func(ctx context.Context, contentTypeID, itemID, siteUserID string) error
	OnCreate                func(ctx context.Context, ci *models.ContentItem, fieldValues []models.ContentFieldValue) (*models.ContentItem, error)
	OnUpdate                func(ctx context.Context, id string, updates map[string]any, fieldValues []models.ContentFieldValue) (*models.ContentItem, error)
	OnDelete                func(ctx context.Context, id string) error
}

func (f *fkContentItemRepo) ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentItem, error) {
	f.Calls = append(f.Calls, "ListByContentType")
	if f.OnListByContentType == nil {
		panic("fkContentItemRepo: unexpected call to ListByContentType")
	}
	return f.OnListByContentType(ctx, contentTypeID)
}

func (f *fkContentItemRepo) GetByID(ctx context.Context, id string) (*models.ContentItem, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkContentItemRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkContentItemRepo) GetBySlug(ctx context.Context, contentTypeID string, slug string) (*models.ContentItem, error) {
	f.Calls = append(f.Calls, "GetBySlug")
	if f.OnGetBySlug == nil {
		panic("fkContentItemRepo: unexpected call to GetBySlug")
	}
	return f.OnGetBySlug(ctx, contentTypeID, slug)
}

func (f *fkContentItemRepo) ListPublic(ctx context.Context, contentTypeID string, limit int, sortBy string, sortOrder string) ([]models.ContentItem, error) {
	f.Calls = append(f.Calls, "ListPublic")
	if f.OnListPublic == nil {
		panic("fkContentItemRepo: unexpected call to ListPublic")
	}
	return f.OnListPublic(ctx, contentTypeID, limit, sortBy, sortOrder)
}

func (f *fkContentItemRepo) ListScopedPublic(ctx context.Context, contentTypeID string, limit, offset int, sortBy, sortOrder, siteUserID string) ([]models.ContentItem, int, error) {
	f.Calls = append(f.Calls, "ListScopedPublic")
	if f.OnListScopedPublic == nil {
		panic("fkContentItemRepo: unexpected call to ListScopedPublic")
	}
	return f.OnListScopedPublic(ctx, contentTypeID, limit, offset, sortBy, sortOrder, siteUserID)
}

func (f *fkContentItemRepo) DeleteOwnedBySiteUser(ctx context.Context, contentTypeID, itemID, siteUserID string) error {
	f.Calls = append(f.Calls, "DeleteOwnedBySiteUser")
	if f.OnDeleteOwnedBySiteUser == nil {
		panic("fkContentItemRepo: unexpected call to DeleteOwnedBySiteUser")
	}
	return f.OnDeleteOwnedBySiteUser(ctx, contentTypeID, itemID, siteUserID)
}

func (f *fkContentItemRepo) Create(ctx context.Context, ci *models.ContentItem, fieldValues []models.ContentFieldValue) (*models.ContentItem, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkContentItemRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, ci, fieldValues)
}

func (f *fkContentItemRepo) Update(ctx context.Context, id string, updates map[string]any, fieldValues []models.ContentFieldValue) (*models.ContentItem, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkContentItemRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, updates, fieldValues)
}

func (f *fkContentItemRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkContentItemRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

type fkProjectRepo struct {
	OnGetAccess     func(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
	OnGetPublicByID func(ctx context.Context, projectID string) (*models.Project, error)
}

func (f *fkProjectRepo) GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error) {
	if f.OnGetAccess == nil {
		panic("fkProjectRepo: unexpected call to GetAccess")
	}
	return f.OnGetAccess(ctx, projectID, userID)
}

func (f *fkProjectRepo) GetPublicByID(ctx context.Context, projectID string) (*models.Project, error) {
	if f.OnGetPublicByID == nil {
		panic("fkProjectRepo: unexpected call to GetPublicByID")
	}
	return f.OnGetPublicByID(ctx, projectID)
}
