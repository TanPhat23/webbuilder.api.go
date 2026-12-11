package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/appdata"
)

type fakeAppData struct {
	err      error
	plan     appdata.Plan
	gotSess  appdata.Session
	gotTable string
	gotID    string
	gotQuery appdata.Query
	gotVals  map[string]any
	gotOpts  appdata.ApplyOptions
}

func (f *fakeAppData) Stored(context.Context, string) (appdata.Stored, error) {
	return appdata.Stored{Version: 3, Schema: appdata.Schema{Tables: []appdata.Table{}}}, f.err
}
func (f *fakeAppData) Plan(context.Context, string, appdata.Schema) (appdata.Plan, error) {
	return f.plan, f.err
}
func (f *fakeAppData) Apply(_ context.Context, _ string, _ appdata.Schema, o appdata.ApplyOptions) (appdata.Result, error) {
	f.gotOpts = o
	return appdata.Result{Version: 4, Plan: f.plan}, f.err
}
func (f *fakeAppData) Query(_ context.Context, _ string, s appdata.Session, q appdata.Query) (appdata.QueryResult, error) {
	f.gotSess, f.gotQuery = s, q
	return appdata.QueryResult{Rows: []appdata.Row{{"id": "1"}}}, f.err
}
func (f *fakeAppData) Insert(_ context.Context, _ string, s appdata.Session, table string, v map[string]any) (appdata.Row, error) {
	f.gotSess, f.gotTable, f.gotVals = s, table, v
	return appdata.Row{"id": "1"}, f.err
}
func (f *fakeAppData) Update(_ context.Context, _ string, s appdata.Session, table, id string, v map[string]any) (appdata.Row, error) {
	f.gotSess, f.gotTable, f.gotID, f.gotVals = s, table, id, v
	return appdata.Row{"id": id}, f.err
}
func (f *fakeAppData) Delete(_ context.Context, _ string, s appdata.Session, table, id string) error {
	f.gotSess, f.gotTable, f.gotID = s, table, id
	return f.err
}
func (f *fakeAppData) PlaceOrder(_ context.Context, _ string, s appdata.Session, _ appdata.PlaceOrderInput) (appdata.PlaceOrderResult, error) {
	f.gotSess = s
	return appdata.PlaceOrderResult{Order: appdata.Row{"id": "ord-1", "status": "pending", "total": 100000}}, f.err
}
func (f *fakeAppData) GetPayOSStatus(context.Context, string) (appdata.PayOSStatus, error) {
	return appdata.PayOSStatus{Configured: true, ClientIDHint: "...1234"}, f.err
}
func (f *fakeAppData) SavePayOSConfig(context.Context, string, appdata.PayOSConfig) (appdata.PayOSStatus, error) {
	return appdata.PayOSStatus{Configured: true, ClientIDHint: "...1234"}, f.err
}
func (f *fakeAppData) DeletePayOSConfig(context.Context, string) error {
	return f.err
}
func (f *fakeAppData) HandlePayOSWebhook(context.Context, string, []byte) (appdata.WebhookResult, error) {
	return appdata.WebhookResult{OrderID: "ord-1", OrderCode: 12345, Paid: true}, f.err
}

func appDataApp(userID string, svc AppDataService) *fiber.App {
	return newKitApp(userID, func(app *fiber.App) {
		h := NewAppDataHandler(svc)
		g := app.Group("/projects/:projectid/app-data")
		g.Get("/schema", h.GetSchema)
		g.Post("/schema/plan", h.PlanSchema)
		g.Put("/schema", h.ApplySchema)
		g.Post("/query", h.Query)
		g.Post("/tables/:table/rows", h.InsertRow)
		g.Patch("/tables/:table/rows/:id", h.UpdateRow)
		g.Delete("/tables/:table/rows/:id", h.DeleteRow)
	})
}

const adBase = "/projects/p1/app-data"

func TestAppDataIsOffWithoutADatabase(t *testing.T) {
	app := appDataApp("u1", nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/schema", ""}, {"PUT", "/schema", `{}`}, {"POST", "/query", `{"table":"t"}`}, {"DELETE", "/tables/t/rows/1", ""},
	} {
		if r := kitSend(t, app, tc.method, adBase+tc.path, tc.body); r.status != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d, want 503", tc.method, tc.path, r.status)
		}
	}
}

func TestAppDataRequiresALoggedInUser(t *testing.T) {
	app := appDataApp("", &fakeAppData{})
	if r := kitSend(t, app, "GET", adBase+"/schema", ""); r.status != http.StatusUnauthorized {
		t.Fatalf("got %d", r.status)
	}
}

func TestAppDataRoutesActAsABuilder(t *testing.T) {
	f := &fakeAppData{}
	app := appDataApp("u1", f)
	if r := kitSend(t, app, "POST", adBase+"/query", `{"table":"products","limit":5}`); r.status != 200 {
		t.Fatalf("query: %d %s", r.status, r.body)
	}
	if !f.gotSess.IsBuilder || f.gotSess.UserID != "u1" || f.gotQuery.Table != "products" || f.gotQuery.Limit != 5 {
		t.Fatalf("session or query not passed through: %+v %+v", f.gotSess, f.gotQuery)
	}
	if r := kitSend(t, app, "POST", adBase+"/tables/orders/rows", `{"note":"x"}`); r.status != 201 || f.gotTable != "orders" || f.gotVals["note"] != "x" {
		t.Fatalf("insert: %d %s %+v", r.status, r.body, f)
	}
	if r := kitSend(t, app, "PATCH", adBase+"/tables/orders/rows/r9", `{"note":"y"}`); r.status != 200 || f.gotID != "r9" {
		t.Fatalf("update: %d %s", r.status, r.body)
	}
	if r := kitSend(t, app, "DELETE", adBase+"/tables/orders/rows/r9", ""); r.status != http.StatusNoContent {
		t.Fatalf("delete: %d", r.status)
	}
	r := kitSend(t, app, "PUT", adBase+"/schema", `{"schema":{"tables":[]},"expectedVersion":3,"confirmDestructive":true}`)
	if r.status != 200 || f.gotOpts.ExpectedVersion != 3 || !f.gotOpts.ConfirmDestructive || r.object(t)["version"] != float64(4) {
		t.Fatalf("apply: %d %s %+v", r.status, r.body, f.gotOpts)
	}
}

func TestAppDataErrorsMapToTheRightStatus(t *testing.T) {
	zero := int64(12)
	destructive := appdata.Plan{Highest: appdata.ClassDestructive, Steps: []appdata.Step{
		{Class: appdata.ClassDestructive, Kind: "drop_column", Description: "Remove price", SQL: []string{"ALTER TABLE secret_sql"}, AffectedRows: &zero}}}
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"invalid query":  {fmt.Errorf("%w: no such column", appdata.ErrInvalidQuery), 400, ""},
		"invalid schema": {fmt.Errorf("%w: bad name", appdata.ErrInvalidSchema), 400, ""},
		"constraint":     {fmt.Errorf("%w (a required value is missing)", appdata.ErrConstraint), 400, ""},
		"unsupported":    {appdata.ErrUnsupportedChange, 400, ""},
		"forbidden":      {appdata.ErrNotPermitted, 403, ""},
		"missing":        {appdata.ErrNotFound, 404, ""},
		"stale":          {appdata.ErrVersionConflict, 409, "version_conflict"},
		"confirm":        {&appdata.ConfirmationError{Plan: destructive}, 409, "needs_confirmation"},
		"precheck":       {&appdata.PrecheckError{Message: "2 rows have no sku", Count: 2}, 422, "data_conflict"},
		"internal":       {errInternal, 500, ""},
	} {
		app := appDataApp("u1", &fakeAppData{err: tc.err})
		r := kitSend(t, app, "PUT", adBase+"/schema", `{"schema":{"tables":[]}}`)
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
	f := &fakeAppData{plan: appdata.Plan{Highest: appdata.ClassGuarded, Steps: []appdata.Step{
		{Class: appdata.ClassGuarded, Kind: "set_required", Description: "Make sku required", SQL: []string{"ALTER TABLE secret_sql"}, AffectedRows: &n}}}}
	r := kitSend(t, appDataApp("u1", f), "POST", adBase+"/schema/plan", `{"schema":{"tables":[]}}`)
	if r.status != 200 || strings.Contains(r.body, "secret_sql") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	steps := r.object(t)["steps"].([]any)
	first := steps[0].(map[string]any)
	if r.object(t)["highest"] != "guarded" || first["class"] != "guarded" || first["affectedRows"] != float64(7) {
		t.Fatalf("%s", r.body)
	}
}
