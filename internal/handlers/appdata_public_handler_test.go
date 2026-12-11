package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/siteauth"
)

const pubBase = "/public/projects/p1/app-data"

func publicApp(svc AppDataService) (*fiber.App, *AppDataPublicHandler) {
	h := NewAppDataPublicHandler(svc, nil)
	app := newKitApp("", func(app *fiber.App) {
		g := app.Group("/public/projects/:projectId/app-data")
		g.Post("/query", h.Query)
		g.Post("/tables/:table/rows", h.InsertRow)
		g.Patch("/tables/:table/rows/:id", h.UpdateRow)
		g.Delete("/tables/:table/rows/:id", h.DeleteRow)
	})
	return app, h
}

func signedAssertion(t *testing.T, project, user string, roles ...string) string {
	t.Helper()
	token, err := siteauth.SignAssertion(siteauth.SiteVisitor{UserID: user, ProjectID: project, Roles: roles}, "test-secret", time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func send(t *testing.T, app *fiber.App, method, target, body string, headers map[string]string) kitReply {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return kitReply{status: res.StatusCode, body: string(raw)}
}

func TestVisitorRoutesAreOffWithoutADatabase(t *testing.T) {
	app, _ := publicApp(nil)
	if r := send(t, app, "POST", pubBase+"/query", `{"table":"t"}`, nil); r.status != http.StatusServiceUnavailable {
		t.Fatalf("got %d", r.status)
	}
}

func TestAnAnonymousVisitorIsNeverABuilder(t *testing.T) {
	f := &fakeAppData{}
	app, _ := publicApp(f)
	if r := send(t, app, "POST", pubBase+"/query", `{"table":"products","limit":3}`, nil); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f.gotSess.IsBuilder || f.gotSess.UserID != "" || len(f.gotSess.Roles) != 0 {
		t.Fatalf("an anonymous request must be an anonymous session: %+v", f.gotSess)
	}
}

func TestASignedInVisitorCarriesTheirIdentityAndRolesNotBuilderRights(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "test-secret")
	f := &fakeAppData{}
	app, _ := publicApp(f)
	hdr := map[string]string{siteauth.HeaderSiteUserAssertion: signedAssertion(t, "p1", "alice", "admin")}
	if r := send(t, app, "POST", pubBase+"/tables/orders/rows", `{"note":"x"}`, hdr); r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f.gotSess.UserID != "alice" || f.gotSess.IsBuilder || len(f.gotSess.Roles) != 1 || f.gotSess.Roles[0] != "admin" {
		t.Fatalf("session: %+v", f.gotSess)
	}
	// The request body cannot claim builder rights or someone else's identity.
	body := `{"note":"x","owner_id":"bob","isBuilder":true,"IsBuilder":true}`
	_ = send(t, app, "POST", pubBase+"/tables/orders/rows", body, hdr)
	if f.gotSess.IsBuilder || f.gotSess.UserID != "alice" {
		t.Fatalf("the body changed the session: %+v", f.gotSess)
	}
}

func TestInvalidCredentialsAreRefusedNotTreatedAsAnonymous(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "test-secret")
	f := &fakeAppData{}
	app, _ := publicApp(f)
	cases := map[string]map[string]string{
		"forged assertion":           {siteauth.HeaderSiteUserAssertion: "not-a-real-assertion"},
		"assertion for another site": {siteauth.HeaderSiteUserAssertion: signedAssertion(t, "other-project", "alice")},
		"token with no auth config":  {siteauth.HeaderSiteAuthToken: "some-jwt"},
	}
	for name, hdr := range cases {
		f.gotQuery.Table = ""
		if r := send(t, app, "POST", pubBase+"/query", `{"table":"products"}`, hdr); r.status != http.StatusUnauthorized {
			t.Errorf("%s: got %d, want 401", name, r.status)
		}
		if f.gotQuery.Table != "" {
			t.Errorf("%s: the query ran anyway", name)
		}
	}
}

func TestAnAppAtItsConcurrencyLimitGetsTooManyRequests(t *testing.T) {
	f := &fakeAppData{}
	app, h := publicApp(f)
	var releases []func()
	for i := 0; i < maxVisitorRequestsPerApp; i++ {
		rel, ok := h.limiter.Acquire("p1")
		if !ok {
			t.Fatal("setup: limiter refused early")
		}
		releases = append(releases, rel)
	}
	r := send(t, app, "POST", pubBase+"/query", `{"table":"products"}`, nil)
	if r.status != http.StatusTooManyRequests {
		t.Fatalf("got %d", r.status)
	}
	// Another app is unaffected, and the slot of a finished request is given back.
	if r := send(t, app, "POST", "/public/projects/p2/app-data/query", `{"table":"products"}`, nil); r.status != 200 {
		t.Fatalf("another app was blocked: %d", r.status)
	}
	releases[0]()
	if r := send(t, app, "POST", pubBase+"/query", `{"table":"products"}`, nil); r.status != 200 {
		t.Fatalf("a freed slot was not usable: %d", r.status)
	}
	// And the request that just ran gave its own slot back.
	if _, ok := h.limiter.Acquire("p1"); !ok {
		t.Fatal("a finished request kept its slot")
	}
}

func TestOversizedVisitorBodiesAreRejected(t *testing.T) {
	f := &fakeAppData{}
	app, _ := publicApp(f)
	big := `{"note":"` + strings.Repeat("x", maxVisitorRequestBytes) + `"}`
	if r := send(t, app, "POST", pubBase+"/tables/orders/rows", big, nil); r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", r.status)
	}
	if f.gotTable != "" {
		t.Fatal("an oversized body reached the service")
	}
}

func TestMalformedVisitorBodiesAreBadRequestsWithoutDetail(t *testing.T) {
	app, _ := publicApp(&fakeAppData{})
	for _, target := range []string{"/query", "/tables/t/rows"} {
		r := send(t, app, "POST", pubBase+target, `{not json`, nil)
		if r.status != http.StatusBadRequest {
			t.Errorf("%s: got %d", target, r.status)
		}
	}
}

func TestVisitorErrorsDoNotLeakInternals(t *testing.T) {
	app, _ := publicApp(&fakeAppData{err: errInternal})
	r := send(t, app, "POST", pubBase+"/query", `{"table":"t"}`, nil)
	if r.status != 500 || strings.Contains(r.body, leakMarker) {
		t.Fatalf("%d %s", r.status, r.body)
	}
}
