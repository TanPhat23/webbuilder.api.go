package middleware

import (
	"context"
	"errors"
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

	// Disallowed environments must fail ValidateAuthEnv and ignore bypass.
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
}

type fakeVerifier struct {
	claims *auth.Claims
	err    error
}

func (f fakeVerifier) Verify(_ context.Context, _ string) (*auth.Claims, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.claims, nil
}

type fakeResolver struct {
	identity auth.Identity
	err      error
}

func (f fakeResolver) ResolveIdentity(_ context.Context, _ *auth.Claims, _ func(context.Context) (*auth.UserInfo, error)) (auth.Identity, error) {
	if f.err != nil {
		return auth.Identity{}, f.err
	}
	return f.identity, nil
}

func TestAuthenticateMiddleware_ZitadelVerifierAndResolver(t *testing.T) {
	t.Setenv("TEST_AUTH_BYPASS", "false")
	claims := &auth.Claims{Subject: "sub-42", Email: "alice@example.com", EmailVerified: true, HasEmailVerified: true}

	// Happy path attaches internal user ID and AuthMethod: "zitadel".
	app := fiber.New()
	app.Use(NewAuthenticate(nil,
		WithTokenVerifier(fakeVerifier{claims: claims}),
		WithIdentityResolver(fakeResolver{identity: auth.Identity{UserID: "internal-uuid", Email: "alice@example.com", AuthMethod: "zitadel"}}),
	))
	app.Get("/me", func(c fiber.Ctx) error {
		id, ok := auth.FromFiber(c)
		if !ok {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		return c.JSON(fiber.Map{"userId": id.UserID, "email": id.Email, "method": id.AuthMethod})
	})

	req := httptest.NewRequest(fiber.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer valid.jwt.token")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got resp=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), `"internal-uuid"`) || !strings.Contains(string(raw), `"zitadel"`) {
		t.Fatalf("unexpected body: %s", string(raw))
	}

	// Error cases map cleanly without leaking DB internals.
	errCases := []struct {
		name     string
		resolver auth.IdentityResolver
		want     int
	}{
		{"missing resolver", nil, fiber.StatusServiceUnavailable},
		{"unverified conflict", fakeResolver{err: auth.ErrEmailUnverifiedConflict}, fiber.StatusUnauthorized},
		{"identity conflict", fakeResolver{err: auth.ErrIdentityConflict}, fiber.StatusUnauthorized},
		{"db failure", fakeResolver{err: errors.New("pq: secret host 10.0.0.1")}, fiber.StatusInternalServerError},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			a := fiber.New()
			opts := []AuthOption{WithTokenVerifier(fakeVerifier{claims: claims})}
			if tc.resolver != nil {
				opts = append(opts, WithIdentityResolver(tc.resolver))
			}
			a.Use(NewAuthenticate(nil, opts...))
			a.Get("/me", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
			r := httptest.NewRequest(fiber.MethodGet, "/me", nil)
			r.Header.Set("Authorization", "Bearer valid.jwt.token")
			res, err := a.Test(r)
			if err != nil || res.StatusCode != tc.want {
				t.Fatalf("%s: status=%v want=%d err=%v", tc.name, res, tc.want, err)
			}
			b, _ := io.ReadAll(res.Body)
			if strings.Contains(string(b), "10.0.0.1") {
				t.Fatalf("response leaked internal error: %s", string(b))
			}
		})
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
