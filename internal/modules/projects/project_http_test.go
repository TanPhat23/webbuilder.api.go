package projects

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

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

type projectHandlerStub struct {
	ProjectServiceContract
	err error

	gotProject, gotUser string
	gotPublic           string
	sent                *models.Project
}

func (s *projectHandlerStub) ListByUser(_ context.Context, userID string) ([]models.Project, error) {
	s.gotUser = userID
	if s.err != nil {
		return nil, s.err
	}
	return []models.Project{{ID: "p1", Name: "Site", OwnerId: userID}}, nil
}

func (s *projectHandlerStub) GetWithAccess(_ context.Context, projectID, userID string) (*models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, Name: "Site"}, nil
}

func (s *projectHandlerStub) GetPublicByID(_ context.Context, projectID string) (*models.Project, error) {
	s.gotPublic = projectID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, Name: "Public site", Published: true}, nil
}

func (s *projectHandlerStub) GetPublicBySubdomain(_ context.Context, subdomain string) (*models.Project, error) {
	s.gotPublic = subdomain
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: "p-sub", Name: "Public site", Subdomain: &subdomain, Published: true}, nil
}

func (s *projectHandlerStub) GetPublicByDomain(_ context.Context, domain string) (*models.Project, error) {
	s.gotPublic = domain
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: "p-dom", Name: "Public site", CustomDomain: &domain, CustomDomainVerified: true, Published: true}, nil
}

func (s *projectHandlerStub) Publish(_ context.Context, projectID, userID, note string) (*models.PublishSnapshot, *models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, nil, s.err
	}
	return &models.PublishSnapshot{ID: "snap-1", ProjectId: projectID, Version: 1, Note: note}, &models.Project{ID: projectID, Published: true}, nil
}

func (s *projectHandlerStub) Unpublish(_ context.Context, projectID, userID string) (*models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, Published: false}, nil
}

func (s *projectHandlerStub) ListPublishSnapshots(_ context.Context, projectID, userID string) ([]models.PublishSnapshotSummary, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return []models.PublishSnapshotSummary{{ID: "snap-1", ProjectId: projectID, Version: 1, IsActive: true}}, nil
}

func (s *projectHandlerStub) RollbackPublishSnapshot(_ context.Context, projectID, userID, _ string) (*models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, Published: true}, nil
}

func (s *projectHandlerStub) UpdateDomain(_ context.Context, projectID, userID, domain string) (*models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, CustomDomain: &domain}, nil
}

func (s *projectHandlerStub) VerifyDomain(_ context.Context, projectID, userID string) (*models.Project, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, CustomDomainVerified: true}, nil
}

func (s *projectHandlerStub) ListPages(_ context.Context, projectID, userID string) ([]models.Page, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return []models.Page{{Id: "pg1", Name: "Home"}}, nil
}

func (s *projectHandlerStub) Delete(_ context.Context, projectID, userID string) error {
	s.gotProject, s.gotUser = projectID, userID
	return s.err
}

func (s *projectHandlerStub) Update(_ context.Context, projectID, userID string, p *models.Project) (*models.Project, error) {
	s.gotProject, s.gotUser, s.sent = projectID, userID, p
	if s.err != nil {
		return nil, s.err
	}
	return &models.Project{ID: projectID, Name: "updated"}, nil
}

func (s *projectHandlerStub) UpdateFieldsForUser(_ context.Context, projectID, userID string, updates map[string]any) (*models.Project, error) {
	return s.Update(context.Background(), projectID, userID, projectFromColumnUpdates(updates))
}

func (s *projectHandlerStub) TransferOwnership(_ context.Context, projectID, userID, _ string) error {
	s.gotProject, s.gotUser = projectID, userID
	return s.err
}

func (s *projectHandlerStub) CreateWithPage(_ context.Context, p *models.Project) (*models.Project, error) {
	s.sent = p
	if s.err != nil {
		return nil, s.err
	}
	created := *p
	if created.ID == "" {
		created.ID = "generated"
	}
	return &created, nil
}

func (s *projectHandlerStub) GetAccess(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
	s.gotProject, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return &models.ProjectAccess{UserId: userID, ProjectId: projectID, Role: models.RoleViewer, IsCollaborator: true}, nil
}

func projectHandlerApp(user string, svc *projectHandlerStub) *fiber.App {
	h := NewProjectHandler(svc)
	return newKitApp(user, func(app *fiber.App) {
		app.Get("/projects", h.ListByUser)
		app.Post("/projects", h.Create)
		app.Get("/public/projects/:projectid", h.GetPublicByID)
		app.Get("/projects/:projectid/pages", h.ListPages)
		app.Get("/projects/:projectid/access", h.GetAccess)
		app.Get("/projects/:projectid", h.GetByID)
		app.Patch("/projects/:projectid", h.Update)
		app.Delete("/projects/:projectid", h.Delete)
		app.Get("/noid", h.GetByID)
		app.Get("/noid/public", h.GetPublicByID)
		app.Get("/noid/pages", h.ListPages)
		app.Get("/noid/access", h.GetAccess)
		app.Patch("/noid", h.Update)
		app.Delete("/noid", h.Delete)
	})
}

func expectKitStatus(t *testing.T, r kitReply, want int, expect string) {
	t.Helper()
	if expect == "" {
		kitExpect(t, r, want)
		return
	}
	kitExpect(t, r, want, expect)
}

func TestProjectListHandlers(t *testing.T) {
	svc := &projectHandlerStub{}
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "GET", "/projects", ""), 200, "Site", "u1")
	if svc.gotUser != "u1" {
		t.Fatalf("user = %q", svc.gotUser)
	}
	kitExpect(t, kitSend(t, projectHandlerApp("", &projectHandlerStub{}), "GET", "/projects", ""), 401)
	kitExpect(t, kitSend(t, projectHandlerApp("u1", &projectHandlerStub{err: errInternal}), "GET", "/projects", ""), 500, "Failed to retrieve projects")
}

func TestProjectReadHandlerStatuses(t *testing.T) {
	cases := []struct {
		name, user, path string
		err              error
		want             int
		expect           string
	}{
		{"get ok", "u1", "/projects/p1", nil, 200, "Site"},
		{"get anonymous", "", "/projects/p1", nil, 401, ""},
		{"get missing id", "u1", "/noid", nil, 400, "projectid is required"},
		{"get stranger", "u1", "/projects/p1", ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"get missing", "u1", "/projects/p1", ErrProjectNotFound, 404, "Project not found"},
		{"get failure", "u1", "/projects/p1", errInternal, 500, "Failed to retrieve project"},
		{"public ok", "", "/public/projects/p1", nil, 200, "Public site"},
		{"public missing id", "", "/noid/public", nil, 400, "projectid is required"},
		{"public not found", "", "/public/projects/p1", gorm.ErrRecordNotFound, 404, "Project not found"},
		{"public failure", "", "/public/projects/p1", errInternal, 500, "Failed to retrieve project"},
		{"pages ok", "u1", "/projects/p1/pages", nil, 200, "Home"},
		{"pages anonymous", "", "/projects/p1/pages", nil, 401, ""},
		{"pages missing id", "u1", "/noid/pages", nil, 400, "projectid is required"},
		{"pages stranger", "u1", "/projects/p1/pages", ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"pages failure", "u1", "/projects/p1/pages", errInternal, 500, "Failed to retrieve project pages"},
		{"access ok", "u1", "/projects/p1/access", nil, 200, "viewer"},
		{"access anonymous", "", "/projects/p1/access", nil, 401, ""},
		{"access missing id", "u1", "/noid/access", nil, 400, "projectid is required"},
		{"access not found", "u1", "/projects/p1/access", fmt.Errorf("lookup: %w", ErrProjectNotFound), 404, "Project not found"},
		{"access failure", "u1", "/projects/p1/access", errInternal, 500, "Failed to check project access"},
	}
	for _, tc := range cases {
		svc := &projectHandlerStub{err: tc.err}
		r := kitSend(t, projectHandlerApp(tc.user, svc), "GET", tc.path, "")
		expectKitStatus(t, r, tc.want, tc.expect)
		assertReadCallTracked(t, tc.name, tc.user, tc.want, svc)
	}
}

func assertReadCallTracked(t *testing.T, name, user string, want int, svc *projectHandlerStub) {
	t.Helper()
	if want == 200 && user != "" {
		if svc.gotProject != "p1" || svc.gotUser != "u1" {
			t.Fatalf("%s: service got project=%q user=%q", name, svc.gotProject, svc.gotUser)
		}
	}
	if name == "public ok" && svc.gotPublic != "p1" {
		t.Fatalf("public id = %q", svc.gotPublic)
	}
}

func TestDeleteProject(t *testing.T) {
	svc := &projectHandlerStub{}
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "DELETE", "/projects/p1", ""), 204)
	if svc.gotProject != "p1" || svc.gotUser != "u1" {
		t.Fatalf("service got project=%q user=%q", svc.gotProject, svc.gotUser)
	}
	kitExpect(t, kitSend(t, projectHandlerApp("", &projectHandlerStub{}), "DELETE", "/projects/p1", ""), 401)
	kitExpect(t, kitSend(t, projectHandlerApp("u1", &projectHandlerStub{}), "DELETE", "/noid", ""), 400, "projectid is required")
	kitExpect(t, kitSend(t, projectHandlerApp("u1", &projectHandlerStub{err: ErrProjectUnauthorized}), "DELETE", "/projects/p1", ""), 403, "You do not have access to this project")
	kitExpect(t, kitSend(t, projectHandlerApp("u1", &projectHandlerStub{err: errInternal}), "DELETE", "/projects/p1", ""), 500, "Failed to delete project")
}

func TestUpdateProjectMapsEveryField(t *testing.T) {
	svc := &projectHandlerStub{}
	body := `{"name":"Renamed","description":"About","published":true,"subdomain":"mysite","styles":{"bg":"red"},"header":{"h":1}}`
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "PATCH", "/projects/p1", body), 200, "updated")
	p := svc.sent
	if svc.gotProject != "p1" || svc.gotUser != "u1" || p == nil {
		t.Fatalf("service got project=%q user=%q sent=%v", svc.gotProject, svc.gotUser, p)
	}
	assertUpdatedProjectScalars(t, p)
	assertUpdatedProjectJSON(t, p)
}

func assertUpdatedProjectScalars(t *testing.T, p *models.Project) {
	t.Helper()
	if p.Name != "Renamed" || !p.Published {
		t.Fatalf("scalar fields = %+v", p)
	}
	if p.Description == nil || *p.Description != "About" {
		t.Fatalf("description = %v", p.Description)
	}
	if p.Subdomain == nil || *p.Subdomain != "mysite" {
		t.Fatalf("subdomain = %v", p.Subdomain)
	}
}

func assertUpdatedProjectJSON(t *testing.T, p *models.Project) {
	t.Helper()
	if p.Styles == nil || string(*p.Styles) != `{"bg":"red"}` {
		t.Fatalf("styles = %v", p.Styles)
	}
	if p.Header == nil || string(*p.Header) != `{"h":1}` {
		t.Fatalf("header = %v", p.Header)
	}
}

func TestUpdateProjectPartialAndUnpublish(t *testing.T) {
	svc := &projectHandlerStub{}
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "PATCH", "/projects/p1", `{"published":false}`), 200)
	if svc.sent.Published || svc.sent.Name != "" {
		t.Fatalf("only published should be set: %+v", svc.sent)
	}
	if svc.sent.Description != nil || svc.sent.Subdomain != nil {
		t.Fatalf("description/subdomain must be nil: %+v", svc.sent)
	}
	if svc.sent.Styles != nil || svc.sent.Header != nil {
		t.Fatalf("styles/header must be nil: %+v", svc.sent)
	}
	// A non-object style value is kept as raw JSON.
	svc = &projectHandlerStub{}
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "PATCH", "/projects/p1", `{"styles":"dark","header":["a"]}`), 200)
	if string(*svc.sent.Styles) != `"dark"` || string(*svc.sent.Header) != `["a"]` {
		t.Fatalf("styles=%s header=%s", *svc.sent.Styles, *svc.sent.Header)
	}
}

func TestUpdateProjectRejections(t *testing.T) {
	cases := []struct {
		name, user, path, body string
		err                    error
		want                   int
		expect                 string
	}{
		{"anonymous", "", "/projects/p1", `{"name":"a"}`, nil, 401, ""},
		{"missing id", "u1", "/noid", `{"name":"a"}`, nil, 400, "projectid is required"},
		{"bad json", "u1", "/projects/p1", `{`, nil, 0, ""},
		{"empty name", "u1", "/projects/p1", `{"name":""}`, nil, 0, ""},
		{"short subdomain", "u1", "/projects/p1", `{"subdomain":"ab"}`, nil, 0, ""},
		{"nothing to update", "u1", "/projects/p1", `{}`, nil, 400, "No valid fields to update"},
		{"unknown fields only", "u1", "/projects/p1", `{"ownerId":"x"}`, nil, 400, "No valid fields to update"},
		{"stranger", "u1", "/projects/p1", `{"name":"a"}`, ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"missing project", "u1", "/projects/p1", `{"name":"a"}`, ErrProjectNotFound, 404, "Project not found"},
		{"failure", "u1", "/projects/p1", `{"name":"a"}`, errInternal, 500, "Failed to update project"},
	}
	for _, tc := range cases {
		svc := &projectHandlerStub{err: tc.err}
		r := kitSend(t, projectHandlerApp(tc.user, svc), "PATCH", tc.path, tc.body)
		expectKitStatus(t, r, tc.want, tc.expect)
		if tc.err == nil && svc.sent != nil {
			t.Fatalf("%s: service reached for a rejected request: %+v", tc.name, svc.sent)
		}
	}
}

func TestCreateProjectDefaults(t *testing.T) {
	svc := &projectHandlerStub{}
	r := kitSend(t, projectHandlerApp("u1", svc), "POST", "/projects", `{"name":"Blog"}`)
	kitExpect(t, r, 201, "Blog", "generated")
	p := svc.sent
	if p.OwnerId != "u1" || p.Name != "Blog" || p.Published {
		t.Fatalf("sent %+v", p)
	}
	if p.Header != nil || p.Styles == nil || string(*p.Styles) != "{}" {
		t.Fatalf("styles/header mismatch %+v", p)
	}
}

func TestCreateProjectForwardsEveryField(t *testing.T) {
	svc := &projectHandlerStub{}
	id := uuid.NewString()
	body := `{"id":"` + id + `","name":"Blog","description":"d","subdomain":"myblog","published":true,"styles":{"a":1},"header":{"b":2}}`
	r := kitSend(t, projectHandlerApp("u1", svc), "POST", "/projects", body)
	kitExpect(t, r, 201, id)
	assertCreatedProjectForwarded(t, svc.sent, id)
	var got models.Project
	r.decode(t, &got)
	if got.ID != id || got.OwnerId != "u1" {
		t.Fatalf("response %+v", got)
	}
}

func assertCreatedProjectForwarded(t *testing.T, p *models.Project, id string) {
	t.Helper()
	if p.ID != id || !p.Published {
		t.Fatalf("sent %+v", p)
	}
	if p.Description == nil || *p.Description != "d" {
		t.Fatalf("description mismatch %+v", p)
	}
	if p.Subdomain == nil || *p.Subdomain != "myblog" {
		t.Fatalf("subdomain mismatch %+v", p)
	}
	if p.Styles == nil || string(*p.Styles) != `{"a":1}` {
		t.Fatalf("styles mismatch %+v", p)
	}
	if p.Header == nil || string(*p.Header) != `{"b":2}` {
		t.Fatalf("header mismatch %+v", p)
	}
}

func TestCreateProjectRejections(t *testing.T) {
	for _, tc := range []struct {
		name, user, body string
		err              error
		want             int
		expect           string
	}{
		{"anonymous", "", `{"name":"a"}`, nil, 401, ""},
		{"bad json", "u1", `{`, nil, 0, ""},
		{"missing name", "u1", `{}`, nil, 0, ""},
		{"id not a uuid", "u1", `{"id":"x","name":"a"}`, nil, 0, ""},
		{"invalid leading hyphen subdomain", "u1", `{"name":"a","subdomain":"-mysite"}`, nil, 400, ""},
		{"reserved subdomain", "u1", `{"name":"a","subdomain":"www"}`, nil, 400, ""},
		{"taken subdomain", "u1", `{"name":"a","subdomain":"my-site"}`, ErrSubdomainTaken, 409, "already taken"},
		{"failure", "u1", `{"name":"a"}`, errInternal, 500, "Failed to create project"},
	} {
		svc := &projectHandlerStub{err: tc.err}
		r := kitSend(t, projectHandlerApp(tc.user, svc), "POST", "/projects", tc.body)
		expectKitStatus(t, r, tc.want, tc.expect)
		if tc.err == nil && svc.sent != nil {
			t.Fatalf("%s: project created for a rejected request", tc.name)
		}
	}
}

func TestSubdomainValidationClearAndPublicLookup(t *testing.T) {
	svc := &projectHandlerStub{}
	kitExpect(t, kitSend(t, projectHandlerApp("u1", svc), "PATCH", "/projects/p1", `{"subdomain":"Glaze-And-Crumb"}`), 200)
	if svc.sent.Subdomain == nil || *svc.sent.Subdomain != "glaze-and-crumb" {
		t.Fatalf("expected normalized hyphenated subdomain, got %v", svc.sent.Subdomain)
	}

	app := fiber.New()
	subHandler := NewProjectHandler(&projectHandlerStub{})
	app.Get("/projects/public/by-subdomain/:subdomain", subHandler.GetPublicBySubdomain)
	r := kitSend(t, app, "GET", "/projects/public/by-subdomain/glaze-and-crumb", "")
	kitExpect(t, r, 200, "p-sub", "glaze-and-crumb")

	notFoundHandler := NewProjectHandler(&projectHandlerStub{err: ErrProjectNotFound})
	appNotFound := fiber.New()
	appNotFound.Get("/projects/public/by-subdomain/:subdomain", notFoundHandler.GetPublicBySubdomain)
	expectKitStatus(t, kitSend(t, appNotFound, "GET", "/projects/public/by-subdomain/missing", ""), 404, "Project not found")
}

func TestHandleProjectErrorMapsAccessErrors(t *testing.T) {
	dbFailure := errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantError  string
	}{
		{"stranger", ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"wrapped stranger", fmt.Errorf("failed to verify project: %w", ErrProjectUnauthorized), 403, "You do not have access to this project"},
		{"missing", ErrProjectNotFound, 404, "Project not found"},
		{"no row", gorm.ErrRecordNotFound, 404, "Project not found"},
		{"database failure", dbFailure, 500, "Failed to retrieve project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", func(c fiber.Ctx) error { return respondProjectError(c, tc.err, "Failed to retrieve project") })
			res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			raw, _ := io.ReadAll(res.Body)
			if res.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", res.StatusCode, tc.wantStatus, raw)
			}
			var body struct{ Error, Message string }
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			if body.Error != tc.wantError {
				t.Errorf("error = %q, want %q", body.Error, tc.wantError)
			}
			if tc.wantStatus >= 500 && (body.Message != "" || strings.Contains(string(raw), "10.0.0.5")) {
				t.Errorf("a 5xx body must not expose the cause: %s", raw)
			}
		})
	}
}

func TestProjectAccessFiberError(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantCode    int
		wantMessage string
	}{
		{"stranger", ErrProjectUnauthorized, 403, "You do not have access to this project"},
		{"wrapped stranger", fmt.Errorf("verify: %w", ErrProjectUnauthorized), 403, "You do not have access to this project"},
		{"missing", ErrProjectNotFound, 404, "Project not found"},
		{"database failure", errInternal, 500, "Failed to load"},
		{"no row is not an access error here", gorm.ErrRecordNotFound, 500, "Failed to load"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := projectAccessFiberError(tc.err, "Failed to load")
			var fe *fiber.Error
			if !errors.As(err, &fe) {
				t.Fatalf("got %T, want *fiber.Error", err)
			}
			if fe.Code != tc.wantCode || fe.Message != tc.wantMessage {
				t.Fatalf("got %d %q, want %d %q", fe.Code, fe.Message, tc.wantCode, tc.wantMessage)
			}
		})
	}
}
