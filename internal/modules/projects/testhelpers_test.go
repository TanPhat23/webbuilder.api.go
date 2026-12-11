package projects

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
	errInternal = errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)
	errBoom     = errors.New("boom")
)

const leakMarker = "10.0.0.5"

func strp(s string) *string { return &s }

func rawp(s string) *json.RawMessage {
	r := json.RawMessage(s)
	return &r
}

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

func countRow(n int64) ([]string, [][]driver.Value) {
	return []string{"count"}, [][]driver.Value{{n}}
}

type fkProjectRepo struct {
	Calls                  []string
	OnGetPublicByID        func(ctx context.Context, projectID string) (*models.Project, error)
	OnGetPublicBySubdomain func(ctx context.Context, subdomain string) (*models.Project, error)
	OnGetByID              func(ctx context.Context, projectID string, userID string) (*models.Project, error)
	OnGetWithAccess        func(ctx context.Context, projectID string, userID string) (*models.Project, error)
	OnListByUser           func(ctx context.Context, userID string) ([]models.Project, error)
	OnListByCollaborator   func(ctx context.Context, userID string) ([]models.Project, error)
	OnListPages            func(ctx context.Context, projectID string, userID string) ([]models.Page, error)
	OnCreate               func(ctx context.Context, project *models.Project) error
	OnCreateWithPage       func(ctx context.Context, project *models.Project, page *models.Page) error
	OnGetAccess            func(ctx context.Context, projectID string, userID string) (*models.ProjectAccess, error)
	OnUpdate               func(ctx context.Context, projectID string, userID string, updates map[string]any) (*models.Project, error)
	OnUpdateFields         func(ctx context.Context, projectID string, userID string, updates map[string]any) (*models.Project, error)
	OnTransferOwnership    func(ctx context.Context, projectID string, currentOwnerID string, newOwnerID string) error
	OnDelete               func(ctx context.Context, projectID string, userID string) error
	OnHardDelete           func(ctx context.Context, projectID string, userID string) error
	OnRestore              func(ctx context.Context, projectID string, userID string) error
	OnExistsForUser        func(ctx context.Context, projectID string, userID string) (bool, error)
	OnGetWithLock          func(ctx context.Context, projectID string, userID string) (*models.Project, error)
}

func (f *fkProjectRepo) GetPublicByID(ctx context.Context, projectID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetPublicByID")
	if f.OnGetPublicByID == nil {
		panic("fkProjectRepo: unexpected call to GetPublicByID")
	}
	return f.OnGetPublicByID(ctx, projectID)
}

func (f *fkProjectRepo) GetPublicBySubdomain(ctx context.Context, subdomain string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetPublicBySubdomain")
	if f.OnGetPublicBySubdomain == nil {
		panic("fkProjectRepo: unexpected call to GetPublicBySubdomain")
	}
	return f.OnGetPublicBySubdomain(ctx, subdomain)
}

func (f *fkProjectRepo) GetPublicByDomain(context.Context, string) (*models.Project, error) {
	return nil, ErrProjectNotFound
}

func (f *fkProjectRepo) CreatePublishSnapshot(context.Context, string, string, string) (*models.PublishSnapshot, *models.Project, error) {
	return nil, nil, nil
}

func (f *fkProjectRepo) Unpublish(context.Context, string) (*models.Project, error) {
	return nil, nil
}

func (f *fkProjectRepo) ListPublishSnapshots(context.Context, string) ([]models.PublishSnapshotSummary, error) {
	return nil, nil
}

func (f *fkProjectRepo) RollbackPublishSnapshot(context.Context, string, string) (*models.Project, error) {
	return nil, nil
}

func (f *fkProjectRepo) UpdateCustomDomain(context.Context, string, *string, *string) (*models.Project, error) {
	return nil, nil
}

func (f *fkProjectRepo) MarkCustomDomainVerified(context.Context, string) (*models.Project, error) {
	return nil, nil
}

func (f *fkProjectRepo) GetByID(ctx context.Context, projectID string, userID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkProjectRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, projectID, userID)
}

func (f *fkProjectRepo) GetWithAccess(ctx context.Context, projectID string, userID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetWithAccess")
	if f.OnGetWithAccess == nil {
		panic("fkProjectRepo: unexpected call to GetWithAccess")
	}
	return f.OnGetWithAccess(ctx, projectID, userID)
}

func (f *fkProjectRepo) ListByUser(ctx context.Context, userID string) ([]models.Project, error) {
	f.Calls = append(f.Calls, "ListByUser")
	if f.OnListByUser == nil {
		panic("fkProjectRepo: unexpected call to ListByUser")
	}
	return f.OnListByUser(ctx, userID)
}

func (f *fkProjectRepo) ListByCollaborator(ctx context.Context, userID string) ([]models.Project, error) {
	f.Calls = append(f.Calls, "ListByCollaborator")
	if f.OnListByCollaborator == nil {
		panic("fkProjectRepo: unexpected call to ListByCollaborator")
	}
	return f.OnListByCollaborator(ctx, userID)
}

func (f *fkProjectRepo) ListPages(ctx context.Context, projectID string, userID string) ([]models.Page, error) {
	f.Calls = append(f.Calls, "ListPages")
	if f.OnListPages == nil {
		panic("fkProjectRepo: unexpected call to ListPages")
	}
	return f.OnListPages(ctx, projectID, userID)
}

func (f *fkProjectRepo) Create(ctx context.Context, project *models.Project) error {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkProjectRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, project)
}

func (f *fkProjectRepo) CreateWithPage(ctx context.Context, project *models.Project, page *models.Page) error {
	f.Calls = append(f.Calls, "CreateWithPage")
	if f.OnCreateWithPage == nil {
		panic("fkProjectRepo: unexpected call to CreateWithPage")
	}
	return f.OnCreateWithPage(ctx, project, page)
}

func (f *fkProjectRepo) GetAccess(ctx context.Context, projectID string, userID string) (*models.ProjectAccess, error) {
	f.Calls = append(f.Calls, "GetAccess")
	if f.OnGetAccess == nil {
		panic("fkProjectRepo: unexpected call to GetAccess")
	}
	return f.OnGetAccess(ctx, projectID, userID)
}

func (f *fkProjectRepo) Update(ctx context.Context, projectID string, userID string, updates map[string]any) (*models.Project, error) {
	f.Calls = append(f.Calls, "Update")
	if f.OnUpdate == nil {
		panic("fkProjectRepo: unexpected call to Update")
	}
	return f.OnUpdate(ctx, projectID, userID, updates)
}

func (f *fkProjectRepo) UpdateFields(ctx context.Context, projectID string, userID string, updates map[string]any) (*models.Project, error) {
	f.Calls = append(f.Calls, "UpdateFields")
	if f.OnUpdateFields != nil {
		return f.OnUpdateFields(ctx, projectID, userID, updates)
	}
	if f.OnUpdate != nil {
		return f.OnUpdate(ctx, projectID, userID, updates)
	}
	panic("fkProjectRepo: unexpected call to UpdateFields")
}

func (f *fkProjectRepo) TransferOwnership(ctx context.Context, projectID string, currentOwnerID string, newOwnerID string) error {
	f.Calls = append(f.Calls, "TransferOwnership")
	if f.OnTransferOwnership == nil {
		panic("fkProjectRepo: unexpected call to TransferOwnership")
	}
	return f.OnTransferOwnership(ctx, projectID, currentOwnerID, newOwnerID)
}

func (f *fkProjectRepo) Delete(ctx context.Context, projectID string, userID string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkProjectRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, projectID, userID)
}

func (f *fkProjectRepo) HardDelete(ctx context.Context, projectID string, userID string) error {
	f.Calls = append(f.Calls, "HardDelete")
	if f.OnHardDelete == nil {
		panic("fkProjectRepo: unexpected call to HardDelete")
	}
	return f.OnHardDelete(ctx, projectID, userID)
}

func (f *fkProjectRepo) Restore(ctx context.Context, projectID string, userID string) error {
	f.Calls = append(f.Calls, "Restore")
	if f.OnRestore == nil {
		panic("fkProjectRepo: unexpected call to Restore")
	}
	return f.OnRestore(ctx, projectID, userID)
}

func (f *fkProjectRepo) ExistsForUser(ctx context.Context, projectID string, userID string) (bool, error) {
	f.Calls = append(f.Calls, "ExistsForUser")
	if f.OnExistsForUser == nil {
		panic("fkProjectRepo: unexpected call to ExistsForUser")
	}
	return f.OnExistsForUser(ctx, projectID, userID)
}

func (f *fkProjectRepo) GetWithLock(ctx context.Context, projectID string, userID string) (*models.Project, error) {
	f.Calls = append(f.Calls, "GetWithLock")
	if f.OnGetWithLock == nil {
		panic("fkProjectRepo: unexpected call to GetWithLock")
	}
	return f.OnGetWithLock(ctx, projectID, userID)
}

func (f *fkProjectRepo) Called(name string) bool {
	for _, c := range f.Calls {
		if c == name {
			return true
		}
	}
	return false
}

type fkCollaboratorRepo struct {
	Calls                    []string
	OnCreate                 func(ctx context.Context, collaborator *models.Collaborator) (*models.Collaborator, error)
	OnListByProject          func(ctx context.Context, projectID string) ([]models.Collaborator, error)
	OnGetByID                func(ctx context.Context, id string) (*models.Collaborator, error)
	OnUpdateRole             func(ctx context.Context, id string, role models.CollaboratorRole) error
	OnDelete                 func(ctx context.Context, id string) error
	OnIsCollaborator         func(ctx context.Context, projectID string, userID string) (bool, error)
	OnGetByProjectAndUser    func(ctx context.Context, projectID string, userID string) (*models.Collaborator, error)
	OnDeleteByProjectAndUser func(ctx context.Context, projectID string, userID string) (bool, error)
}

func (f *fkCollaboratorRepo) Create(ctx context.Context, collaborator *models.Collaborator) (*models.Collaborator, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkCollaboratorRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, collaborator)
}

func (f *fkCollaboratorRepo) ListByProject(ctx context.Context, projectID string) ([]models.Collaborator, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkCollaboratorRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkCollaboratorRepo) GetByID(ctx context.Context, id string) (*models.Collaborator, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkCollaboratorRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkCollaboratorRepo) UpdateRole(ctx context.Context, id string, role models.CollaboratorRole) error {
	f.Calls = append(f.Calls, "UpdateRole")
	if f.OnUpdateRole == nil {
		panic("fkCollaboratorRepo: unexpected call to UpdateRole")
	}
	return f.OnUpdateRole(ctx, id, role)
}

func (f *fkCollaboratorRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkCollaboratorRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

func (f *fkCollaboratorRepo) IsCollaborator(ctx context.Context, projectID string, userID string) (bool, error) {
	f.Calls = append(f.Calls, "IsCollaborator")
	if f.OnIsCollaborator == nil {
		panic("fkCollaboratorRepo: unexpected call to IsCollaborator")
	}
	return f.OnIsCollaborator(ctx, projectID, userID)
}

func (f *fkCollaboratorRepo) GetByProjectAndUser(ctx context.Context, projectID string, userID string) (*models.Collaborator, error) {
	f.Calls = append(f.Calls, "GetByProjectAndUser")
	if f.OnGetByProjectAndUser == nil {
		return nil, nil
	}
	return f.OnGetByProjectAndUser(ctx, projectID, userID)
}

func (f *fkCollaboratorRepo) DeleteByProjectAndUser(ctx context.Context, projectID string, userID string) (bool, error) {
	f.Calls = append(f.Calls, "DeleteByProjectAndUser")
	if f.OnDeleteByProjectAndUser == nil {
		panic("fkCollaboratorRepo: unexpected call to DeleteByProjectAndUser")
	}
	return f.OnDeleteByProjectAndUser(ctx, projectID, userID)
}

type fkInvitationRepo struct {
	Calls                  []string
	OnCreate               func(ctx context.Context, invitation *models.Invitation) (*models.Invitation, error)
	OnListByProject        func(ctx context.Context, projectID string) ([]models.Invitation, error)
	OnGetByID              func(ctx context.Context, id string) (*models.Invitation, error)
	OnGetByToken           func(ctx context.Context, token string) (*models.Invitation, error)
	OnAccept               func(ctx context.Context, token string, userID string) error
	OnDelete               func(ctx context.Context, id string) error
	OnUpdateStatus         func(ctx context.Context, id string, status models.InvitationStatus) error
	OnCancel               func(ctx context.Context, id string) error
	OnListPendingByProject func(ctx context.Context, projectID string) ([]models.Invitation, error)
}

func (f *fkInvitationRepo) Create(ctx context.Context, invitation *models.Invitation) (*models.Invitation, error) {
	f.Calls = append(f.Calls, "Create")
	if f.OnCreate == nil {
		panic("fkInvitationRepo: unexpected call to Create")
	}
	return f.OnCreate(ctx, invitation)
}

func (f *fkInvitationRepo) ListByProject(ctx context.Context, projectID string) ([]models.Invitation, error) {
	f.Calls = append(f.Calls, "ListByProject")
	if f.OnListByProject == nil {
		panic("fkInvitationRepo: unexpected call to ListByProject")
	}
	return f.OnListByProject(ctx, projectID)
}

func (f *fkInvitationRepo) GetByID(ctx context.Context, id string) (*models.Invitation, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkInvitationRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, id)
}

func (f *fkInvitationRepo) GetByToken(ctx context.Context, token string) (*models.Invitation, error) {
	f.Calls = append(f.Calls, "GetByToken")
	if f.OnGetByToken == nil {
		panic("fkInvitationRepo: unexpected call to GetByToken")
	}
	return f.OnGetByToken(ctx, token)
}

func (f *fkInvitationRepo) Accept(ctx context.Context, token string, userID string) error {
	f.Calls = append(f.Calls, "Accept")
	if f.OnAccept == nil {
		panic("fkInvitationRepo: unexpected call to Accept")
	}
	return f.OnAccept(ctx, token, userID)
}

func (f *fkInvitationRepo) Delete(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Delete")
	if f.OnDelete == nil {
		panic("fkInvitationRepo: unexpected call to Delete")
	}
	return f.OnDelete(ctx, id)
}

func (f *fkInvitationRepo) UpdateStatus(ctx context.Context, id string, status models.InvitationStatus) error {
	f.Calls = append(f.Calls, "UpdateStatus")
	if f.OnUpdateStatus == nil {
		panic("fkInvitationRepo: unexpected call to UpdateStatus")
	}
	return f.OnUpdateStatus(ctx, id, status)
}

func (f *fkInvitationRepo) Cancel(ctx context.Context, id string) error {
	f.Calls = append(f.Calls, "Cancel")
	if f.OnCancel == nil {
		panic("fkInvitationRepo: unexpected call to Cancel")
	}
	return f.OnCancel(ctx, id)
}

func (f *fkInvitationRepo) ListPendingByProject(ctx context.Context, projectID string) ([]models.Invitation, error) {
	f.Calls = append(f.Calls, "ListPendingByProject")
	if f.OnListPendingByProject == nil {
		panic("fkInvitationRepo: unexpected call to ListPendingByProject")
	}
	return f.OnListPendingByProject(ctx, projectID)
}

type fkUserRepo struct {
	Calls     []string
	OnGetByID func(ctx context.Context, userID string) (*models.User, error)
}

func (f *fkUserRepo) GetByID(ctx context.Context, userID string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByID")
	if f.OnGetByID == nil {
		panic("fkUserRepo: unexpected call to GetByID")
	}
	return f.OnGetByID(ctx, userID)
}
