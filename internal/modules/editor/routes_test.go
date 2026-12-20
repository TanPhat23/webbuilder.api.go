package editor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"
)

func openLibraryTestDB(t *testing.T) (*gorm.DB, [2]string) {
	t.Helper()
	dsn := os.Getenv("UUID_GORM_TEST_DSN")
	if dsn == "" {
		t.Skip("requires dedicated migrated PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	users := [2]string{uuid.NewString(), uuid.NewString()}
	for _, id := range users {
		if err := db.Exec(`INSERT INTO "User" ("Id", "Email", "CreatedAt", "UpdatedAt") VALUES (?, ?, NOW(), NOW())`, id, id+"@example.invalid").Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Exec(`DELETE FROM "User" WHERE "Id" = ?`, id).Error; err != nil {
				t.Error(err)
			}
		})
	}
	return db, users
}

func testRouteResponse(t *testing.T, app *fiber.App, req *http.Request, want int) []byte {
	t.Helper()
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s: got %d (%s), want %d", req.Method, req.URL, res.StatusCode, body, want)
	}
	return body
}

func newTestModuleRouter(app *fiber.App, projects ProjectAccess) *httpx.Router {
	api := app.Group("/api/v1")
	authMW := func(c fiber.Ctx) error {
		if uid := c.Get("Test-User"); uid != "" {
			auth.SetFiber(c, auth.Identity{UserID: uid, AuthMethod: "zitadel"})
			return c.Next()
		}
		if uid, ok := c.Locals("userId").(string); ok && uid != "" {
			return c.Next()
		}
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Unauthorized"})
	}
	var authorizer httpx.ProjectAuthorizer
	if projects != nil {
		authorizer = newProjectAuthorizer(projects)
	}
	return httpx.NewRouter(api, authMW, authorizer)
}

func TestModuleNilDBSafetyAndGetters(t *testing.T) {
	var nilMod *Module
	if nilMod.PageRepo() != nil || nilMod.ElementService() != nil || nilMod.GRPCElementService() != nil {
		t.Fatal("nil module getters must return nil")
	}

	m := New(Deps{})
	if m.PageRepo() != nil || m.ElementService() != nil || m.GRPCElementService() != nil {
		t.Fatal("empty deps module getters must return nil")
	}

	app := fiber.New(configs.Fiber())
	router := newTestModuleRouter(app, nil)
	m.RegisterRoutes(router)

	for _, tc := range []struct {
		method, path, user string
	}{
		{http.MethodGet, "/api/v1/pages/public/p1", ""},
		{http.MethodGet, "/api/v1/pages/public/p1/pg1", ""},
		{http.MethodGet, "/api/v1/pages/p1", "u1"},
		{http.MethodGet, "/api/v1/elements/public/p1", ""},
		{http.MethodGet, "/api/v1/elements/public/by-pages?projectId=p1&pageIds=pg1", ""},
		{http.MethodGet, "/api/v1/elements/p1", "u1"},
		{http.MethodGet, "/api/v1/custom-elements", "u1"},
		{http.MethodGet, "/api/v1/custom-element-types", "u1"},
		{http.MethodGet, "/api/v1/event-workflows/w1", "u1"},
		{http.MethodGet, "/api/v1/element-event-workflows/e1", "u1"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.user != "" {
			req.Header.Set("Test-User", tc.user)
		}
		testRouteResponse(t, app, req, fiber.StatusServiceUnavailable)
	}
}

func TestModuleNoRouteIsShadowed(t *testing.T) {
	app := fiber.New(configs.Fiber())
	router := newTestModuleRouter(app, nil)
	New(Deps{}).RegisterRoutes(router)

	segments := func(path string) []string {
		return strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	}
	covers := func(earlier, later string) bool {
		e, l := segments(earlier), segments(later)
		if len(e) != len(l) {
			return false
		}
		for i := range e {
			if strings.HasPrefix(e[i], ":") {
				continue
			}
			if e[i] != l[i] || strings.HasPrefix(l[i], ":") {
				return false
			}
		}
		return true
	}

	routes := app.GetRoutes()
	for i, r := range routes {
		if r.Method == "HEAD" || r.Method == "USE" {
			continue
		}
		for _, e := range routes[:i] {
			if e.Method == r.Method && covers(e.Path, r.Path) {
				t.Errorf("%s %s is unreachable: %s is registered first", r.Method, r.Path, e.Path)
				break
			}
		}
	}
}

func TestModulePrivateRoutesRejectUnauthenticated(t *testing.T) {
	app := fiber.New(configs.Fiber())
	router := newTestModuleRouter(app, &fkProjectRepo{})
	New(Deps{
		PageRepo:                 &fkPageRepo{},
		ElementRepo:              &fkElementRepo{},
		CustomElementRepo:        &fkCustomElementRepo{},
		CustomElementTypeRepo:    &fkCustomElementTypeRepo{},
		SnapshotRepo:             &fkSnapshotRepo{},
		EventWorkflowRepo:        &fkEventWorkflowRepo{},
		ElementEventWorkflowRepo: &fkElementEventWorkflowRepo{},
		Projects:                 &fkProjectRepo{},
	}).RegisterRoutes(router)

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/v1/pages/p1"},
		{http.MethodGet, "/api/v1/pages/p1/pg1"},
		{http.MethodPost, "/api/v1/pages/p1"},
		{http.MethodPatch, "/api/v1/pages/p1/pg1"},
		{http.MethodDelete, "/api/v1/pages/p1/pg1"},
		{http.MethodGet, "/api/v1/elements/by-pages?projectId=p1&pageIds=pg1"},
		{http.MethodGet, "/api/v1/elements/p1"},
		{http.MethodGet, "/api/v1/custom-elements"},
		{http.MethodPost, "/api/v1/custom-elements"},
		{http.MethodGet, "/api/v1/custom-element-types"},
		{http.MethodPost, "/api/v1/snapshots/p1/save"},
		{http.MethodGet, "/api/v1/snapshots/p1"},
		{http.MethodGet, "/api/v1/projects/p1/event-workflows"},
		{http.MethodGet, "/api/v1/event-workflows/w1"},
		{http.MethodGet, "/api/v1/element-event-workflows/page/pg1"},
		{http.MethodGet, "/api/v1/element-event-workflows/l1"},
	} {
		testRouteResponse(t, app, httptest.NewRequest(tc.method, tc.path, nil), fiber.StatusUnauthorized)
	}
}

func componentPageTestApp(t *testing.T) (*fiber.App, string, *gorm.DB) {
	t.Helper()
	db, users := openLibraryTestDB(t)
	owner := users[0]
	projectID := owner + "-project"
	if err := db.Exec(`INSERT INTO "Project" ("Id", "Name", "OwnerId", "Published", "CreatedAt", "UpdatedAt") VALUES (?, 'Site', ?, true, NOW(), NOW())`, projectID, owner).Error; err != nil {
		t.Fatal(err)
	}
	projects := &postgresProjectAccessStub{db: db, owner: owner}
	app := fiber.New(configs.Fiber())
	app.Use(func(c fiber.Ctx) error {
		c.Locals("userId", owner)
		return c.Next()
	})
	router := newTestModuleRouter(app, projects)
	m := New(Deps{DB: db, Projects: projects})
	m.RegisterRoutes(router)
	return app, projectID, db
}

type postgresProjectAccessStub struct {
	db    *gorm.DB
	owner string
}

func (s *postgresProjectAccessStub) GetPublicByID(ctx context.Context, projectID string) (*models.Project, error) {
	var p models.Project
	err := s.db.WithContext(ctx).Where(`"Id" = ? AND "Published" = true AND "DeletedAt" IS NULL`, projectID).First(&p).Error
	if err != nil {
		return nil, ErrProjectNotFound
	}
	return &p, nil
}

func (s *postgresProjectAccessStub) GetWithAccess(ctx context.Context, projectID, userID string) (*models.Project, error) {
	var p models.Project
	err := s.db.WithContext(ctx).Where(`"Id" = ? AND "OwnerId" = ? AND "DeletedAt" IS NULL`, projectID, userID).First(&p).Error
	if err != nil {
		return nil, ErrProjectNotFound
	}
	return &p, nil
}

func (s *postgresProjectAccessStub) GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error) {
	if _, err := s.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return &models.ProjectAccess{ProjectId: projectID, UserId: userID, Role: models.RoleOwner, IsOwner: true}, nil
}

func TestComponentPagesAreEditorOnly(t *testing.T) {
	app, projectID, _ := componentPageTestApp(t)
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return testRouteResponse(t, app, req, want)
	}

	private := "/api/v1/pages/" + projectID
	public := "/api/v1/pages/public/" + projectID
	var home, component models.Page
	for _, input := range []struct {
		body string
		page *models.Page
	}{
		{`{"name":"Home","type":"sp","styles":{}}`, &home},
		{`{"name":"Card","type":"cp","styles":{}}`, &component},
	} {
		if err := json.Unmarshal(request(http.MethodPost, private, input.body, 201), input.page); err != nil {
			t.Fatal(err)
		}
	}

	assertPages := func(path string, want ...models.Page) {
		t.Helper()
		var pages []models.Page
		if err := json.Unmarshal(request(http.MethodGet, path, "", 200), &pages); err != nil {
			t.Fatal(err)
		}
		if len(pages) != len(want) {
			t.Fatalf("%s returned %d pages, want %d", path, len(pages), len(want))
		}
		for i, page := range pages {
			if page.Id != want[i].Id || page.Type != want[i].Type {
				t.Fatalf("%s page %d = %s (%s), want %s (%s)", path, i, page.Id, page.Type, want[i].Id, want[i].Type)
			}
		}
	}

	assertPages(public, home)
	assertPages(private, home, component)
	request(http.MethodGet, private+"/"+component.Id, "", 200)
	request(http.MethodGet, public+"/"+home.Id, "", 200)
	request(http.MethodGet, public+"/"+component.Id, "", 404)
}

func TestComponentPageUpdatesAndDeletion(t *testing.T) {
	app, projectID, db := componentPageTestApp(t)
	path := "/api/v1/pages/" + projectID
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"name":"Card","type":"cp"}`))
	req.Header.Set("Content-Type", "application/json")
	var page models.Page
	if err := json.Unmarshal(testRouteResponse(t, app, req, 201), &page); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPatch, path+"/"+page.Id, strings.NewReader(`{"name":"Pricing card","type":"cp"}`))
	req.Header.Set("Content-Type", "application/json")
	if err := json.Unmarshal(testRouteResponse(t, app, req, 200), &page); err != nil || page.Name != "Pricing card" || page.Type != "cp" {
		t.Fatalf("updated page = %+v, %v", page, err)
	}
	if err := db.Exec(`INSERT INTO "Element" ("Id", "PageId", "Type") VALUES ('root-' || ?, ?, 'Section')`, page.Id, page.Id).Error; err != nil {
		t.Fatal(err)
	}
	elements := "/api/v1/elements/public/" + projectID
	byPages := "/api/v1/elements/public/by-pages?projectId=" + projectID + "&pageIds=" + page.Id
	for _, route := range []string{elements, byPages} {
		body := testRouteResponse(t, app, httptest.NewRequest(http.MethodGet, route, nil), 200)
		if !strings.Contains(string(body), "root-"+page.Id) {
			t.Fatalf("master elements missing from %s: %s", route, body)
		}
	}
	testRouteResponse(t, app, httptest.NewRequest(http.MethodDelete, path+"/"+page.Id, nil), 204)
	for _, route := range []string{path, elements, byPages} {
		body := testRouteResponse(t, app, httptest.NewRequest(http.MethodGet, route, nil), 200)
		if strings.Contains(string(body), page.Id) {
			t.Fatalf("deleted master returned by %s: %s", route, body)
		}
	}
}

func TestCustomElementAccountLibraryCRUD(t *testing.T) {
	db, users := openLibraryTestDB(t)
	app := fiber.New(configs.Fiber())
	router := newTestModuleRouter(app, nil)
	New(Deps{DB: db}).RegisterRoutes(router)

	const path = "/api/v1/custom-elements"
	request := func(method, path, user, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if user != "" {
			req.Header.Set("Test-User", user)
		}
		return testRouteResponse(t, app, req, want)
	}
	readElement := func(body []byte) models.CustomElement {
		t.Helper()
		var element models.CustomElement
		if err := json.Unmarshal(body, &element); err != nil {
			t.Fatal(err)
		}
		return element
	}
	create := func(user, name string, public bool) models.CustomElement {
		t.Helper()
		input := map[string]any{
			"name": name, "description": "Saved card",
			"structure": json.RawMessage(`{"type":"Section","children":[{"type":"Text","content":"Hello"}]}`),
			"isPublic":  public, "version": "2.0.0", "userId": "ignored",
		}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		element := readElement(request(http.MethodPost, path, user, string(body), 201))
		if element.Id == "" || element.UserId != user || element.Name != name || element.IsPublic != public ||
			element.Version != "2.0.0" || element.Description == nil || *element.Description != "Saved card" ||
			!strings.Contains(string(element.Structure), "Hello") {
			t.Fatalf("unexpected snapshot: %+v", element)
		}
		return element
	}
	checkList := func(query, user string, wantIDs ...string) {
		t.Helper()
		body := request(http.MethodGet, path+query, user, "", 200)
		var items []models.CustomElement
		if err := json.Unmarshal(body, &items); err != nil || items == nil || len(items) != len(wantIDs) {
			t.Fatalf("unexpected list: %s (%v)", body, err)
		}
		for i, id := range wantIDs {
			if items[i].Id != id || items[i].UserId != user {
				t.Fatalf("unexpected list: %s", body)
			}
		}
	}

	request(http.MethodGet, path, "", "", 401)
	private := create(users[0], "Card", false)
	other := create(users[1], "Card", true)
	ownPublic := create(users[0], "Navbar", true)
	checkList("", users[0], ownPublic.Id, private.Id)
	checkList("?isPublic=true", users[0], ownPublic.Id)
	checkList("?isPublic=false", users[0], private.Id)
	checkList("", users[1], other.Id)
	request(http.MethodPost, path, users[0], `{"name":"card","structure":{},"version":"1.0.0"}`, 409)
	request(http.MethodGet, path+"/"+private.Id, users[1], "", 404)
	request(http.MethodDelete, path+"/"+ownPublic.Id, users[1], "", 403)
	request(http.MethodPatch, path+"/"+ownPublic.Id, users[1], `{"name":"Another"}`, 403)
	request(http.MethodPatch, path+"/"+ownPublic.Id, users[0], `{"name":"CARD"}`, 409)
	updated := readElement(request(http.MethodPatch, path+"/"+ownPublic.Id, users[0],
		`{"name":"Header","isPublic":false,"structure":{"type":"Frame"}}`, 200))
	if updated.Name != "Header" || updated.IsPublic || !strings.Contains(string(updated.Structure), "Frame") {
		t.Fatalf("updated snapshot = %+v", updated)
	}
	got := readElement(request(http.MethodGet, path+"/"+updated.Id, users[0], "", 200))
	if got.Id != updated.Id || got.Name != "Header" || got.IsPublic {
		t.Fatalf("stored snapshot = %+v", got)
	}
	request(http.MethodDelete, path+"/"+private.Id, users[0], "", 200)
	request(http.MethodDelete, path+"/"+ownPublic.Id, users[0], "", 200)
	request(http.MethodGet, path+"/"+private.Id, users[0], "", 404)
	checkList("", users[0])
	checkList("", users[1], other.Id)
}

func TestCustomElementTypeRoutesRequireAdminForWrites(t *testing.T) {
	t.Setenv("ADMIN_USER_IDS", "admin-1")

	app := fiber.New(configs.Fiber())
	router := newTestModuleRouter(app, nil)
	New(Deps{
		CustomElementTypeRepo: &fkCustomElementTypeRepo{
			OnList: func(context.Context) ([]models.CustomElementType, error) {
				return []models.CustomElementType{{Id: "t1", Name: "Card"}}, nil
			},
			OnGetByID: func(_ context.Context, id string) (*models.CustomElementType, error) {
				return &models.CustomElementType{Id: id, Name: "Card"}, nil
			},
			OnCreate: func(_ context.Context, ceType *models.CustomElementType) (*models.CustomElementType, error) {
				return ceType, nil
			},
			OnUpdate: func(_ context.Context, id string, _ map[string]any) (*models.CustomElementType, error) {
				return &models.CustomElementType{Id: id, Name: "Updated"}, nil
			},
			OnDelete: func(context.Context, string) error { return nil },
		},
	}).RegisterRoutes(router)

	send := func(method, path, user, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if user != "" {
			req.Header.Set("Test-User", user)
		}
		testRouteResponse(t, app, req, want)
	}

	send(http.MethodGet, "/api/v1/custom-element-types", "user-1", "", 200)
	send(http.MethodGet, "/api/v1/custom-element-types/t1", "user-1", "", 200)

	send(http.MethodPost, "/api/v1/custom-element-types", "user-1", `{"name":"Widget"}`, 403)
	send(http.MethodPatch, "/api/v1/custom-element-types/t1", "user-1", `{"name":"Widget2"}`, 403)
	send(http.MethodDelete, "/api/v1/custom-element-types/t1", "user-1", "", 403)

	send(http.MethodPost, "/api/v1/custom-element-types", "admin-1", `{"name":"Widget"}`, 201)
	send(http.MethodPatch, "/api/v1/custom-element-types/t1", "admin-1", `{"name":"Widget2"}`, 200)
	send(http.MethodDelete, "/api/v1/custom-element-types/t1", "admin-1", "", 200)
}

func TestPublicPreviewCacheAcrossAPIInstances(t *testing.T) {
	addr := os.Getenv("WEBBUILDER_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set WEBBUILDER_TEST_REDIS_ADDR to test against Redis")
	}
	first := redis.NewClient(&redis.Options{Addr: addr})
	second := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { first.Close(); second.Close() })
	if err := first.Ping(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}

	projectID := uuid.NewString()
	updatedAt := time.Now()
	published := true
	projects := &fkProjectRepo{
		OnGetPublicByID: func(_ context.Context, id string) (*models.Project, error) {
			if !published || id != projectID {
				return nil, ErrProjectNotFound
			}
			return &models.Project{ID: id, Published: true, AuditFields: &models.AuditFields{UpdatedAt: updatedAt}}, nil
		},
	}

	newAPI := func(client *redis.Client, label string) *fiber.App {
		app := fiber.New()
		pages := &fkPageRepo{
			OnListByProject: func(_ context.Context, id string) ([]models.Page, error) {
				return []models.Page{{Name: label + " pages", ProjectId: id}}, nil
			},
		}
		elems := &fkElementRepo{
			OnList: func(_ context.Context, _ string, _ ...string) ([]models.EditorElement, error) {
				return []models.EditorElement{&models.Element{Id: label + " elements"}}, nil
			},
		}
		router := newTestModuleRouter(app, projects)
		New(Deps{
			Redis:       client,
			Projects:    projects,
			PageRepo:    pages,
			ElementRepo: elems,
		}).RegisterRoutes(router)
		return app
	}
	a, b := newAPI(first, "first"), newAPI(second, "second")

	check := func(app *fiber.App, path string, status int, body string) {
		t.Helper()
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status || (body != "" && !strings.Contains(string(data), body)) {
			t.Fatalf("GET %s = %d %s, want %d %s", path, res.StatusCode, data, status, body)
		}
	}

	pages := "/api/v1/pages/public/" + projectID
	elements := "/api/v1/elements/public/" + projectID
	check(a, pages+"?previewCache=1", 200, `"first pages"`)
	check(b, pages+"?previewCache=1", 200, `"first pages"`)
	check(b, elements+"?previewCache=1", 200, `"second elements"`)
	check(b, pages, 200, `"second pages"`)
	check(b, "/api/v1/pages/"+projectID+"?previewCache=1", 401, "")

	keys, err := first.Keys(context.Background(), "webbuilder:preview:v1:*:"+projectID+":*").Result()
	if err != nil || len(keys) != 2 {
		t.Fatalf("want two preview keys, got %v (%v)", keys, err)
	}
	t.Cleanup(func() { first.Del(context.Background(), keys...) })
	for _, key := range keys {
		ttl, err := second.TTL(context.Background(), key).Result()
		if err != nil || ttl <= 0 || ttl > 30*time.Second {
			t.Fatalf("unexpected TTL %v (%v)", ttl, err)
		}
	}

	published = false
	check(b, pages+"?previewCache=1", 404, "")
	check(b, elements+"?previewCache=1", 404, "")
	published = true
	updatedAt = updatedAt.Add(time.Second)
	check(b, pages+"?previewCache=1", 200, `"second pages"`)

	second.Close()
	check(b, elements+"?previewCache=1", 200, `"second elements"`)
}
