package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/platform/events"
	"my-go-app/pkg/configs"
)

func TestAppNewAndRegisterRoutesNoShadowing(t *testing.T) {
	fiberApp := fiber.New(configs.Fiber())
	a := New(Deps{})
	defer a.Close()

	a.RegisterRoutes(fiberApp)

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

	routes := fiberApp.GetRoutes()
	for i, r := range routes {
		if r.Method == http.MethodHead || r.Method == "USE" {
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

func TestAppNilDBPrivateRoutesRequireAuthAndPublicRoutesAreOpen(t *testing.T) {
	fiberApp := fiber.New(configs.Fiber())
	a := New(Deps{Bus: events.NewBus()})
	defer a.Close()

	a.RegisterRoutes(fiberApp)
	a.Start(context.Background())

	// Private route rejects unauthenticated requests with 401.
	privResp, err := fiberApp.Test(httptest.NewRequest(http.MethodGet, "/api/v1/projects/user", nil))
	if err != nil {
		t.Fatal(err)
	}
	privResp.Body.Close()
	if privResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/projects/user without auth: status = %d, want 401", privResp.StatusCode)
	}

	// Public route bypasses auth and reaches disabled-mode 503 handler.
	pubResp, err := fiberApp.Test(httptest.NewRequest(http.MethodGet, "/api/v1/projects/public/p1", nil))
	if err != nil {
		t.Fatal(err)
	}
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/v1/projects/public/p1 without DB: status = %d, want 503", pubResp.StatusCode)
	}
}
