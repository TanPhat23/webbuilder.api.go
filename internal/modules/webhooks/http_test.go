package webhooks

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"
)

func newWebhookTestApp(t *testing.T, mod *Module, projects ProjectAccessGetter, userID string) *fiber.App {
	t.Helper()
	app := fiber.New(configs.Fiber())
	api := app.Group("/api/v1")

	authMW := func(c fiber.Ctx) error {
		if userID == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Unauthorized"})
		}
		auth.SetFiber(c, auth.Identity{UserID: userID})
		return c.Next()
	}
	authorizer := authz.NewAuthorizer(&projectAccessLookup{projects: projects})
	router := httpx.NewRouter(api, authMW, authorizer)
	mod.RegisterRoutes(router)
	return app
}

func sendJSON(t *testing.T, app *fiber.App, method, path, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func TestWebhook_HTTPAndPermissions(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"received":true}`))
	}))
	defer target.Close()

	repo := newMemWebhookRepo()
	projID := "proj_1"
	projects := &fakeProjectAccessRepo{
		access: map[string]*models.ProjectAccess{
			"proj_1:editor_1": {UserId: "editor_1", ProjectId: "proj_1", Role: models.RoleEditor},
			"proj_1:viewer_1": {UserId: "viewer_1", ProjectId: "proj_1", Role: models.RoleViewer},
		},
	}
	ctRepo := &fakeContentTypeRepo{
		byID: map[string]*models.ContentType{
			"ct_1": {Id: "ct_1", ProjectId: &projID, Slug: "posts", Name: "Posts"},
		},
	}

	allowLocal := true
	mod := New(Deps{
		Repo:         repo,
		Projects:     projects,
		ContentTypes: ctRepo,
		AllowLocal:   &allowLocal,
	})

	// 1. Unauthenticated request is rejected with 401.
	unauthApp := newWebhookTestApp(t, mod, projects, "")
	if st, _ := sendJSON(t, unauthApp, fiber.MethodGet, "/api/v1/projects/proj_1/webhooks", ""); st != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated list, got %d", st)
	}

	// 2. Viewer can read webhooks and deliveries, but cannot create/update/delete/test (403).
	viewerApp := newWebhookTestApp(t, mod, projects, "viewer_1")
	if st, _ := sendJSON(t, viewerApp, fiber.MethodGet, "/api/v1/projects/proj_1/webhooks", ""); st != fiber.StatusOK {
		t.Fatalf("expected 200 for viewer list, got %d", st)
	}
	if st, _ := sendJSON(t, viewerApp, fiber.MethodPost, "/api/v1/projects/proj_1/webhooks", `{"name":"x","url":"https://example.com/h","events":["item.created"]}`); st != fiber.StatusForbidden {
		t.Fatalf("expected 403 for viewer create, got %d", st)
	}

	// 3. Editor CRUD lifecycle + SSRF rejection + test delivery.
	editorApp := newWebhookTestApp(t, mod, projects, "editor_1")

	// Blocked SSRF URL when allowLocal=false.
	allowLocalFalse := false
	strictMod := New(Deps{
		Repo:         repo,
		Projects:     projects,
		ContentTypes: ctRepo,
		AllowLocal:   &allowLocalFalse,
	})
	strictApp := newWebhookTestApp(t, strictMod, projects, "editor_1")
	if st, body := sendJSON(t, strictApp, fiber.MethodPost, "/api/v1/projects/proj_1/webhooks", `{"name":"Local","url":"http://127.0.0.1:9000/hook","events":["item.created"]}`); st != fiber.StatusBadRequest {
		t.Fatalf("expected 400 for blocked URL, got %d body=%s", st, body)
	}

	// Create returns 201 and includes full secret.
	st, createBody := sendJSON(t, editorApp, fiber.MethodPost, "/api/v1/projects/proj_1/webhooks", `{"name":"Main Hook","url":"`+target.URL+`","events":["item.created"],"contentTypeId":"posts"}`)
	if st != fiber.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, createBody)
	}
	var created WebhookResponse
	if err := json.Unmarshal([]byte(createBody), &created); err != nil {
		t.Fatal(err)
	}
	if created.Id == "" || created.ProjectId != "proj_1" || !strings.HasPrefix(created.Secret, "whsec_") || created.Secret == "whsec_****" {
		t.Fatalf("unexpected created response: %+v", created)
	}
	if created.ContentTypeId == nil || *created.ContentTypeId != "ct_1" {
		t.Fatalf("expected resolved contentTypeId ct_1, got %+v", created.ContentTypeId)
	}

	// List masks secret as whsec_****.
	st, listBody := sendJSON(t, editorApp, fiber.MethodGet, "/api/v1/projects/proj_1/webhooks", "")
	if st != fiber.StatusOK {
		t.Fatalf("list status=%d body=%s", st, listBody)
	}
	var listed []WebhookResponse
	if err := json.Unmarshal([]byte(listBody), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Secret != "whsec_****" {
		t.Fatalf("expected masked secret in list, got %+v", listed)
	}

	// Update returns 200 and masks secret.
	st, updBody := sendJSON(t, editorApp, fiber.MethodPatch, "/api/v1/projects/proj_1/webhooks/"+created.Id, `{"name":"Renamed Hook","enabled":false}`)
	if st != fiber.StatusOK {
		t.Fatalf("update status=%d body=%s", st, updBody)
	}
	var updated WebhookResponse
	if err := json.Unmarshal([]byte(updBody), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Renamed Hook" || updated.Enabled || updated.Secret != "whsec_****" {
		t.Fatalf("unexpected updated response: %+v", updated)
	}

	// Update missing webhook returns 404.
	if st, _ := sendJSON(t, editorApp, fiber.MethodPatch, "/api/v1/projects/proj_1/webhooks/missing", `{"name":"x"}`); st != fiber.StatusNotFound {
		t.Fatalf("expected 404 on missing webhook update, got %d", st)
	}

	// SendTest triggers delivery and returns 200.
	st, testBody := sendJSON(t, editorApp, fiber.MethodPost, "/api/v1/projects/proj_1/webhooks/"+created.Id+"/test", "")
	if st != fiber.StatusOK {
		t.Fatalf("test webhook status=%d body=%s", st, testBody)
	}
	var testDel models.WebhookDelivery
	if err := json.Unmarshal([]byte(testBody), &testDel); err != nil {
		t.Fatal(err)
	}
	if testDel.Status != models.WebhookDeliveryStatusSucceeded || testDel.Event != models.WebhookEventTest {
		t.Fatalf("unexpected test delivery: %+v", testDel)
	}

	// ListDeliveries returns the test delivery.
	st, delBody := sendJSON(t, editorApp, fiber.MethodGet, "/api/v1/projects/proj_1/webhooks/"+created.Id+"/deliveries?limit=10", "")
	if st != fiber.StatusOK {
		t.Fatalf("deliveries status=%d body=%s", st, delBody)
	}
	var dels []models.WebhookDelivery
	if err := json.Unmarshal([]byte(delBody), &dels); err != nil {
		t.Fatal(err)
	}
	if len(dels) != 1 || dels[0].Id != testDel.Id {
		t.Fatalf("unexpected deliveries: %+v", dels)
	}

	// Delete returns 204, second delete returns 404.
	if st, _ := sendJSON(t, editorApp, fiber.MethodDelete, "/api/v1/projects/proj_1/webhooks/"+created.Id, ""); st != fiber.StatusNoContent {
		t.Fatalf("expected 204 on delete, got %d", st)
	}
	if st, _ := sendJSON(t, editorApp, fiber.MethodDelete, "/api/v1/projects/proj_1/webhooks/"+created.Id, ""); st != fiber.StatusNotFound {
		t.Fatalf("expected 404 on second delete, got %d", st)
	}

	// 4. Unconfigured module (nil Repo/DB) answers 503.
	offMod := New(Deps{Projects: projects})
	offApp := newWebhookTestApp(t, offMod, projects, "editor_1")
	if st, _ := sendJSON(t, offApp, fiber.MethodGet, "/api/v1/projects/proj_1/webhooks", ""); st != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503 when module unconfigured, got %d", st)
	}
}
