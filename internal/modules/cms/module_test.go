package cms

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/configs"
)

type spyEmitter struct {
	calls []string
}

func (s *spyEmitter) EmitItemEvent(_ context.Context, projectID string, ct *models.ContentType, event string, item *models.ContentItem) {
	s.calls = append(s.calls, projectID+":"+ct.Id+":"+event+":"+item.Id)
}

func TestModuleNilDBMountsRoutesAndReturns503(t *testing.T) {
	mod := New(Deps{})
	if mod.ContentTypeRepo() != nil || mod.ContentItemRepo() != nil {
		t.Fatal("expected nil repos when DB is nil")
	}

	app := fiber.New(configs.Fiber())
	api := app.Group("/api/v1")
	auth := func(c fiber.Ctx) error {
		c.Locals("userId", "u1")
		return c.Next()
	}
	router := httpx.NewRouter(api, auth, nil)
	mod.RegisterRoutes(router)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{fiber.MethodGet, "/api/v1/public/content", ""},
		{fiber.MethodGet, "/api/v1/public/content/ct1/hello", ""},
		{fiber.MethodGet, "/api/v1/public/projects/p1/collections/posts/schema", ""},
		{fiber.MethodGet, "/api/v1/public/projects/p1/collections/posts/items", ""},
		{fiber.MethodGet, "/api/v1/public/projects/p1/collections/posts/items/hello", ""},
		{fiber.MethodPost, "/api/v1/public/projects/p1/collections/posts/items", `{"name":"a"}`},
		{fiber.MethodDelete, "/api/v1/public/projects/p1/collections/posts/items/it1", ""},
		{fiber.MethodGet, "/api/v1/content-types", ""},
		{fiber.MethodGet, "/api/v1/content-types/ct1/fields", ""},
		{fiber.MethodGet, "/api/v1/content-types/ct1/items", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		if resp.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("%s %s: got %d, want 503", tc.method, tc.path, resp.StatusCode)
		}
	}
}

func TestModuleRouterAuthAndNoShadowedRoutes(t *testing.T) {
	projID := "p1"
	ct := &models.ContentType{
		Id:         "ct1",
		ProjectId:  &projID,
		Name:       "Posts",
		Slug:       "posts",
		PublicRead: true,
	}
	projRepo := &fkProjectRepo{
		OnGetAccess: func(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
			if userID == "viewer" {
				return &models.ProjectAccess{ProjectId: projectID, UserId: userID, Role: models.CollaboratorRole(authz.RoleViewer), IsCollaborator: true}, nil
			}
			return &models.ProjectAccess{ProjectId: projectID, UserId: userID, Role: models.CollaboratorRole(authz.RoleOwner), IsOwner: true}, nil
		},
	}
	ctRepo := &fkContentTypeRepo{
		OnListByProject: func(context.Context, string) ([]models.ContentType, error) {
			return []models.ContentType{*ct}, nil
		},
		OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) {
			return ct, nil
		},
		OnCreate: func(_ context.Context, c *models.ContentType) (*models.ContentType, error) {
			c.Id = "ct-new"
			return c, nil
		},
	}
	itemRepo := &fkContentItemRepo{
		OnListPublic: func(context.Context, string, int, string, string) ([]models.ContentItem, error) {
			return []models.ContentItem{}, nil
		},
	}

	mod := New(Deps{
		ContentTypes: ctRepo,
		ContentItems: itemRepo,
		Projects:     projRepo,
	})
	if mod.ContentTypeRepo() != ctRepo || mod.ContentItemRepo() != itemRepo {
		t.Fatal("expected ContentTypeRepo() and ContentItemRepo() to return configured repos")
	}

	app := fiber.New(configs.Fiber())
	api := app.Group("/api/v1")
	authMW := func(c fiber.Ctx) error {
		uid := c.Get("X-Test-User")
		if uid == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		c.Locals("userId", uid)
		return c.Next()
	}
	authorizer := authz.NewAuthorizer(&projectAccessLookup{projects: projRepo})
	router := httpx.NewRouter(api, authMW, authorizer)
	mod.RegisterRoutes(router)

	// Verify no route shadows a later route with the same method/pattern.
	routes := app.GetRoutes()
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
	for i, r := range routes {
		if r.Method == "HEAD" || r.Method == "USE" {
			continue
		}
		for _, e := range routes[:i] {
			if e.Method == r.Method && covers(e.Path, r.Path) {
				t.Errorf("%s %s is unreachable: %s registered first", r.Method, r.Path, e.Path)
			}
		}
	}

	// Public route succeeds without auth header.
	resp, err := app.Test(httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/p1/collections/posts/schema", nil))
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("public schema status = %d err=%v", resp.StatusCode, err)
	}

	// Private routes reject unauthenticated requests.
	for _, p := range []string{"/api/v1/content-types", "/api/v1/projects/p1/content-types"} {
		resp, err := app.Test(httptest.NewRequest(fiber.MethodGet, p, nil))
		if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("%s unauth status = %d err=%v", p, resp.StatusCode, err)
		}
	}

	// Project route enforces PermCMSView / PermCMSEdit.
	reqView := httptest.NewRequest(fiber.MethodGet, "/api/v1/projects/p1/content-types", nil)
	reqView.Header.Set("X-Test-User", "viewer")
	resp, err = app.Test(reqView)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("viewer list status = %d err=%v", resp.StatusCode, err)
	}

	reqCreateViewer := httptest.NewRequest(fiber.MethodPost, "/api/v1/projects/p1/content-types", bytes.NewBufferString(`{"name":"New"}`))
	reqCreateViewer.Header.Set("Content-Type", "application/json")
	reqCreateViewer.Header.Set("X-Test-User", "viewer")
	resp, err = app.Test(reqCreateViewer)
	if err != nil || resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("viewer create status = %d err=%v", resp.StatusCode, err)
	}

	reqCreateOwner := httptest.NewRequest(fiber.MethodPost, "/api/v1/projects/p1/content-types", bytes.NewBufferString(`{"name":"New"}`))
	reqCreateOwner.Header.Set("Content-Type", "application/json")
	reqCreateOwner.Header.Set("X-Test-User", "owner")
	resp, err = app.Test(reqCreateOwner)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("owner create status = %d err=%v", resp.StatusCode, err)
	}
}

func TestModulePublishesItemMutatedToBusAndEmitter(t *testing.T) {
	ctx := context.Background()
	projID := "proj-1"
	ct := &models.ContentType{
		Id:           "ct-1",
		ProjectId:    &projID,
		Slug:         "posts",
		PublicCreate: true,
		AuthRead:     true,
		OwnerScoped:  true,
		Fields:       []models.ContentField{{Id: "f1", Name: "body", Type: "text", Required: true}},
	}
	ctRepo := &fkContentTypeRepo{
		OnGetByID: func(context.Context, string) (*models.ContentType, error) {
			return ct, nil
		},
		OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) {
			return ct, nil
		},
	}
	stored := &models.ContentItem{Id: "it-1", ContentTypeId: "ct-1", Slug: "hello", Title: "Hello"}
	itemRepo := &fkContentItemRepo{
		OnCreate: func(_ context.Context, ci *models.ContentItem, fvs []models.ContentFieldValue) (*models.ContentItem, error) {
			if ci.Id == "" {
				ci.Id = "it-1"
			}
			ci.FieldValues = fvs
			return ci, nil
		},
		OnUpdate: func(_ context.Context, id string, _ map[string]any, _ []models.ContentFieldValue) (*models.ContentItem, error) {
			return stored, nil
		},
		OnGetByID: func(context.Context, string) (*models.ContentItem, error) {
			return stored, nil
		},
		OnDelete: func(context.Context, string) error {
			return nil
		},
		OnDeleteOwnedBySiteUser: func(context.Context, string, string, string) error {
			return nil
		},
	}

	bus := events.NewBus()
	var gotEvents []events.ItemMutated
	unsub := events.Subscribe(bus, func(_ context.Context, ev events.ItemMutated) error {
		gotEvents = append(gotEvents, ev)
		return nil
	})
	defer unsub()

	emitter := &spyEmitter{}
	mod := New(Deps{
		ContentTypes: ctRepo,
		ContentItems: itemRepo,
		Bus:          bus,
		Emitter:      emitter,
	})

	// 1. ContentItemService Create / Update / Delete
	if _, err := mod.ContentItemService().Create(ctx, &models.ContentItem{
		Id: "it-1", ContentTypeId: "ct-1", Slug: "hello", Title: "Hello",
	}, nil); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if _, err := mod.ContentItemService().Update(ctx, "it-1", map[string]any{"Title": "Updated"}, nil); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if err := mod.ContentItemService().Delete(ctx, "it-1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// 2. PublicCollectionService Submit / Owner Delete
	res, err := mod.PublicCollectionService().SubmitPublicItem(ctx, projID, "posts", "127.0.0.1", map[string]any{"body": "hi"})
	if err != nil {
		t.Fatalf("SubmitPublicItem failed: %v", err)
	}
	if err := mod.PublicCollectionService().DeleteItemForVisitor(ctx, projID, "posts", res.ID, &siteauth.SiteVisitor{UserID: "u1", ProjectID: projID}); err != nil {
		t.Fatalf("DeleteItemForVisitor failed: %v", err)
	}

	if len(gotEvents) != 5 {
		t.Fatalf("expected 5 events on bus, got %+v", gotEvents)
	}
	wantActions := []string{
		models.WebhookEventItemCreated,
		models.WebhookEventItemUpdated,
		models.WebhookEventItemDeleted,
		models.WebhookEventItemCreated,
		models.WebhookEventItemDeleted,
	}
	for i, want := range wantActions {
		if gotEvents[i].ProjectID != projID || gotEvents[i].ContentTypeID != "ct-1" || gotEvents[i].Action != want {
			t.Fatalf("event[%d] = %+v, want action=%s", i, gotEvents[i], want)
		}
	}
	if len(emitter.calls) != 5 {
		t.Fatalf("expected 5 emitter calls, got %v", emitter.calls)
	}
}
