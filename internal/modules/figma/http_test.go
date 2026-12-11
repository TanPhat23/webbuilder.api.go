package figma

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
)

type figmaManagerStub struct {
	status     Status
	connectErr error
	importErr  error
	gotImport  [3]string
}

func (s *figmaManagerStub) Status(context.Context, string) (Status, error) {
	return s.status, nil
}
func (s *figmaManagerStub) Connect(_ context.Context, _, _ string) (Status, error) {
	if s.connectErr != nil {
		return Status{}, s.connectErr
	}
	return Status{Available: true, Connected: true, AccountHandle: "ada"}, nil
}
func (s *figmaManagerStub) Disconnect(context.Context, string) error { return nil }
func (s *figmaManagerStub) Import(_ context.Context, userID, fileKey, nodeID string) (*ImportResult, error) {
	s.gotImport = [3]string{userID, fileKey, nodeID}
	if s.importErr != nil {
		return nil, s.importErr
	}
	return &ImportResult{Document: json.RawMessage(`{"id":"1:1"}`), Assets: map[string]string{}, Warnings: []string{}}, nil
}

func figmaApp(stub *figmaManagerStub) *fiber.App {
	app := fiber.New()
	h := NewHandler(stub)
	app.Use(func(c fiber.Ctx) error { c.Locals("userId", "user-1"); return c.Next() })
	app.Get("/integrations/figma", h.Status)
	app.Put("/integrations/figma", h.Connect)
	app.Delete("/integrations/figma", h.Disconnect)
	app.Post("/projects/:projectid/figma/import", h.Import)
	return app
}

func doJSON(t *testing.T, app *fiber.App, method, url, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestFigmaConnectNeverEchoesToken(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{}), "PUT", "/integrations/figma", `{"token":"figd_supersecret"}`)
	if status != 200 || strings.Contains(body, "figd_supersecret") || !strings.Contains(body, `"accountHandle":"ada"`) {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestFigmaErrorsUseCodes(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{connectErr: ErrTokenInvalid}), "PUT", "/integrations/figma", `{"token":"x"}`)
	if status != 400 || !strings.Contains(body, `"error":"figma_token_invalid"`) {
		t.Fatalf("connect: status=%d body=%s", status, body)
	}
	status, body = doJSON(t, figmaApp(&figmaManagerStub{importErr: ErrTooLarge}), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 413 || !strings.Contains(body, `"error":"figma_too_large"`) {
		t.Fatalf("import: status=%d body=%s", status, body)
	}
	status, _ = doJSON(t, figmaApp(&figmaManagerStub{importErr: errors.New("db down")}), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 500 {
		t.Fatalf("unknown error: status=%d", status)
	}
}

func TestFigmaImportPassesUserAndTarget(t *testing.T) {
	stub := &figmaManagerStub{}
	status, body := doJSON(t, figmaApp(stub), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 200 || !strings.Contains(body, `"document":{"id":"1:1"}`) {
		t.Fatalf("status=%d body=%s", status, body)
	}
	if stub.gotImport != [3]string{"user-1", "FILEKEY1234", "1:2"} {
		t.Fatalf("Import got %v", stub.gotImport)
	}
}

func TestFigmaStatusReportsAvailability(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{}), "GET", "/integrations/figma", "")
	if status != 200 || !strings.Contains(body, `"available":false`) || !strings.Contains(body, `"connected":false`) {
		t.Fatalf("unavailable: status=%d body=%s", status, body)
	}
	stub := &figmaManagerStub{status: Status{Available: true, Connected: true, AccountHandle: "ada"}}
	status, body = doJSON(t, figmaApp(stub), "GET", "/integrations/figma", "")
	if status != 200 || !strings.Contains(body, `"available":true`) || !strings.Contains(body, `"accountHandle":"ada"`) {
		t.Fatalf("available: status=%d body=%s", status, body)
	}
}

type fakeAuthorizer struct {
	gotParam string
	gotPerm  authz.Permission
	allow    bool
}

func (a *fakeAuthorizer) RequireProjectPermission(paramName string, perm authz.Permission) fiber.Handler {
	a.gotParam = paramName
	a.gotPerm = perm
	return func(c fiber.Ctx) error {
		if !a.allow {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden"})
		}
		return c.Next()
	}
}

func TestModuleRegisterRoutesAndTypedNilSealer(t *testing.T) {
	var nilBox *security.SecretBox
	mod := New(Deps{
		Store:  &fakeStore{},
		Sealer: nilBox,
		API:    &fakeAPI{},
		Images: &fakeUploader{},
	})

	app := fiber.New()
	authMW := func(c fiber.Ctx) error {
		if c.Get("X-User") == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		c.Locals("userId", c.Get("X-User"))
		return c.Next()
	}
	authzStub := &fakeAuthorizer{allow: false}
	router := httpx.NewRouter(app.Group("/api/v1"), authMW, authzStub)
	mod.RegisterRoutes(router)

	if authzStub.gotParam != "projectid" || authzStub.gotPerm != authz.PermElementCreate {
		t.Fatalf("project permission = (%q, %q), want (projectid, %q)", authzStub.gotParam, authzStub.gotPerm, authz.PermElementCreate)
	}

	// Unauthenticated request is rejected on /api/v1/integrations/figma.
	status, _ := doJSON(t, app, "GET", "/api/v1/integrations/figma", "")
	if status != 401 {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// Authenticated request sees available=false (typed-nil SecretBox handled safely).
	req := httptest.NewRequest("GET", "/api/v1/integrations/figma", nil)
	req.Header.Set("X-User", "u1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"available":false`) {
		t.Fatalf("authenticated status=%d body=%s", resp.StatusCode, string(raw))
	}

	// Project import route enforces PermElementCreate.
	req = httptest.NewRequest("POST", "/api/v1/projects/p1/figma/import", strings.NewReader(`{"fileKey":"FILEKEY1234","nodeId":"1:2"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", "u1")
	resp, err = app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 {
		t.Fatalf("forbidden import status = %d, want 403", resp.StatusCode)
	}
}
