package users

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"
)

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

var errInternal = errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)

const leakMarker = "10.0.0.5"

type userHandlerStub struct {
	UserService
	err error
	got string
}

func (s *userHandlerStub) Search(_ context.Context, q string) ([]models.User, error) {
	s.got = q
	if s.err != nil {
		return nil, s.err
	}
	return []models.User{{Id: "u1", Email: "ann@example.com"}, {Id: "u2", Email: "andy@example.com"}}, nil
}

func (s *userHandlerStub) GetByEmail(_ context.Context, email string) (*models.User, error) {
	s.got = email
	if s.err != nil {
		return nil, s.err
	}
	return &models.User{Id: "u1", Email: email}, nil
}

func (s *userHandlerStub) GetByUsername(_ context.Context, username string) (*models.User, error) {
	s.got = username
	if s.err != nil {
		return nil, s.err
	}
	return &models.User{Id: "u1", Email: username + "@example.com"}, nil
}

func sendUserReq(t *testing.T, app *fiber.App, method, target string) (int, string) {
	t.Helper()
	res, err := app.Test(httptest.NewRequest(method, target, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func expectUserReply(t *testing.T, status int, body string, want int, fragments ...string) {
	t.Helper()
	if status != want {
		t.Fatalf("status = %d, want %d (body %s)", status, want, body)
	}
	for _, f := range fragments {
		if !strings.Contains(body, f) {
			t.Errorf("body %s does not contain %q", body, f)
		}
	}
	if strings.Contains(body, leakMarker) && status >= 500 {
		t.Errorf("5xx body leaks internal error: %s", body)
	}
}

func userHandlerApp(svc *userHandlerStub) *fiber.App {
	h := NewHandler(svc)
	app := fiber.New(configs.Fiber())
	app.Get("/users/search", h.Search)
	app.Get("/users/email/:email", h.GetByEmail)
	app.Get("/users/username/:username", h.GetByUsername)
	app.Get("/noemail", h.GetByEmail)
	app.Get("/nousername", h.GetByUsername)
	return app
}

func TestSearchUsers(t *testing.T) {
	svc := &userHandlerStub{}
	st, body := sendUserReq(t, userHandlerApp(svc), "GET", "/users/search?q=%20an%20")
	expectUserReply(t, st, body, 200, "ann@example.com", "andy@example.com")
	if svc.got != "an" {
		t.Fatalf("query = %q, want it trimmed to \"an\"", svc.got)
	}
	for _, path := range []string{"/users/search", "/users/search?q=", "/users/search?q=%20%20"} {
		svc := &userHandlerStub{}
		st, body := sendUserReq(t, userHandlerApp(svc), "GET", path)
		expectUserReply(t, st, body, 400, "Query parameter 'q' is required")
		if svc.got != "" {
			t.Fatalf("%s reached the service", path)
		}
	}
	{
		svc := &userHandlerStub{}
		st, body := sendUserReq(t, userHandlerApp(svc), "GET", "/users/search?q=a")
		expectUserReply(t, st, body, 400, "at least 2 characters")
		if svc.got != "" {
			t.Fatal("1-char query reached the service")
		}
	}
	st, body = sendUserReq(t, userHandlerApp(&userHandlerStub{err: errInternal}), "GET", "/users/search?q=an")
	expectUserReply(t, st, body, 500, "Failed to search users")
}

func TestGetUserByEmailAndUsername(t *testing.T) {
	cases := []struct {
		name, path string
		err        error
		want       int
		expect     string
		wantArg    string
	}{
		{"email ok", "/users/email/ann@example.com", nil, 200, "ann@example.com", "ann@example.com"},
		{"email missing param", "/noemail", nil, 400, "email is required", ""},
		{"email not found", "/users/email/x@y.z", gorm.ErrRecordNotFound, 404, "User not found", "x@y.z"},
		{"email failure", "/users/email/x@y.z", errInternal, 500, "Failed to retrieve user", "x@y.z"},
		{"username ok", "/users/username/ann", nil, 200, "ann@example.com", "ann"},
		{"username missing param", "/nousername", nil, 400, "username is required", ""},
		{"username not found", "/users/username/ann", gorm.ErrRecordNotFound, 404, "User not found", "ann"},
		{"username failure", "/users/username/ann", errInternal, 500, "Failed to retrieve user", "ann"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &userHandlerStub{err: tc.err}
			st, body := sendUserReq(t, userHandlerApp(svc), "GET", tc.path)
			expectUserReply(t, st, body, tc.want, tc.expect)
			if svc.got != tc.wantArg {
				t.Fatalf("service got %q, want %q", svc.got, tc.wantArg)
			}
		})
	}
}

func TestUsersRoutes_AuthAndPaths(t *testing.T) {
	repo := &fakeUserRepo{
		OnSearch: func(_ context.Context, q string) ([]models.User, error) {
			return []models.User{{Id: "u1", Email: q + "@example.com"}}, nil
		},
		OnGetByEmail: func(_ context.Context, email string) (*models.User, error) {
			return &models.User{Id: "u1", Email: email}, nil
		},
		OnGetByUsername: func(_ context.Context, username string) (*models.User, error) {
			return &models.User{Id: "u1", Email: username + "@example.com"}, nil
		},
	}

	buildApp := func(mod *Module, authenticated bool) *fiber.App {
		app := fiber.New(configs.Fiber())
		api := app.Group("/api/v1")
		authMW := func(c fiber.Ctx) error {
			if !authenticated {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Unauthorized"})
			}
			auth.SetFiber(c, auth.Identity{UserID: "caller_1"})
			return c.Next()
		}
		mod.RegisterRoutes(httpx.NewRouter(api, authMW, nil))
		return app
	}

	mod := New(Deps{Repo: repo})
	if mod.Service() == nil {
		t.Fatal("expected non-nil service when Repo is configured")
	}

	unauthApp := buildApp(mod, false)
	for _, path := range []string{
		"/api/v1/users/search?q=an",
		"/api/v1/users/email/ann@example.com",
		"/api/v1/users/username/ann",
		"/api/v1/users/u1?q=an",
	} {
		if st, _ := sendUserReq(t, unauthApp, fiber.MethodGet, path); st != fiber.StatusUnauthorized {
			t.Fatalf("GET %s unauthenticated: got %d, want 401", path, st)
		}
	}

	authApp := buildApp(mod, true)
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/users/search?q=ann", "ann@example.com"},
		{"/api/v1/users/email/ann@example.com", "ann@example.com"},
		{"/api/v1/users/username/ann", "ann@example.com"},
		{"/api/v1/users/u1?q=ann", "ann@example.com"},
	} {
		st, body := sendUserReq(t, authApp, fiber.MethodGet, tc.path)
		expectUserReply(t, st, body, fiber.StatusOK, tc.want)
	}

	// Unconfigured module returns 503.
	offMod := New(Deps{})
	if offMod.Service() != nil {
		t.Fatal("expected nil service when DB/Repo unset")
	}
	offApp := buildApp(offMod, true)
	if st, _ := sendUserReq(t, offApp, fiber.MethodGet, "/api/v1/users/search?q=ann"); st != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503 when module unconfigured, got %d", st)
	}
}
