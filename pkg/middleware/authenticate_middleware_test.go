package middleware

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
)

type fakeTokenLookup struct {
	tokens  map[string]*models.AgentToken
	touched []string
}

func (f *fakeTokenLookup) GetActiveByHash(_ context.Context, hash string) (*models.AgentToken, error) {
	return f.tokens[hash], nil
}

func (f *fakeTokenLookup) Touch(_ context.Context, id string, _ time.Time) error {
	f.touched = append(f.touched, id)
	return nil
}

type fakeAuthorizer struct {
	allow bool
}

func (f fakeAuthorizer) RequireProjectPermission(_ string, _ authz.Permission) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !f.allow {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "forbidden"})
		}
		return c.Next()
	}
}

func TestAuthenticateMiddleware_AgentTokenValidAndRevoked(t *testing.T) {
	secret := "wbk_test_secret_token_1234567890"
	lookup := &fakeTokenLookup{
		tokens: map[string]*models.AgentToken{
			hashAgentSecret(secret): {Id: "tok_1", UserId: "user_42"},
		},
	}

	app := fiber.New()
	app.Use(NewAuthenticate(lookup))
	app.Get("/api/v1/private", func(c fiber.Ctx) error {
		id, ok := auth.FromFiber(c)
		if !ok {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		return c.JSON(fiber.Map{"userId": id.UserID, "method": id.AuthMethod})
	})

	req := httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200 for valid agent token, got %d", resp.StatusCode)
	}
	if len(lookup.touched) != 1 || lookup.touched[0] != "tok_1" {
		t.Fatalf("expected Touch(tok_1), got %v", lookup.touched)
	}

	// Revoke token -> immediate 401
	delete(lookup.tokens, hashAgentSecret(secret))
	req2 := httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil)
	req2.Header.Set("Authorization", "Bearer "+secret)
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("app.Test failed: %v", err)
	}
	if resp2.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked agent token, got %d", resp2.StatusCode)
	}
}

func TestAuthenticateMiddleware_TestBypassAndProdGuard(t *testing.T) {
	t.Setenv("TEST_AUTH_BYPASS", "true")
	t.Setenv("ENV", "production")
	if err := ValidateAuthEnv(); err == nil {
		t.Fatal("expected ValidateAuthEnv to reject TEST_AUTH_BYPASS in production")
	}

	t.Setenv("ENV", "test")
	if err := ValidateAuthEnv(); err != nil {
		t.Fatalf("expected ValidateAuthEnv to allow TEST_AUTH_BYPASS in test, got %v", err)
	}

	app := fiber.New()
	app.Use(NewAuthenticate(nil))
	app.Get("/api/v1/private", func(c fiber.Ctx) error {
		id, ok := auth.FromFiber(c)
		if !ok {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		return c.JSON(fiber.Map{"userId": id.UserID, "method": id.AuthMethod})
	})

	req := httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil)
	req.Header.Set("X-Test-User-Id", "test_user_1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200 with X-Test-User-Id in test mode, got %d", resp.StatusCode)
	}

	// Disallowed environments and live Clerk keys must fail ValidateAuthEnv and ignore bypass
	for _, badEnv := range []string{"", "staging", "prod", "production"} {
		t.Setenv("ENV", badEnv)
		if err := ValidateAuthEnv(); err == nil {
			t.Fatalf("expected ValidateAuthEnv to reject TEST_AUTH_BYPASS when ENV=%q", badEnv)
		}
		respBad, err := app.Test(httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil))
		if err != nil || respBad.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("expected 401 when ENV=%q, got status=%v err=%v", badEnv, respBad, err)
		}
	}

	t.Setenv("ENV", "development")
	t.Setenv("CLERK_SECRET_KEY", "sk_live_12345")
	if err := ValidateAuthEnv(); err == nil {
		t.Fatal("expected ValidateAuthEnv to reject TEST_AUTH_BYPASS with sk_live_ key")
	}
	reqLive := httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil)
	reqLive.Header.Set("X-Test-User-Id", "test_user_1")
	respLive, err := app.Test(reqLive)
	if err != nil || respLive.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 with sk_live_ key, got status=%v err=%v", respLive, err)
	}
}

func TestAuthenticateMiddleware_AlwaysAuthenticatesDirectRequestsAndGenericJWTError(t *testing.T) {
	app := fiber.New()
	app.Use(NewAuthenticate(nil))
	app.All("/*", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	// Without isPublicRoute(), NewAuthenticate rejects EVERY unauthenticated request that reaches it,
	// regardless of URL shape.
	for _, tc := range []struct{ method, path string }{
		{fiber.MethodGet, "/api/v1/public/content"},
		{fiber.MethodPost, "/api/v1/public/projects/p1/app-data/query"},
		{fiber.MethodPost, "/api/v1/preview/exchange"},
		{fiber.MethodGet, "/api/v1/projects/p1"},
	} {
		resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("%s %s: status=%v want=401 err=%v", tc.method, tc.path, resp, err)
		}
	}

	req := httptest.NewRequest(fiber.MethodGet, "/api/v1/private", nil)
	req.Header.Set("Authorization", "Bearer not-a-valid-jwt")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401, got status=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), `"Unauthorized: Invalid token"`) {
		t.Fatalf("expected generic invalid token message, got %s", string(raw))
	}
}

func TestHTTPRouter_PublicRoutesStayPublicAndPrivateBuilderRoutesReturn401(t *testing.T) {
	secret := "wbk_router_test_token_123456"
	lookup := &fakeTokenLookup{
		tokens: map[string]*models.AgentToken{
			hashAgentSecret(secret): {Id: "tok_r", UserId: "user_r"},
		},
	}

	app := fiber.New()
	api := app.Group("/api/v1")
	r := httpx.NewRouter(api, NewAuthenticate(lookup), fakeAuthorizer{allow: true})
	okHandler := func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) }

	// Public module routes
	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/query", okHandler)
	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/tables/:table/rows", okHandler)
	r.Public(fiber.MethodPatch, "/public/projects/:projectId/app-data/tables/:table/rows/:id", okHandler)
	r.Public(fiber.MethodDelete, "/public/projects/:projectId/app-data/tables/:table/rows/:id", okHandler)
	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/actions/place-order", okHandler)
	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/webhooks/payos", okHandler)

	// Legacy public router
	r.PublicFiberRouter().Get("/public/content", okHandler)
	r.PublicFiberRouter().Post("/preview/exchange", okHandler)

	// Private & project-scoped module routes
	r.Private(fiber.MethodGet, "/private/me", okHandler)
	r.Project(fiber.MethodGet, "/projects/:projectid/app-data/schema", "projectid", authz.PermCMSView, okHandler)
	r.Project(fiber.MethodPut, "/projects/:projectid/app-data/schema", "projectid", authz.PermCMSEdit, okHandler)
	r.Project(fiber.MethodPut, "/projects/:projectid/app-data/integrations/payos", "projectid", authz.PermCMSEdit, okHandler)

	// Legacy private router adapter
	r.PrivateFiberRouter().Get("/projects/:projectid", okHandler)

	cases := []struct {
		method string
		path   string
		auth   bool
		want   int
	}{
		{fiber.MethodPost, "/api/v1/public/projects/p1/app-data/query", false, fiber.StatusOK},
		{fiber.MethodPost, "/api/v1/public/projects/p1/app-data/tables/orders/rows", false, fiber.StatusOK},
		{fiber.MethodPatch, "/api/v1/public/projects/p1/app-data/tables/orders/rows/r1", false, fiber.StatusOK},
		{fiber.MethodDelete, "/api/v1/public/projects/p1/app-data/tables/orders/rows/r1", false, fiber.StatusOK},
		{fiber.MethodPost, "/api/v1/public/projects/p1/app-data/actions/place-order", false, fiber.StatusOK},
		{fiber.MethodPost, "/api/v1/public/projects/p1/app-data/webhooks/payos", false, fiber.StatusOK},
		{fiber.MethodGet, "/api/v1/public/content", false, fiber.StatusOK},
		{fiber.MethodPost, "/api/v1/preview/exchange", false, fiber.StatusOK},
		{fiber.MethodGet, "/api/v1/private/me", false, fiber.StatusUnauthorized},
		{fiber.MethodGet, "/api/v1/projects/p1/app-data/schema", false, fiber.StatusUnauthorized},
		{fiber.MethodPut, "/api/v1/projects/p1/app-data/schema", false, fiber.StatusUnauthorized},
		{fiber.MethodPut, "/api/v1/projects/p1/app-data/integrations/payos", false, fiber.StatusUnauthorized},
		{fiber.MethodGet, "/api/v1/projects/p1", false, fiber.StatusUnauthorized},
		{fiber.MethodGet, "/api/v1/private/me", true, fiber.StatusOK},
		{fiber.MethodGet, "/api/v1/projects/p1/app-data/schema", true, fiber.StatusOK},
		{fiber.MethodPut, "/api/v1/projects/p1/app-data/integrations/payos", true, fiber.StatusOK},
		{fiber.MethodGet, "/api/v1/projects/p1", true, fiber.StatusOK},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.auth {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != tc.want {
			t.Fatalf("%s %s (auth=%v): status=%v want=%d err=%v", tc.method, tc.path, tc.auth, resp, tc.want, err)
		}
	}
}
