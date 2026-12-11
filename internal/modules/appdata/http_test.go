package appdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/siteauth"
	"my-go-app/pkg/configs"
)

var errInternal = errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)

const leakMarker = "10.0.0.5"

type fakeDataService struct {
	err      error
	plan     Plan
	gotSess  Session
	gotTable string
	gotID    string
	gotQuery Query
	gotVals  map[string]any
	gotOpts  ApplyOptions
}

func (f *fakeDataService) Stored(context.Context, string) (Stored, error) {
	return Stored{Version: 3, Schema: Schema{Tables: []Table{}}}, f.err
}
func (f *fakeDataService) Plan(context.Context, string, Schema) (Plan, error) {
	return f.plan, f.err
}
func (f *fakeDataService) Apply(_ context.Context, _ string, _ Schema, o ApplyOptions) (Result, error) {
	f.gotOpts = o
	return Result{Version: 4, Plan: f.plan}, f.err
}
func (f *fakeDataService) Query(_ context.Context, _ string, s Session, q Query) (QueryResult, error) {
	f.gotSess, f.gotQuery = s, q
	return QueryResult{Rows: []Row{{"id": "1"}}}, f.err
}
func (f *fakeDataService) Insert(_ context.Context, _ string, s Session, table string, v map[string]any) (Row, error) {
	f.gotSess, f.gotTable, f.gotVals = s, table, v
	return Row{"id": "1"}, f.err
}
func (f *fakeDataService) Update(_ context.Context, _ string, s Session, table, id string, v map[string]any) (Row, error) {
	f.gotSess, f.gotTable, f.gotID, f.gotVals = s, table, id, v
	return Row{"id": id}, f.err
}
func (f *fakeDataService) Delete(_ context.Context, _ string, s Session, table, id string) error {
	f.gotSess, f.gotTable, f.gotID = s, table, id
	return f.err
}

type testReply struct {
	status int
	body   string
}

func (r testReply) object(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.body), &m); err != nil {
		t.Fatalf("invalid JSON (%v): %s", err, r.body)
	}
	return m
}

func sendJSON(t *testing.T, app *fiber.App, method, target, body string, headers map[string]string) testReply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return testReply{status: res.StatusCode, body: string(raw)}
}

func builderTestApp(userID string, svc DataService) *fiber.App {
	app := fiber.New(configs.Fiber())
	app.Use(func(c fiber.Ctx) error {
		if userID != "" {
			c.Locals("userId", userID)
		}
		return c.Next()
	})
	h := NewBuilderHandler(svc)
	g := app.Group("/projects/:projectid/app-data")
	g.Get("/schema", h.GetSchema)
	g.Post("/schema/plan", h.PlanSchema)
	g.Put("/schema", h.ApplySchema)
	g.Post("/query", h.Query)
	g.Post("/tables/:table/rows", h.InsertRow)
	g.Patch("/tables/:table/rows/:id", h.UpdateRow)
	g.Delete("/tables/:table/rows/:id", h.DeleteRow)
	return app
}

func visitorTestApp(svc DataService) (*fiber.App, *VisitorHandler) {
	h := NewVisitorHandler(svc, nil)
	app := fiber.New(configs.Fiber())
	g := app.Group("/public/projects/:projectId/app-data")
	g.Post("/query", h.Query)
	g.Post("/tables/:table/rows", h.InsertRow)
	g.Patch("/tables/:table/rows/:id", h.UpdateRow)
	g.Delete("/tables/:table/rows/:id", h.DeleteRow)
	return app, h
}

const (
	builderBase = "/projects/p1/app-data"
	visitorBase = "/public/projects/p1/app-data"
)

func signedAssertion(t *testing.T, project, user string, roles ...string) string {
	t.Helper()
	token, err := siteauth.SignAssertion(siteauth.SiteVisitor{UserID: user, ProjectID: project, Roles: roles}, "test-secret", time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestBuilderIsOffWithoutADatabase(t *testing.T) {
	app := builderTestApp("u1", nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/schema", ""}, {"PUT", "/schema", `{}`}, {"POST", "/query", `{"table":"t"}`}, {"DELETE", "/tables/t/rows/1", ""},
	} {
		if r := sendJSON(t, app, tc.method, builderBase+tc.path, tc.body, nil); r.status != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d, want 503", tc.method, tc.path, r.status)
		}
	}
}

func TestBuilderRequiresALoggedInUser(t *testing.T) {
	app := builderTestApp("", &fakeDataService{})
	if r := sendJSON(t, app, "GET", builderBase+"/schema", "", nil); r.status != http.StatusUnauthorized {
		t.Fatalf("got %d", r.status)
	}
}

func TestBuilderRoutesActAsABuilder(t *testing.T) {
	f := &fakeDataService{}
	app := builderTestApp("u1", f)
	if r := sendJSON(t, app, "POST", builderBase+"/query", `{"table":"products","limit":5}`, nil); r.status != 200 {
		t.Fatalf("query: %d %s", r.status, r.body)
	}
	if !f.gotSess.IsBuilder || f.gotSess.UserID != "u1" || f.gotQuery.Table != "products" || f.gotQuery.Limit != 5 {
		t.Fatalf("session or query not passed through: %+v %+v", f.gotSess, f.gotQuery)
	}
	if r := sendJSON(t, app, "POST", builderBase+"/tables/orders/rows", `{"note":"x"}`, nil); r.status != 201 || f.gotTable != "orders" || f.gotVals["note"] != "x" {
		t.Fatalf("insert: %d %s %+v", r.status, r.body, f)
	}
	if r := sendJSON(t, app, "PATCH", builderBase+"/tables/orders/rows/r9", `{"note":"y"}`, nil); r.status != 200 || f.gotID != "r9" {
		t.Fatalf("update: %d %s", r.status, r.body)
	}
	if r := sendJSON(t, app, "DELETE", builderBase+"/tables/orders/rows/r9", "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete: %d", r.status)
	}
	r := sendJSON(t, app, "PUT", builderBase+"/schema", `{"schema":{"tables":[]},"expectedVersion":3,"confirmDestructive":true}`, nil)
	if r.status != 200 || f.gotOpts.ExpectedVersion != 3 || !f.gotOpts.ConfirmDestructive || r.object(t)["version"] != float64(4) {
		t.Fatalf("apply: %d %s %+v", r.status, r.body, f.gotOpts)
	}
}

func TestBuilderErrorsMapToTheRightStatus(t *testing.T) {
	zero := int64(12)
	destructive := Plan{Highest: ClassDestructive, Steps: []Step{
		{Class: ClassDestructive, Kind: "drop_column", Description: "Remove price", SQL: []string{"ALTER TABLE secret_sql"}, AffectedRows: &zero}}}
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"invalid query":  {fmt.Errorf("%w: no such column", ErrInvalidQuery), 400, ""},
		"invalid schema": {fmt.Errorf("%w: bad name", ErrInvalidSchema), 400, ""},
		"constraint":     {fmt.Errorf("%w (a required value is missing)", ErrConstraint), 400, ""},
		"unsupported":    {ErrUnsupportedChange, 400, ""},
		"forbidden":      {ErrNotPermitted, 403, ""},
		"missing":        {ErrNotFound, 404, ""},
		"stale":          {ErrVersionConflict, 409, "version_conflict"},
		"confirm":        {&ConfirmationError{Plan: destructive}, 409, "needs_confirmation"},
		"precheck":       {&PrecheckError{Message: "2 rows have no sku", Count: 2}, 422, "data_conflict"},
		"internal":       {errInternal, 500, ""},
	} {
		app := builderTestApp("u1", &fakeDataService{err: tc.err})
		r := sendJSON(t, app, "PUT", builderBase+"/schema", `{"schema":{"tables":[]}}`, nil)
		if r.status != tc.status {
			t.Errorf("%s: got %d, want %d (%s)", name, r.status, tc.status, r.body)
		}
		if tc.code != "" && r.object(t)["code"] != tc.code {
			t.Errorf("%s: code %v, want %s", name, r.object(t)["code"], tc.code)
		}
		if strings.Contains(r.body, leakMarker) {
			t.Errorf("%s leaked infrastructure details: %s", name, r.body)
		}
		if strings.Contains(r.body, "secret_sql") {
			t.Errorf("%s exposed generated SQL: %s", name, r.body)
		}
	}
}

func TestPlanResponseShowsWhatWillHappenButNotTheSQL(t *testing.T) {
	n := int64(7)
	f := &fakeDataService{plan: Plan{Highest: ClassGuarded, Steps: []Step{
		{Class: ClassGuarded, Kind: "set_required", Description: "Make sku required", SQL: []string{"ALTER TABLE secret_sql"}, AffectedRows: &n}}}}
	r := sendJSON(t, builderTestApp("u1", f), "POST", builderBase+"/schema/plan", `{"schema":{"tables":[]}}`, nil)
	if r.status != 200 || strings.Contains(r.body, "secret_sql") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	steps := r.object(t)["steps"].([]any)
	first := steps[0].(map[string]any)
	if r.object(t)["highest"] != "guarded" || first["class"] != "guarded" || first["affectedRows"] != float64(7) {
		t.Fatalf("%s", r.body)
	}
}

func TestVisitorRoutesAreOffWithoutADatabase(t *testing.T) {
	app, _ := visitorTestApp(nil)
	if r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"t"}`, nil); r.status != http.StatusServiceUnavailable {
		t.Fatalf("got %d", r.status)
	}
}

func TestAnAnonymousVisitorIsNeverABuilder(t *testing.T) {
	f := &fakeDataService{}
	app, _ := visitorTestApp(f)
	if r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"products","limit":3}`, nil); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f.gotSess.IsBuilder || f.gotSess.UserID != "" || len(f.gotSess.Roles) != 0 {
		t.Fatalf("an anonymous request must be an anonymous session: %+v", f.gotSess)
	}
}

func TestASignedInVisitorCarriesTheirIdentityAndRolesNotBuilderRights(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "test-secret")
	f := &fakeDataService{}
	app, _ := visitorTestApp(f)
	hdr := map[string]string{siteauth.HeaderSiteUserAssertion: signedAssertion(t, "p1", "alice", "admin")}
	if r := sendJSON(t, app, "POST", visitorBase+"/tables/orders/rows", `{"note":"x"}`, hdr); r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f.gotSess.UserID != "alice" || f.gotSess.IsBuilder || len(f.gotSess.Roles) != 1 || f.gotSess.Roles[0] != "admin" {
		t.Fatalf("session: %+v", f.gotSess)
	}
	body := `{"note":"x","owner_id":"bob","isBuilder":true,"IsBuilder":true}`
	_ = sendJSON(t, app, "POST", visitorBase+"/tables/orders/rows", body, hdr)
	if f.gotSess.IsBuilder || f.gotSess.UserID != "alice" {
		t.Fatalf("the body changed the session: %+v", f.gotSess)
	}
}

func TestInvalidCredentialsAreRefusedNotTreatedAsAnonymous(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "test-secret")
	f := &fakeDataService{}
	app, _ := visitorTestApp(f)
	cases := map[string]map[string]string{
		"forged assertion":           {siteauth.HeaderSiteUserAssertion: "not-a-real-assertion"},
		"assertion for another site": {siteauth.HeaderSiteUserAssertion: signedAssertion(t, "other-project", "alice")},
		"token with no auth config":  {siteauth.HeaderSiteAuthToken: "some-jwt"},
	}
	for name, hdr := range cases {
		f.gotQuery.Table = ""
		if r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"products"}`, hdr); r.status != http.StatusUnauthorized {
			t.Errorf("%s: got %d, want 401", name, r.status)
		}
		if f.gotQuery.Table != "" {
			t.Errorf("%s: the query ran anyway", name)
		}
	}
}

func TestAnAppAtItsConcurrencyLimitGetsTooManyRequests(t *testing.T) {
	f := &fakeDataService{}
	app, h := visitorTestApp(f)
	var releases []func()
	for i := 0; i < maxVisitorRequestsPerApp; i++ {
		rel, ok := h.limiter.Acquire("p1")
		if !ok {
			t.Fatal("setup: limiter refused early")
		}
		releases = append(releases, rel)
	}
	r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"products"}`, nil)
	if r.status != http.StatusTooManyRequests {
		t.Fatalf("got %d", r.status)
	}
	if r := sendJSON(t, app, "POST", "/public/projects/p2/app-data/query", `{"table":"products"}`, nil); r.status != 200 {
		t.Fatalf("another app was blocked: %d", r.status)
	}
	releases[0]()
	if r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"products"}`, nil); r.status != 200 {
		t.Fatalf("a freed slot was not usable: %d", r.status)
	}
	if _, ok := h.limiter.Acquire("p1"); !ok {
		t.Fatal("a finished request kept its slot")
	}
}

func TestOversizedVisitorBodiesAreRejected(t *testing.T) {
	f := &fakeDataService{}
	app, _ := visitorTestApp(f)
	big := `{"note":"` + strings.Repeat("x", maxVisitorRequestBytes) + `"}`
	if r := sendJSON(t, app, "POST", visitorBase+"/tables/orders/rows", big, nil); r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", r.status)
	}
	if f.gotTable != "" {
		t.Fatal("an oversized body reached the service")
	}
}

func TestMalformedVisitorBodiesAreBadRequestsWithoutDetail(t *testing.T) {
	app, _ := visitorTestApp(&fakeDataService{})
	for _, target := range []string{"/query", "/tables/t/rows"} {
		r := sendJSON(t, app, "POST", visitorBase+target, `{not json`, nil)
		if r.status != http.StatusBadRequest {
			t.Errorf("%s: got %d", target, r.status)
		}
	}
}

func TestVisitorErrorsDoNotLeakInternals(t *testing.T) {
	app, _ := visitorTestApp(&fakeDataService{err: errInternal})
	r := sendJSON(t, app, "POST", visitorBase+"/query", `{"table":"t"}`, nil)
	if r.status != 500 || strings.Contains(r.body, leakMarker) {
		t.Fatalf("%d %s", r.status, r.body)
	}
}
