package editor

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

func rawp(s string) *json.RawMessage {
	r := json.RawMessage(s)
	return &r
}

func boolp(b bool) *bool { return &b }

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

func isBoom(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want wrapping errBoom", err)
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

func (r kitReply) decode(t *testing.T, into any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.body), into); err != nil {
		t.Fatalf("response is not the expected JSON (%v): %s", err, r.body)
	}
}

func (r kitReply) object(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	r.decode(t, &m)
	return m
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

func countRow(n int64) ([]string, [][]driver.Value) {
	return []string{"count"}, [][]driver.Value{{n}}
}

// ── Repository Fakes for Service Unit Tests ─────────────────────────────────

type fkProjectRepo struct {
	Calls           []string
	OnGetPublicByID func(ctx context.Context, projectID string) (*models.Project, error)
	OnGetWithAccess func(ctx context.Context, projectID, userID string) (*models.Project, error)
	OnGetAccess     func(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

func (f *fkProjectRepo) GetPublicByID(ctx context.Context, projectID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetPublicByID")
	if f.OnGetPublicByID == nil {
		panic("fkProjectRepo: unexpected call to GetPublicByID")
	}
	return f.OnGetPublicByID(ctx, projectID)
}

func (f *fkProjectRepo) GetWithAccess(ctx context.Context, projectID, userID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetWithAccess")
	if f.OnGetWithAccess == nil {
		panic("fkProjectRepo: unexpected call to GetWithAccess")
	}
	return f.OnGetWithAccess(ctx, projectID, userID)
}

func (f *fkProjectRepo) GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error) {
	f.Calls = append(f.Calls, "GetAccess")
	if f.OnGetAccess == nil {
		panic("fkProjectRepo: unexpected call to GetAccess")
	}
	return f.OnGetAccess(ctx, projectID, userID)
}

func (f *fkProjectRepo) Called(name string) bool {
	for _, c := range f.Calls {
		if c == name {
			return true
		}
	}
	return false
}

type fkPageRepo struct {
	Calls           []string
	OnListByProject func(ctx context.Context, projectID string) ([]models.Page, error)
	OnGetByID       func(ctx context.Context, pageID, projectID string) (*models.Page, error)
	OnCreate        func(ctx context.Context, page *models.Page) error
	OnUpdate        func(ctx context.Context, page *models.Page) error
	OnUpdateFields  func(ctx context.Context, pageID string, updates map[string]any) error
	OnDelete        func(ctx context.Context, pageID string) error
	OnDeleteForUser func(ctx context.Context, pageID, projectID, userID string) error
}

func (f *fkPageRepo) ListByProject(ctx context.Context, projectID string) ([]models.Page, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkPageRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkPageRepo) GetByID(ctx context.Context, pageID, projectID string) (*models.Page, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkPageRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, pageID, projectID)
}

func (f *fkPageRepo) Create(ctx context.Context, page *models.Page) error {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkPageRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, page)
}

func (f *fkPageRepo) Update(ctx context.Context, page *models.Page) error {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkPageRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, page)
}

func (f *fkPageRepo) UpdateFields(ctx context.Context, pageID string, updates map[string]any) error {
	f.Calls = append(f.Calls, "UpdateFields")
	if f.OnUpdateFields == nil {
		panic("fkPageRepo: unexpected call to UpdateFields")
	}
	return f.OnUpdateFields(ctx, pageID, updates)
}

func (f *fkPageRepo) Delete(ctx context.Context, pageID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkPageRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, pageID)
}

func (f *fkPageRepo) DeleteForUser(ctx context.Context, pageID, projectID, userID string) error {
	f.Calls = append(f.Calls, "DeleteForUser")
	if f.OnDeleteForUser == nil {
		panic("fkPageRepo: unexpected call to DeleteForUser")
	}
	return f.OnDeleteForUser(ctx, pageID, projectID, userID)
}

type fkElementRepo struct {
	Calls                  []string
	OnList                 func(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error)
	OnReplace              func(ctx context.Context, projectID string, elements []models.EditorElement) error
	OnGetByID              func(ctx context.Context, elementID string) (*models.Element, error)
	OnListByPage           func(ctx context.Context, pageID string) ([]models.Element, error)
	OnListByPageIDs        func(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error)
	OnListChildren         func(ctx context.Context, parentID string) ([]models.Element, error)
	OnListRoots            func(ctx context.Context, projectID string) ([]models.Element, error)
	OnCreate               func(ctx context.Context, element *models.Element) error
	OnUpdate               func(ctx context.Context, element *models.Element) error
	OnUpdateEventWorkflows func(ctx context.Context, elementID string, workflows []byte) error
	OnDelete               func(ctx context.Context, elementID string) error
	OnDeleteByPage         func(ctx context.Context, pageID string) error
	OnDeleteByProject      func(ctx context.Context, projectID string) error
	OnCountByProject       func(ctx context.Context, projectID string) (int64, error)
	OnGetWithRelations     func(ctx context.Context, elementID string) (*models.Element, error)
	OnListByIDs            func(ctx context.Context, elementIDs []string) ([]models.Element, error)
}

func (f *fkElementRepo) List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error) {
	f.Calls = append(f.Calls, "List")
	if f.OnList == nil {
		panic("fkElementRepo: unexpected call to List")
	}
	return f.OnList(ctx, projectID, pageID...)
}

func (f *fkElementRepo) Replace(ctx context.Context, projectID string, elements []models.EditorElement) error {
	f.Calls = append(f.Calls, "Replace")
	if f.OnReplace == nil {
		panic("fkElementRepo: unexpected call to Replace")
	}
	return f.OnReplace(ctx, projectID, elements)
}

func (f *fkElementRepo) GetByID(ctx context.Context, elementID string) (*models.Element, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkElementRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, elementID)
}

func (f *fkElementRepo) ListByPage(ctx context.Context, pageID string) ([]models.Element, error) {
	f.Calls = append(f.Calls, "ListByPage")
	if f.OnListByPage == nil {
		panic("fkElementRepo: unexpected call to ListByPage")
	}
	return f.OnListByPage(ctx, pageID)
}

func (f *fkElementRepo) ListByPageIDs(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error) {
	f.Calls = append(f.Calls, "ListByPageIDs")
	if f.OnListByPageIDs == nil {
		panic("fkElementRepo: unexpected call to ListByPageIDs")
	}
	return f.OnListByPageIDs(ctx, projectID, pageIDs)
}

func (f *fkElementRepo) ListChildren(ctx context.Context, parentID string) ([]models.Element, error) {
	f.Calls = append(f.Calls, "ListChildren")
	if f.OnListChildren == nil {
		panic("fkElementRepo: unexpected call to ListChildren")
	}
	return f.OnListChildren(ctx, parentID)
}

func (f *fkElementRepo) ListRoots(ctx context.Context, projectID string) ([]models.Element, error) {
	f.Calls = append(f.Calls, "ListRoots")
	if f.OnListRoots == nil {
		panic("fkElementRepo: unexpected call to ListRoots")
	}
	return f.OnListRoots(ctx, projectID)
}

func (f *fkElementRepo) Create(ctx context.Context, element *models.Element) error {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkElementRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, element)
}

func (f *fkElementRepo) Update(ctx context.Context, element *models.Element) error {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkElementRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, element)
}

func (f *fkElementRepo) UpdateEventWorkflows(ctx context.Context, elementID string, workflows []byte) error {
	f.Calls = append(f.Calls, "UpdateEventWorkflows")
	if f.OnUpdateEventWorkflows == nil {
		panic("fkElementRepo: unexpected call to UpdateEventWorkflows")
	}
	return f.OnUpdateEventWorkflows(ctx, elementID, workflows)
}

func (f *fkElementRepo) Delete(ctx context.Context, elementID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkElementRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, elementID)
}

func (f *fkElementRepo) DeleteByPage(ctx context.Context, pageID string) error {
	f.Calls = append(f.Calls, "DeleteByPage")
	if f.OnDeleteByPage == nil {
		panic("fkElementRepo: unexpected call to DeleteByPage")
	}
	return f.OnDeleteByPage(ctx, pageID)
}

func (f *fkElementRepo) DeleteByProject(ctx context.Context, projectID string) error {
	f.Calls = append(f.Calls, "DeleteByProject")
	if f.OnDeleteByProject == nil {
		panic("fkElementRepo: unexpected call to DeleteByProject")
	}
	return f.OnDeleteByProject(ctx, projectID)
}

func (f *fkElementRepo) CountByProject(ctx context.Context, projectID string) (int64, error) {
	f.Calls = append(f.Calls, "CountByProject")
	if f.OnCountByProject == nil {
		panic("fkElementRepo: unexpected call to CountByProject")
	}
	return f.OnCountByProject(ctx, projectID)
}

func (f *fkElementRepo) GetWithRelations(ctx context.Context, elementID string) (*models.Element, error) {
	f.Calls = append(f.Calls, "GetWithRelations")
	if f.OnGetWithRelations == nil {
		panic("fkElementRepo: unexpected call to GetWithRelations")
	}
	return f.OnGetWithRelations(ctx, elementID)
}

func (f *fkElementRepo) ListByIDs(ctx context.Context, elementIDs []string) ([]models.Element, error) {
	f.Calls = append(f.Calls, "ListByIDs")
	if f.OnListByIDs == nil {
		panic("fkElementRepo: unexpected call to ListByIDs")
	}
	return f.OnListByIDs(ctx, elementIDs)
}

type fkSnapshotRepo struct {
	Calls           []string
	OnSave          func(ctx context.Context, projectID string, snapshot *models.Snapshot) error
	OnListByProject func(ctx context.Context, projectID string) ([]models.Snapshot, error)
	OnGetByID       func(ctx context.Context, snapshotID string) (*models.Snapshot, error)
	OnDelete        func(ctx context.Context, snapshotID string) error
}

func (f *fkSnapshotRepo) Save(ctx context.Context, projectID string, snapshot *models.Snapshot) error {
	f.Calls = append(f.Calls, "Save")
	if f.OnSave == nil {
		panic("fkSnapshotRepo: unexpected call to Save")
	}
	return f.OnSave(ctx, projectID, snapshot)
}

func (f *fkSnapshotRepo) ListByProject(ctx context.Context, projectID string) ([]models.Snapshot, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkSnapshotRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkSnapshotRepo) GetByID(ctx context.Context, snapshotID string) (*models.Snapshot, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkSnapshotRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, snapshotID)
}

func (f *fkSnapshotRepo) Delete(ctx context.Context, snapshotID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkSnapshotRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, snapshotID)
}

type fkCustomElementRepo struct {
	Calls        []string
	OnList       func(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error)
	OnGetByID    func(ctx context.Context, id, userID string) (*models.CustomElement, error)
	OnCreate     func(ctx context.Context, customElement *models.CustomElement) (*models.CustomElement, error)
	OnUpdate     func(ctx context.Context, id, userID string, updates map[string]any) (*models.CustomElement, error)
	OnDelete     func(ctx context.Context, id, userID string) error
	OnListPublic func(ctx context.Context, category *string, limit, offset int) ([]models.CustomElement, error)
	OnDuplicate  func(ctx context.Context, id, userID, newName string) (*models.CustomElement, error)
}

func (f *fkCustomElementRepo) List(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error) {
	f.Calls = append(f.Calls, "List")
	if f.OnList == nil {
		panic("fkCustomElementRepo: unexpected call to List")
	}
	return f.OnList(ctx, userID, isPublic)
}

func (f *fkCustomElementRepo) GetByID(ctx context.Context, id, userID string) (*models.CustomElement, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkCustomElementRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id, userID)
}

func (f *fkCustomElementRepo) Create(ctx context.Context, customElement *models.CustomElement) (*models.CustomElement, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkCustomElementRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, customElement)
}

func (f *fkCustomElementRepo) Update(ctx context.Context, id, userID string, updates map[string]any) (*models.CustomElement, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkCustomElementRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, userID, updates)
}

func (f *fkCustomElementRepo) Delete(ctx context.Context, id, userID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkCustomElementRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id, userID)
}

func (f *fkCustomElementRepo) ListPublic(ctx context.Context, category *string, limit, offset int) ([]models.CustomElement, error) {
	f.Calls = append(f.Calls, "ListPublic")
	if f.OnListPublic == nil {
		panic("fkCustomElementRepo: unexpected call to ListPublic")
	}
	return f.OnListPublic(ctx, category, limit, offset)
}

func (f *fkCustomElementRepo) Duplicate(ctx context.Context, id, userID, newName string) (*models.CustomElement, error) {
	f.Calls = append(f.Calls, "Duplicate")
	if f.OnDuplicate == nil {
		panic("fkCustomElementRepo: unexpected call to Duplicate")
	}
	return f.OnDuplicate(ctx, id, userID, newName)
}

type fkCustomElementTypeRepo struct {
	Calls       []string
	OnList      func(ctx context.Context) ([]models.CustomElementType, error)
	OnGetByID   func(ctx context.Context, id string) (*models.CustomElementType, error)
	OnGetByName func(ctx context.Context, name string) (*models.CustomElementType, error)
	OnCreate    func(ctx context.Context, customElementType *models.CustomElementType) (*models.CustomElementType, error)
	OnUpdate    func(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error)
	OnDelete    func(ctx context.Context, id string) error
}

func (f *fkCustomElementTypeRepo) List(ctx context.Context) ([]models.CustomElementType, error) {
	f.Calls = append(f.Calls, "List")
	if f.OnList == nil {
		panic("fkCustomElementTypeRepo: unexpected call to List")
	}
	return f.OnList(ctx)
}

func (f *fkCustomElementTypeRepo) GetByID(ctx context.Context, id string) (*models.CustomElementType, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkCustomElementTypeRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkCustomElementTypeRepo) GetByName(ctx context.Context, name string) (*models.CustomElementType, error) {
	f.Calls = append(f.Calls, "GetByName")
	if f.OnGetByName == nil {
		panic("fkCustomElementTypeRepo: unexpected call to GetByName")
	}
	return f.OnGetByName(ctx, name)
}

func (f *fkCustomElementTypeRepo) Create(ctx context.Context, customElementType *models.CustomElementType) (*models.CustomElementType, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkCustomElementTypeRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, customElementType)
}

func (f *fkCustomElementTypeRepo) Update(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkCustomElementTypeRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, updates)
}

func (f *fkCustomElementTypeRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkCustomElementTypeRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

type fkEventWorkflowRepo struct {
	Calls                       []string
	OnCreate                    func(ctx context.Context, workflow *models.EventWorkflow) (*models.EventWorkflow, error)
	OnGetByID                   func(ctx context.Context, id string) (*models.EventWorkflow, error)
	OnListByProject             func(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	OnListByProjectWithElements func(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	OnListEnabledByProject      func(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	OnListByName                func(ctx context.Context, projectID, name string) ([]models.EventWorkflow, error)
	OnUpdate                    func(ctx context.Context, id string, workflow *models.EventWorkflow) (*models.EventWorkflow, error)
	OnSetEnabled                func(ctx context.Context, id string, enabled bool) error
	OnDelete                    func(ctx context.Context, id string) error
	OnDeleteByProject           func(ctx context.Context, projectID string) error
	OnCountByProject            func(ctx context.Context, projectID string) (int64, error)
	OnExistsByName              func(ctx context.Context, projectID, name, excludeID string) (bool, error)
	OnListWithFilters           func(ctx context.Context, projectID string, enabled *bool, searchName string) ([]models.EventWorkflow, error)
}

func (f *fkEventWorkflowRepo) Create(ctx context.Context, workflow *models.EventWorkflow) (*models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkEventWorkflowRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, workflow)
}

func (f *fkEventWorkflowRepo) GetByID(ctx context.Context, id string) (*models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkEventWorkflowRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkEventWorkflowRepo) ListByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkEventWorkflowRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkEventWorkflowRepo) ListByProjectWithElements(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByProjectWithElements")
	if f.OnListByProjectWithElements == nil {
		panic("fkEventWorkflowRepo: unexpected call to ListByProjectWithElements")
	}
	return f.OnListByProjectWithElements(ctx, projectID)
}

func (f *fkEventWorkflowRepo) ListEnabledByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "ListEnabledByProject")
	if f.OnListEnabledByProject == nil {
		panic("fkEventWorkflowRepo: unexpected call to ListEnabledByProject")
	}
	return f.OnListEnabledByProject(ctx, projectID)
}

func (f *fkEventWorkflowRepo) ListByName(ctx context.Context, projectID, name string) ([]models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByName")
	if f.OnListByName == nil {
		panic("fkEventWorkflowRepo: unexpected call to ListByName")
	}
	return f.OnListByName(ctx, projectID, name)
}

func (f *fkEventWorkflowRepo) Update(ctx context.Context, id string, workflow *models.EventWorkflow) (*models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkEventWorkflowRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, workflow)
}

func (f *fkEventWorkflowRepo) SetEnabled(ctx context.Context, id string, enabled bool) error {
	f.Calls = append(f.Calls, "SetEnabled")
	if f.OnSetEnabled == nil {
		panic("fkEventWorkflowRepo: unexpected call to SetEnabled")
	}
	return f.OnSetEnabled(ctx, id, enabled)
}

func (f *fkEventWorkflowRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkEventWorkflowRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

func (f *fkEventWorkflowRepo) DeleteByProject(ctx context.Context, projectID string) error {
	f.Calls = append(f.Calls, "DeleteByProject")
	if f.OnDeleteByProject == nil {
		panic("fkEventWorkflowRepo: unexpected call to DeleteByProject")
	}
	return f.OnDeleteByProject(ctx, projectID)
}

func (f *fkEventWorkflowRepo) CountByProject(ctx context.Context, projectID string) (int64, error) {
	f.Calls = append(f.Calls, "CountByProject")
	if f.OnCountByProject == nil {
		panic("fkEventWorkflowRepo: unexpected call to CountByProject")
	}
	return f.OnCountByProject(ctx, projectID)
}

func (f *fkEventWorkflowRepo) ExistsByName(ctx context.Context, projectID, name, excludeID string) (bool, error) {
	f.Calls = append(f.Calls, "ExistsByName")
	if f.OnExistsByName == nil {
		panic("fkEventWorkflowRepo: unexpected call to ExistsByName")
	}
	return f.OnExistsByName(ctx, projectID, name, excludeID)
}

func (f *fkEventWorkflowRepo) ListWithFilters(ctx context.Context, projectID string, enabled *bool, searchName string) ([]models.EventWorkflow, error) {
	f.Calls = append(f.Calls, "ListWithFilters")
	if f.OnListWithFilters == nil {
		panic("fkEventWorkflowRepo: unexpected call to ListWithFilters")
	}
	return f.OnListWithFilters(ctx, projectID, enabled, searchName)
}

type fkElementEventWorkflowRepo struct {
	Calls              []string
	OnCreate           func(ctx context.Context, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error)
	OnGetByID          func(ctx context.Context, id string) (*models.ElementEventWorkflow, error)
	OnListAll          func(ctx context.Context) ([]models.ElementEventWorkflow, error)
	OnListByElement    func(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error)
	OnListByWorkflow   func(ctx context.Context, workflowID string) ([]models.ElementEventWorkflow, error)
	OnListByEvent      func(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error)
	OnListByFilters    func(ctx context.Context, elementID, workflowID, eventName string) ([]models.ElementEventWorkflow, error)
	OnUpdate           func(ctx context.Context, id string, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error)
	OnDelete           func(ctx context.Context, id string) error
	OnDeleteByElement  func(ctx context.Context, elementID string) error
	OnDeleteByWorkflow func(ctx context.Context, workflowID string) error
	OnListByPage       func(ctx context.Context, pageID string) ([]models.ElementEventWorkflow, error)
	OnIsLinked         func(ctx context.Context, elementID, workflowID, eventName string) (bool, error)
}

func (f *fkElementEventWorkflowRepo) Create(ctx context.Context, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, eew)
}

func (f *fkElementEventWorkflowRepo) GetByID(ctx context.Context, id string) (*models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkElementEventWorkflowRepo) ListAll(ctx context.Context) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListAll")
	if f.OnListAll == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListAll")
	}
	return f.OnListAll(ctx)
}

func (f *fkElementEventWorkflowRepo) ListByElement(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByElement")
	if f.OnListByElement == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListByElement")
	}
	return f.OnListByElement(ctx, elementID)
}

func (f *fkElementEventWorkflowRepo) ListByWorkflow(ctx context.Context, workflowID string) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByWorkflow")
	if f.OnListByWorkflow == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListByWorkflow")
	}
	return f.OnListByWorkflow(ctx, workflowID)
}

func (f *fkElementEventWorkflowRepo) ListByEvent(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByEvent")
	if f.OnListByEvent == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListByEvent")
	}
	return f.OnListByEvent(ctx, eventName)
}

func (f *fkElementEventWorkflowRepo) ListByFilters(ctx context.Context, elementID, workflowID, eventName string) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByFilters")
	if f.OnListByFilters == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListByFilters")
	}
	return f.OnListByFilters(ctx, elementID, workflowID, eventName)
}

func (f *fkElementEventWorkflowRepo) Update(ctx context.Context, id string, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, id, eew)
}

func (f *fkElementEventWorkflowRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

func (f *fkElementEventWorkflowRepo) DeleteByElement(ctx context.Context, elementID string) error {
	f.Calls = append(f.Calls, "DeleteByElement")
	if f.OnDeleteByElement == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to DeleteByElement")
	}
	return f.OnDeleteByElement(ctx, elementID)
}

func (f *fkElementEventWorkflowRepo) DeleteByWorkflow(ctx context.Context, workflowID string) error {
	f.Calls = append(f.Calls, "DeleteByWorkflow")
	if f.OnDeleteByWorkflow == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to DeleteByWorkflow")
	}
	return f.OnDeleteByWorkflow(ctx, workflowID)
}

func (f *fkElementEventWorkflowRepo) ListByPage(ctx context.Context, pageID string) ([]models.ElementEventWorkflow, error) {
	f.Calls = append(f.Calls, "ListByPage")
	if f.OnListByPage == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to ListByPage")
	}
	return f.OnListByPage(ctx, pageID)
}

func (f *fkElementEventWorkflowRepo) IsLinked(ctx context.Context, elementID, workflowID, eventName string) (bool, error) {
	f.Calls = append(f.Calls, "IsLinked")
	if f.OnIsLinked == nil {
		panic("fkElementEventWorkflowRepo: unexpected call to IsLinked")
	}
	return f.OnIsLinked(ctx, elementID, workflowID, eventName)
}
