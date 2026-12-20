package projects

import (
	"database/sql/driver"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/platform/httpx"
)

func TestModuleNilDBMountsRoutesAndAnswers503(t *testing.T) {
	mod := New(Deps{})
	if mod.ProjectRepo() != nil {
		t.Fatal("expected nil ProjectRepo when DB is nil")
	}
	if mod.Authorizer() != nil {
		t.Fatal("expected nil Authorizer when DB is nil")
	}

	app := fiber.New()
	api := app.Group("/api/v1")
	authMW := func(c fiber.Ctx) error {
		auth.SetFiber(c, auth.Identity{UserID: "u1", AuthMethod: "zitadel"})
		c.Locals("userId", "u1")
		return c.Next()
	}
	r := httpx.NewRouter(api, authMW, nil)
	mod.RegisterRoutes(r)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/projects/public/p1"},
		{http.MethodGet, "/api/v1/projects/user"},
		{http.MethodGet, "/api/v1/collaborators/c1"},
		{http.MethodGet, "/api/v1/invitations/project/p1"},
	} {
		res, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("%s %s: status = %d, want 503", tc.method, tc.path, res.StatusCode)
		}
	}
}

func TestModuleRegisterRoutesNoShadowingAndAuthSeparation(t *testing.T) {
	db, f := newFakeDB(t)
	f.on(`FROM "public"."Project"`, []string{"Id", "OwnerId"}, []driver.Value{"p1", "u1"})
	mod := New(Deps{DB: db})
	if mod.ProjectRepo() == nil {
		t.Fatal("expected non-nil ProjectRepo")
	}
	if mod.Authorizer() == nil {
		t.Fatal("expected non-nil Authorizer")
	}

	var _ httpx.ProjectAuthorizer = mod.Authorizer()

	app := fiber.New()
	api := app.Group("/api/v1")
	authMW := func(c fiber.Ctx) error {
		if c.Get("Authorization") == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Unauthorized"})
		}
		auth.SetFiber(c, auth.Identity{UserID: "u1", AuthMethod: "zitadel"})
		c.Locals("userId", "u1")
		return c.Next()
	}
	router := httpx.NewRouter(api, authMW, mod.Authorizer())
	mod.RegisterRoutes(router)

	// Verify no route shadows a later route with the same method.
	segments := func(p string) []string {
		return strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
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
	for i, rt := range routes {
		if rt.Method == "HEAD" || rt.Method == "USE" {
			continue
		}
		for _, prev := range routes[:i] {
			if prev.Method == rt.Method && covers(prev.Path, rt.Path) {
				t.Fatalf("%s %s is shadowed by %s", rt.Method, rt.Path, prev.Path)
			}
		}
	}

	// Private route rejects unauthenticated request.
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/projects/user", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("private route without auth status = %d, want 401", res.StatusCode)
	}

	// Authenticated owner reaches project-scoped route.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/p1", nil)
	req.Header.Set("Authorization", "Bearer ok")
	res2, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != fiber.StatusOK {
		t.Fatalf("authenticated owner GET /projects/p1 status = %d, want 200", res2.StatusCode)
	}
}
