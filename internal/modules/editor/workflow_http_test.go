package editor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

type eventWorkflowSvcStub struct {
	EventWorkflowService
	err         error
	nilOnGet    bool
	emptyCreate bool

	created    *models.EventWorkflow
	createUser string
	updatedID  string
	updated    *models.EventWorkflow
	enabledID  string
	enabled    *bool
	deletedID  string
	fProject   string
	fUser      string
	fEnabled   *bool
	fSearch    string
}

func (s *eventWorkflowSvcStub) Create(_ context.Context, w *models.EventWorkflow, userID string) (*models.EventWorkflow, error) {
	s.created, s.createUser = w, strings.Clone(userID)
	if s.err != nil {
		return nil, s.err
	}
	w.Id = "wf-new"
	if s.emptyCreate {
		w.CanvasData, w.Handlers = nil, nil
	}
	return w, nil
}
func (s *eventWorkflowSvcStub) GetByID(_ context.Context, id string) (*models.EventWorkflow, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.nilOnGet {
		return nil, nil
	}
	return &models.EventWorkflow{Id: id, Name: "existing", Enabled: true}, nil
}
func (s *eventWorkflowSvcStub) ListWithFilters(_ context.Context, projectID, userID string, enabled *bool, search string) ([]models.EventWorkflow, error) {
	s.fProject, s.fUser, s.fEnabled, s.fSearch = strings.Clone(projectID), strings.Clone(userID), enabled, strings.Clone(search)
	if s.err != nil {
		return nil, s.err
	}
	return []models.EventWorkflow{{Id: "w1"}, {Id: "w2"}, {Id: "w3"}}, nil
}
func (s *eventWorkflowSvcStub) Update(_ context.Context, id string, w *models.EventWorkflow) (*models.EventWorkflow, error) {
	s.updatedID, s.updated = strings.Clone(id), w
	if s.err != nil && !s.nilOnGet {
		return w, nil
	}
	w.Id = id
	return w, nil
}
func (s *eventWorkflowSvcStub) SetEnabled(_ context.Context, id string, enabled bool) error {
	s.enabledID, s.enabled = strings.Clone(id), &enabled
	return s.err
}
func (s *eventWorkflowSvcStub) Delete(_ context.Context, id string) error {
	s.deletedID = strings.Clone(id)
	return s.err
}

type eventWorkflowUpdateFailStub struct {
	eventWorkflowSvcStub
	updateErr error
}

func (s *eventWorkflowUpdateFailStub) Update(context.Context, string, *models.EventWorkflow) (*models.EventWorkflow, error) {
	return nil, s.updateErr
}

func eventWorkflowKit(userID string, svc EventWorkflowService, links ElementEventWorkflowService) *fiber.App {
	h := NewEventWorkflowHandler(svc, links)
	return newKitApp(userID, func(app *fiber.App) {
		app.Post("/workflows", h.Create)
		app.Get("/projects/:projectid/workflows", h.ListByProject)
		app.Get("/workflows/:id/elements", h.ListElements)
		app.Patch("/workflows/:id/enabled", h.SetEnabled)
		app.Get("/workflows/:id", h.GetByID)
		app.Put("/workflows/:id", h.Update)
		app.Delete("/workflows/:id", h.Delete)
		app.Get("/noparam/get", h.GetByID)
		app.Get("/noparam/project", h.ListByProject)
		app.Put("/noparam/update", h.Update)
		app.Patch("/noparam/enabled", h.SetEnabled)
		app.Delete("/noparam/delete", h.Delete)
		app.Get("/noparam/elements", h.ListElements)
	})
}

func eventWorkflowDefaultKit(userID string, svc EventWorkflowService, linkErr error) *fiber.App {
	return eventWorkflowKit(userID, svc, &elementEventWorkflowSvcStub{err: linkErr})
}

func TestEventWorkflowHandlerStatuses(t *testing.T) {
	nf := gorm.ErrRecordNotFound
	cases := []struct {
		name         string
		user         string
		method, path string
		body         string
		err          error
		nilOnGet     bool
		want         int
		contains     string
	}{
		{"create ok", "u1", "POST", "/workflows", `{"projectId":"p1","name":"Flow"}`, nil, false, 201, "wf-new"},
		{"create unauthenticated", "", "POST", "/workflows", `{"projectId":"p1","name":"Flow"}`, nil, false, 401, "Unauthorized"},
		{"create bad json", "u1", "POST", "/workflows", `{`, nil, false, 0, ""},
		{"create missing name", "u1", "POST", "/workflows", `{"projectId":"p1"}`, nil, false, 0, ""},
		{"create project missing", "u1", "POST", "/workflows", `{"projectId":"p1","name":"Flow"}`, nf, false, 404, "Project not found"},
		{"create internal", "u1", "POST", "/workflows", `{"projectId":"p1","name":"Flow"}`, errInternal, false, 500, "Failed to create event workflow"},

		{"get ok", "", "GET", "/workflows/w1", "", nil, false, 200, `"id":"w1"`},
		{"get missing param", "", "GET", "/noparam/get", "", nil, false, 400, "id is required"},
		{"get not found", "", "GET", "/workflows/w1", "", nf, false, 404, "Event workflow not found"},
		{"get nil result", "", "GET", "/workflows/w1", "", nil, true, 404, "Event workflow not found"},
		{"get internal", "", "GET", "/workflows/w1", "", errInternal, false, 500, "Failed to retrieve event workflow"},

		{"project list ok", "u1", "GET", "/projects/p1/workflows", "", nil, false, 200, `"count":3`},
		{"project list unauthenticated", "", "GET", "/projects/p1/workflows", "", nil, false, 401, "Unauthorized"},
		{"project list missing param", "u1", "GET", "/noparam/project", "", nil, false, 400, "projectid is required"},
		{"project list not found", "u1", "GET", "/projects/p1/workflows", "", nf, false, 404, "Project not found"},
		{"project list internal", "u1", "GET", "/projects/p1/workflows", "", errInternal, false, 500, "Failed to retrieve event workflows"},

		{"update ok", "", "PUT", "/workflows/w1", `{"name":"Renamed"}`, nil, false, 200, "Renamed"},
		{"update missing param", "", "PUT", "/noparam/update", `{"name":"x"}`, nil, false, 400, "id is required"},
		{"update lookup not found", "", "PUT", "/workflows/w1", `{"name":"x"}`, nf, false, 404, "Event workflow not found"},
		{"update lookup internal", "", "PUT", "/workflows/w1", `{"name":"x"}`, errInternal, false, 500, "Failed to retrieve event workflow"},
		{"update nil lookup", "", "PUT", "/workflows/w1", `{"name":"x"}`, nil, true, 404, "Event workflow not found"},
		{"update bad json", "", "PUT", "/workflows/w1", `[`, nil, false, 0, ""},
		{"update empty name", "", "PUT", "/workflows/w1", `{"name":""}`, nil, false, 0, ""},

		{"enabled ok", "", "PATCH", "/workflows/w1/enabled", `{"enabled":false}`, nil, false, 200, `"enabled":false`},
		{"enabled missing param", "", "PATCH", "/noparam/enabled", `{"enabled":true}`, nil, false, 400, "id is required"},
		{"enabled bad json", "", "PATCH", "/workflows/w1/enabled", `{`, nil, false, 0, ""},
		{"enabled missing value", "", "PATCH", "/workflows/w1/enabled", `{}`, nil, false, 0, ""},
		{"enabled not found", "", "PATCH", "/workflows/w1/enabled", `{"enabled":true}`, nf, false, 404, "Event workflow not found"},
		{"enabled internal", "", "PATCH", "/workflows/w1/enabled", `{"enabled":true}`, errInternal, false, 500, "Failed to update event workflow status"},

		{"delete ok", "", "DELETE", "/workflows/w1", "", nil, false, 204, ""},
		{"delete missing param", "", "DELETE", "/noparam/delete", "", nil, false, 400, "id is required"},
		{"delete not found", "", "DELETE", "/workflows/w1", "", nf, false, 404, "Event workflow not found"},
		{"delete internal", "", "DELETE", "/workflows/w1", "", errInternal, false, 500, "Failed to delete event workflow"},

		{"elements ok", "", "GET", "/workflows/w1/elements", "", nil, false, 200, `"count":2`},
		{"elements missing param", "", "GET", "/noparam/elements", "", nil, false, 400, "id is required"},
	}
	for _, tc := range cases {
		svc := &eventWorkflowSvcStub{err: tc.err, nilOnGet: tc.nilOnGet}
		r := kitSend(t, eventWorkflowDefaultKit(tc.user, svc, nil), tc.method, tc.path, tc.body)
		assertKitOutcome(t, tc.name, r, tc.want, tc.contains)
	}
}

func assertKitOutcome(t *testing.T, name string, r kitReply, want int, contains string) {
	t.Helper()
	if contains == "" {
		kitExpect(t, r, want)
		return
	}
	kitExpect(t, r, want, contains)
}

func TestEventWorkflowElementsInternalError(t *testing.T) {
	r := kitSend(t, eventWorkflowDefaultKit("", &eventWorkflowSvcStub{}, errInternal), "GET", "/workflows/w1/elements", "")
	kitExpect(t, r, 500, "Failed to retrieve elements")
}

func TestEventWorkflowUpdateFailureAfterLookup(t *testing.T) {
	for _, tc := range []struct {
		err      error
		want     int
		contains string
	}{
		{gorm.ErrRecordNotFound, 404, "Event workflow not found"},
		{errInternal, 500, "Failed to update event workflow"},
	} {
		svc := &eventWorkflowUpdateFailStub{updateErr: tc.err}
		kitExpect(t, kitSend(t, eventWorkflowDefaultKit("", svc, nil), "PUT", "/workflows/w1", `{"name":"x"}`), tc.want, tc.contains)
	}
}

func TestEventWorkflowCreateMapsRequestAndDefaultsJSON(t *testing.T) {
	svc := &eventWorkflowSvcStub{emptyCreate: true}
	r := kitSend(t, eventWorkflowDefaultKit("u5", svc, nil), "POST", "/workflows",
		`{"projectId":"p2","name":"Flow","description":"desc","canvasData":{"nodes":[]},"handlers":[{"a":1}],"enabled":true}`)
	kitExpect(t, r, 201)
	assertCreatedEventWorkflow(t, svc)
	body := r.object(t)
	if string(mustMarshal(t, body["canvasData"])) != "{}" || string(mustMarshal(t, body["handlers"])) != "[]" {
		t.Fatalf("defaults not applied: %s", r.body)
	}
}

func assertCreatedEventWorkflow(t *testing.T, svc *eventWorkflowSvcStub) {
	t.Helper()
	c := svc.created
	if svc.createUser != "u5" || c == nil || c.ProjectId != "p2" || c.Name != "Flow" || !c.Enabled {
		t.Fatalf("user=%q created=%+v", svc.createUser, c)
	}
	if c.Description == nil || *c.Description != "desc" {
		t.Fatalf("unexpected description: %+v", c.Description)
	}
	if string(c.CanvasData) != "{}" && string(c.CanvasData) != `{"nodes":[]}` {
		t.Fatalf("canvas %s", c.CanvasData)
	}
}

func TestEventWorkflowCreateKeepsProvidedJSONAndDisabledByDefault(t *testing.T) {
	svc := &eventWorkflowSvcStub{}
	r := kitSend(t, eventWorkflowDefaultKit("u5", svc, nil), "POST", "/workflows",
		`{"projectId":"p2","name":"Flow","canvasData":{"nodes":[1]},"handlers":[{"a":1}]}`)
	kitExpect(t, r, 201)
	if svc.created.Enabled {
		t.Fatal("workflows must be created disabled unless requested")
	}
	body := r.object(t)
	if string(mustMarshal(t, body["canvasData"])) != `{"nodes":[1]}` || string(mustMarshal(t, body["handlers"])) != `[{"a":1}]` {
		t.Fatalf("body %s", r.body)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEventWorkflowProjectListParsesFilters(t *testing.T) {
	cases := []struct {
		query   string
		enabled *bool
		search  string
	}{
		{"", nil, ""},
		{"?enabled=true", boolp(true), ""},
		{"?enabled=false&search=login", boolp(false), "login"},
		{"?enabled=banana", nil, ""},
	}
	for _, c := range cases {
		svc := &eventWorkflowSvcStub{}
		r := kitSend(t, eventWorkflowDefaultKit("u2", svc, nil), "GET", "/projects/p4/workflows"+c.query, "")
		kitExpect(t, r, 200, `"count":3`)
		if svc.fProject != "p4" || svc.fUser != "u2" || svc.fSearch != c.search {
			t.Errorf("query %q: project=%q user=%q search=%q", c.query, svc.fProject, svc.fUser, svc.fSearch)
		}
		if (svc.fEnabled == nil) != (c.enabled == nil) || (c.enabled != nil && *svc.fEnabled != *c.enabled) {
			t.Errorf("query %q: enabled=%v want %v", c.query, svc.fEnabled, c.enabled)
		}
	}
}

func TestEventWorkflowUpdateMapsBody(t *testing.T) {
	svc := &eventWorkflowSvcStub{}
	r := kitSend(t, eventWorkflowDefaultKit("", svc, nil), "PUT", "/workflows/w8",
		`{"name":"New","description":"d","canvasData":{"k":1},"handlers":[],"enabled":true}`)
	kitExpect(t, r, 200, `"name":"New"`)
	assertUpdatedWorkflow(t, svc.updatedID, svc.updated)
	kitExpect(t, kitSend(t, eventWorkflowDefaultKit("", svc, nil), "PUT", "/workflows/w8", `{"name":"New"}`), 200)
	if !svc.updated.Enabled {
		t.Fatal("omitted enabled must preserve the existing value")
	}
}

func assertUpdatedWorkflow(t *testing.T, updatedID string, u *models.EventWorkflow) {
	t.Helper()
	if updatedID != "w8" || u == nil || u.Name != "New" || !u.Enabled {
		t.Fatalf("id=%q updated=%+v", updatedID, u)
	}
	if u.Description == nil || *u.Description != "d" || string(u.CanvasData) != `{"k":1}` {
		t.Fatalf("unexpected description/canvas: %+v", u)
	}
}

func TestEventWorkflowEnabledAndDeleteForwardIDs(t *testing.T) {
	svc := &eventWorkflowSvcStub{}
	app := eventWorkflowDefaultKit("", svc, nil)
	kitExpect(t, kitSend(t, app, "PATCH", "/workflows/w2/enabled", `{"enabled":true}`), 200, `"enabled":true`)
	if svc.enabledID != "w2" || svc.enabled == nil || !*svc.enabled {
		t.Fatalf("enabled id=%q value=%v", svc.enabledID, svc.enabled)
	}
	kitExpect(t, kitSend(t, app, "DELETE", "/workflows/w2", ""), 204)
	if svc.deletedID != "w2" {
		t.Fatalf("deleted %q", svc.deletedID)
	}
}

func TestEventWorkflowEmptyUpdates(t *testing.T) {
	svc := &eventWorkflowSvcStub{}
	app := eventWorkflowDefaultKit("", svc, nil)
	kitExpect(t, kitSend(t, app, "PUT", "/workflows/w1", `{}`), 200)
	if svc.updated == nil || svc.updated.Name != "existing" || !svc.updated.Enabled {
		t.Fatalf("update = %+v", svc.updated)
	}
	kitExpect(t, kitSend(t, app, "PATCH", "/workflows/w1/enabled", `{}`), 400)
}

type elementEventWorkflowSvcStub struct {
	ElementEventWorkflowService
	err      error
	nilOnGet bool

	created    *models.ElementEventWorkflow
	updatedID  string
	updated    *models.ElementEventWorkflow
	deletedID  string
	calls      []string
	byPage     string
	delElement string
	delFlow    string
}

func (s *elementEventWorkflowSvcStub) Create(_ context.Context, e *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	s.created = e
	if s.err != nil {
		return nil, s.err
	}
	e.Id = "eew-new"
	return e, nil
}
func (s *elementEventWorkflowSvcStub) GetByID(_ context.Context, id string) (*models.ElementEventWorkflow, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.nilOnGet {
		return nil, nil
	}
	return &models.ElementEventWorkflow{Id: id, ElementId: "e1", WorkflowId: "w1", EventName: "onClick"}, nil
}
func (s *elementEventWorkflowSvcStub) list(call string) ([]models.ElementEventWorkflow, error) {
	s.calls = append(s.calls, call)
	if s.err != nil {
		return nil, s.err
	}
	return []models.ElementEventWorkflow{{Id: "l1"}, {Id: "l2"}}, nil
}
func (s *elementEventWorkflowSvcStub) ListByPage(_ context.Context, p string) ([]models.ElementEventWorkflow, error) {
	s.byPage = strings.Clone(p)
	return s.list("page")
}
func (s *elementEventWorkflowSvcStub) ListByElement(_ context.Context, id string) ([]models.ElementEventWorkflow, error) {
	return s.list("element:" + strings.Clone(id))
}
func (s *elementEventWorkflowSvcStub) ListByWorkflow(_ context.Context, id string) ([]models.ElementEventWorkflow, error) {
	return s.list("workflow:" + strings.Clone(id))
}
func (s *elementEventWorkflowSvcStub) ListByFilters(_ context.Context, e, w, n string) ([]models.ElementEventWorkflow, error) {
	return s.list(strings.Clone("filters:" + e + "|" + w + "|" + n))
}
func (s *elementEventWorkflowSvcStub) ListAll(context.Context) ([]models.ElementEventWorkflow, error) {
	return s.list("all")
}
func (s *elementEventWorkflowSvcStub) Update(_ context.Context, id string, e *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	s.updatedID, s.updated = strings.Clone(id), e
	return e, nil
}
func (s *elementEventWorkflowSvcStub) Delete(_ context.Context, id string) error {
	s.deletedID = strings.Clone(id)
	return nil
}
func (s *elementEventWorkflowSvcStub) DeleteByElement(_ context.Context, id string) error {
	s.delElement = strings.Clone(id)
	return s.err
}
func (s *elementEventWorkflowSvcStub) DeleteByWorkflow(_ context.Context, id string) error {
	s.delFlow = strings.Clone(id)
	return s.err
}

type elementEventWorkflowFailingStub struct {
	elementEventWorkflowSvcStub
	updateErr, deleteErr error
}

func (s *elementEventWorkflowFailingStub) Update(context.Context, string, *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	return nil, s.updateErr
}
func (s *elementEventWorkflowFailingStub) Delete(context.Context, string) error {
	return s.deleteErr
}

type elementEventWorkflowPageStub struct {
	err error
}

func (s *elementEventWorkflowPageStub) GetByID(_ context.Context, id string) (*models.Page, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &models.Page{Id: id, ProjectId: "proj-1"}, nil
}

type elementEventWorkflowProjectStub struct {
	err        error
	gotProject string
	gotUser    string
}

func (s *elementEventWorkflowProjectStub) GetWithAccess(_ context.Context, projectID, userID string) (*models.Project, error) {
	s.gotProject, s.gotUser = strings.Clone(projectID), strings.Clone(userID)
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID}, nil
}

func elementEventWorkflowKit(userID string, svc ElementEventWorkflowService, pages PageLookup, projects ProjectAccessChecker) *fiber.App {
	h := NewElementEventWorkflowHandler(svc, projects, pages)
	return newKitApp(userID, func(app *fiber.App) {
		app.Post("/eew", h.Create)
		app.Get("/eew", h.List)
		app.Get("/eew/page/:pageId", h.ListByPage)
		app.Delete("/eew/element/:elementId", h.DeleteByElement)
		app.Delete("/eew/workflow/:workflowId", h.DeleteByWorkflow)
		app.Get("/eew/:id", h.GetByID)
		app.Patch("/eew/:id", h.Update)
		app.Delete("/eew/:id", h.Delete)
		app.Get("/noparam/get", h.GetByID)
		app.Get("/noparam/page", h.ListByPage)
		app.Patch("/noparam/update", h.Update)
		app.Delete("/noparam/delete", h.Delete)
		app.Delete("/noparam/element", h.DeleteByElement)
		app.Delete("/noparam/workflow", h.DeleteByWorkflow)
	})
}

func elementEventWorkflowDefaultKit(userID string, svc ElementEventWorkflowService) *fiber.App {
	return elementEventWorkflowKit(userID, svc, &elementEventWorkflowPageStub{}, &elementEventWorkflowProjectStub{})
}

func TestElementEventWorkflowHandlerStatuses(t *testing.T) {
	nf := gorm.ErrRecordNotFound
	cases := []struct {
		name         string
		user         string
		method, path string
		body         string
		err          error
		nilOnGet     bool
		want         int
		contains     string
	}{
		{"create ok", "u1", "POST", "/eew", `{"elementId":"e1","workflowId":"w1","eventName":"onClick"}`, nil, false, 201, "eew-new"},
		{"create unauthenticated", "", "POST", "/eew", `{"elementId":"e1","workflowId":"w1","eventName":"onClick"}`, nil, false, 401, "Unauthorized"},
		{"create bad json", "u1", "POST", "/eew", `{`, nil, false, 0, ""},
		{"create missing event", "u1", "POST", "/eew", `{"elementId":"e1","workflowId":"w1"}`, nil, false, 0, ""},
		{"create internal", "u1", "POST", "/eew", `{"elementId":"e1","workflowId":"w1","eventName":"x"}`, errInternal, false, 500, "Failed to create element event workflow"},

		{"get ok", "u1", "GET", "/eew/l1", "", nil, false, 200, `"id":"l1"`},
		{"get unauthenticated", "", "GET", "/eew/l1", "", nil, false, 401, "Unauthorized"},
		{"get missing param", "u1", "GET", "/noparam/get", "", nil, false, 400, "id is required"},
		{"get not found", "u1", "GET", "/eew/l1", "", nf, false, 404, "Element event workflow not found"},
		{"get nil result", "u1", "GET", "/eew/l1", "", nil, true, 404, "Element event workflow not found"},
		{"get internal", "u1", "GET", "/eew/l1", "", errInternal, false, 500, "Failed to retrieve element event workflow"},

		{"list all", "u1", "GET", "/eew", "", nil, false, 200, `"count":2`},
		{"list unauthenticated", "", "GET", "/eew", "", nil, false, 401, "Unauthorized"},
		{"list by element", "u1", "GET", "/eew?elementId=e1", "", nil, false, 200, `"count":2`},
		{"list by workflow", "u1", "GET", "/eew?workflowId=w1", "", nil, false, 200, `"count":2`},
		{"list by filters", "u1", "GET", "/eew?elementId=e1&eventName=onClick", "", nil, false, 200, `"count":2`},
		{"list by event name only", "u1", "GET", "/eew?eventName=onClick", "", nil, false, 200, `"count":2`},
		{"list by element internal", "u1", "GET", "/eew?elementId=e1", "", errInternal, false, 500, "Failed to retrieve element event workflows"},
		{"list by workflow internal", "u1", "GET", "/eew?workflowId=w1", "", errInternal, false, 500, "Failed to retrieve element event workflows"},
		{"list by filters internal", "u1", "GET", "/eew?eventName=x", "", errInternal, false, 500, "Failed to retrieve element event workflows"},
		{"list all internal", "u1", "GET", "/eew", "", errInternal, false, 500, "Failed to retrieve element event workflows"},

		{"page ok", "u1", "GET", "/eew/page/pg1", "", nil, false, 200, `"count":2`},
		{"page unauthenticated", "", "GET", "/eew/page/pg1", "", nil, false, 401, "Unauthorized"},
		{"page missing param", "u1", "GET", "/noparam/page", "", nil, false, 400, "pageId is required"},
		{"page workflows internal", "u1", "GET", "/eew/page/pg1", "", errInternal, false, 500, "Failed to retrieve element event workflows"},

		{"update ok", "u1", "PATCH", "/eew/l1", `{"eventName":"onHover"}`, nil, false, 200, "onHover"},
		{"update unauthenticated", "", "PATCH", "/eew/l1", `{"eventName":"onHover"}`, nil, false, 401, "Unauthorized"},
		{"update missing param", "u1", "PATCH", "/noparam/update", `{"eventName":"x"}`, nil, false, 400, "id is required"},
		{"update lookup not found", "u1", "PATCH", "/eew/l1", `{"eventName":"x"}`, nf, false, 404, "Element event workflow not found"},
		{"update lookup internal", "u1", "PATCH", "/eew/l1", `{"eventName":"x"}`, errInternal, false, 500, "Failed to retrieve element event workflow"},
		{"update nil lookup", "u1", "PATCH", "/eew/l1", `{"eventName":"x"}`, nil, true, 404, "Element event workflow not found"},
		{"update bad json", "u1", "PATCH", "/eew/l1", `[`, nil, false, 0, ""},
		{"update empty event", "u1", "PATCH", "/eew/l1", `{"eventName":""}`, nil, false, 0, ""},

		{"delete ok", "u1", "DELETE", "/eew/l1", "", nil, false, 204, ""},
		{"delete unauthenticated", "", "DELETE", "/eew/l1", "", nil, false, 401, "Unauthorized"},
		{"delete missing param", "u1", "DELETE", "/noparam/delete", "", nil, false, 400, "id is required"},
		{"delete lookup not found", "u1", "DELETE", "/eew/l1", "", nf, false, 404, "Element event workflow not found"},
		{"delete lookup internal", "u1", "DELETE", "/eew/l1", "", errInternal, false, 500, "Failed to retrieve element event workflow"},
		{"delete nil lookup", "u1", "DELETE", "/eew/l1", "", nil, true, 404, "Element event workflow not found"},

		{"delete by element ok", "u1", "DELETE", "/eew/element/e1", "", nil, false, 200, "Element event workflows deleted successfully"},
		{"delete by element unauthenticated", "", "DELETE", "/eew/element/e1", "", nil, false, 401, "Unauthorized"},
		{"delete by element missing param", "u1", "DELETE", "/noparam/element", "", nil, false, 400, "elementId is required"},
		{"delete by element internal", "u1", "DELETE", "/eew/element/e1", "", errInternal, false, 500, "Failed to delete element event workflows"},
		{"delete by workflow ok", "u1", "DELETE", "/eew/workflow/w1", "", nil, false, 200, "Element event workflows deleted successfully"},
		{"delete by workflow missing param", "u1", "DELETE", "/noparam/workflow", "", nil, false, 400, "workflowId is required"},
		{"delete by workflow internal", "u1", "DELETE", "/eew/workflow/w1", "", errInternal, false, 500, "Failed to delete element event workflows"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &elementEventWorkflowSvcStub{err: tc.err, nilOnGet: tc.nilOnGet}
			r := kitSend(t, elementEventWorkflowDefaultKit(tc.user, svc), tc.method, tc.path, tc.body)
			if tc.contains == "" {
				kitExpect(t, r, tc.want)
			} else {
				kitExpect(t, r, tc.want, tc.contains)
			}
		})
	}
}

func TestElementEventWorkflowCreateMapsRequestToModel(t *testing.T) {
	svc := &elementEventWorkflowSvcStub{}
	kitExpect(t, kitSend(t, elementEventWorkflowDefaultKit("u1", svc), "POST", "/eew", `{"elementId":"e5","workflowId":"w6","eventName":"onLoad"}`), 201, `"id":"eew-new"`)
	if svc.created == nil || svc.created.ElementId != "e5" || svc.created.WorkflowId != "w6" || svc.created.EventName != "onLoad" {
		t.Fatalf("created %+v", svc.created)
	}
}

func TestElementEventWorkflowListPicksTheMatchingQuery(t *testing.T) {
	cases := []struct{ query, call string }{
		{"", "all"},
		{"?elementId=e1", "element:e1"},
		{"?workflowId=w1", "workflow:w1"},
		{"?elementId=e1&workflowId=w1", "filters:e1|w1|"},
		{"?elementId=e1&eventName=onClick", "filters:e1||onClick"},
		{"?eventName=onClick", "filters:||onClick"},
		{"?elementId=e1&workflowId=w1&eventName=onClick", "filters:e1|w1|onClick"},
	}
	for _, c := range cases {
		svc := &elementEventWorkflowSvcStub{}
		r := kitSend(t, elementEventWorkflowDefaultKit("u1", svc), "GET", "/eew"+c.query, "")
		kitExpect(t, r, 200)
		if len(svc.calls) != 1 || svc.calls[0] != c.call {
			t.Errorf("query %q called %v, want %q", c.query, svc.calls, c.call)
		}
		if b := r.object(t); b["count"] != float64(2) || len(b["data"].([]any)) != 2 {
			t.Errorf("query %q body %v", c.query, b)
		}
	}
}

func TestElementEventWorkflowByPageChecksProjectAccess(t *testing.T) {
	svc := &elementEventWorkflowSvcStub{}
	projects := &elementEventWorkflowProjectStub{}
	app := elementEventWorkflowKit("u9", svc, &elementEventWorkflowPageStub{}, projects)
	kitExpect(t, kitSend(t, app, "GET", "/eew/page/pg7", ""), 200, `"count":2`)
	if projects.gotProject != "proj-1" || projects.gotUser != "u9" || svc.byPage != "pg7" {
		t.Fatalf("project=%q user=%q page=%q", projects.gotProject, projects.gotUser, svc.byPage)
	}

	cases := []struct {
		name     string
		pageErr  error
		projErr  error
		want     int
		contains string
	}{
		{"page missing", gorm.ErrRecordNotFound, nil, 404, "Page not found"},
		{"page internal", errInternal, nil, 500, "Failed to retrieve page"},
		{"project forbidden", nil, ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"project missing", nil, ErrProjectNotFound, 404, "Project not found"},
		{"project internal", nil, errInternal, 500, "Failed to verify project access"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &elementEventWorkflowSvcStub{}
			app := elementEventWorkflowKit("u9", svc, &elementEventWorkflowPageStub{err: tc.pageErr}, &elementEventWorkflowProjectStub{err: tc.projErr})
			kitExpect(t, kitSend(t, app, "GET", "/eew/page/pg7", ""), tc.want, tc.contains)
			if len(svc.calls) != 0 {
				t.Fatalf("workflows must not be fetched after a failed check, calls=%v", svc.calls)
			}
		})
	}
}

func TestElementEventWorkflowUpdateOnlyChangesEventName(t *testing.T) {
	svc := &elementEventWorkflowSvcStub{}
	r := kitSend(t, elementEventWorkflowDefaultKit("u1", svc), "PATCH", "/eew/l4", `{"eventName":"onHover","elementId":"spoofed","workflowId":"spoofed"}`)
	kitExpect(t, r, 200, `"eventName":"onHover"`)
	if svc.updatedID != "l4" || svc.updated == nil || svc.updated.EventName != "onHover" || svc.updated.ElementId != "e1" || svc.updated.WorkflowId != "w1" {
		t.Fatalf("id=%q updated=%+v", svc.updatedID, svc.updated)
	}
}

func TestElementEventWorkflowMutationErrorsAfterLookup(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		want     int
		contains string
	}{
		{"not found", gorm.ErrRecordNotFound, 404, "Element event workflow not found"},
		{"internal", errInternal, 500, "Failed to"},
	}
	for _, tc := range cases {
		t.Run("update "+tc.name, func(t *testing.T) {
			svc := &elementEventWorkflowFailingStub{updateErr: tc.err}
			kitExpect(t, kitSend(t, elementEventWorkflowDefaultKit("u1", svc), "PATCH", "/eew/l1", `{"eventName":"x"}`), tc.want, tc.contains)
		})
		t.Run("delete "+tc.name, func(t *testing.T) {
			svc := &elementEventWorkflowFailingStub{deleteErr: tc.err}
			kitExpect(t, kitSend(t, elementEventWorkflowDefaultKit("u1", svc), "DELETE", "/eew/l1", ""), tc.want, tc.contains)
		})
	}
}

func TestElementEventWorkflowDeleteForwardsIDs(t *testing.T) {
	svc := &elementEventWorkflowSvcStub{}
	app := elementEventWorkflowDefaultKit("u1", svc)
	kitExpect(t, kitSend(t, app, "DELETE", "/eew/l3", ""), 204)
	kitExpect(t, kitSend(t, app, "DELETE", "/eew/element/e3", ""), 200)
	kitExpect(t, kitSend(t, app, "DELETE", "/eew/workflow/w3", ""), 200)
	if svc.deletedID != "l3" || svc.delElement != "e3" || svc.delFlow != "w3" {
		t.Fatalf("deleted=%q element=%q workflow=%q", svc.deletedID, svc.delElement, svc.delFlow)
	}
}
