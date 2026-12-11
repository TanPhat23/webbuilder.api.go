package editor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

type pageHandlerStub struct {
	PageService
	err     error
	getErrs []error

	gotPageID, gotProjectID, gotUser string
	gotPublicProject, gotPublicPage  string
	created                          *models.Page
	updates                          map[string]any
	getCalls                         int
}

func (s *pageHandlerStub) DeleteForUser(_ context.Context, pageID, projectID, userID string) error {
	s.gotPageID, s.gotProjectID, s.gotUser = pageID, projectID, userID
	return s.err
}

func (s *pageHandlerStub) ListByProject(_ context.Context, projectID, userID string) ([]models.Page, error) {
	s.gotProjectID, s.gotUser = projectID, userID
	if s.err != nil {
		return nil, s.err
	}
	return []models.Page{{Id: "pg1", ProjectId: projectID, Name: "Home"}}, nil
}

func (s *pageHandlerStub) GetByID(_ context.Context, pageID string) (*models.Page, error) {
	s.gotPageID = pageID
	call := s.getCalls
	s.getCalls++
	if call < len(s.getErrs) && s.getErrs[call] != nil {
		return nil, s.getErrs[call]
	}
	if s.err != nil && len(s.getErrs) == 0 {
		return nil, s.err
	}
	return &models.Page{Id: pageID, Name: fmt.Sprintf("read-%d", call)}, nil
}

func (s *pageHandlerStub) GetPublicByID(_ context.Context, projectID, pageID string) (*models.Page, error) {
	s.gotPublicProject, s.gotPublicPage = projectID, pageID
	if s.err != nil {
		return nil, s.err
	}
	return &models.Page{Id: pageID, ProjectId: projectID, Name: "Public"}, nil
}

func (s *pageHandlerStub) CreateForUser(_ context.Context, page *models.Page, userID string) (*models.Page, error) {
	s.created, s.gotUser = page, userID
	if s.err != nil {
		return nil, s.err
	}
	return page, nil
}

func (s *pageHandlerStub) GetByIDForUser(_ context.Context, projectID, pageID, userID string) (*models.Page, error) {
	s.gotProjectID, s.gotUser = projectID, userID
	return s.GetByID(context.Background(), pageID)
}

func (s *pageHandlerStub) UpdateFields(_ context.Context, pageID string, updates map[string]any) error {
	s.gotPageID, s.updates = pageID, updates
	return s.err
}

func (s *pageHandlerStub) UpdateFieldsForUser(_ context.Context, projectID, pageID, userID string, updates map[string]any) error {
	s.gotProjectID, s.gotUser = projectID, userID
	return s.UpdateFields(context.Background(), pageID, updates)
}

func pageHandlerApp(user string, svc PageService) *fiber.App {
	h := NewPageHandler(svc)
	return newKitApp(user, func(app *fiber.App) {
		app.Get("/projects/:projectid/pages", h.ListByProject)
		app.Get("/public/projects/:projectid/pages", h.ListPublic)
		app.Get("/public/projects/:projectid/pages/:pageid", h.GetPublicByID)
		app.Post("/projects/:projectid/pages", h.Create)
		app.Get("/projects/:projectid/pages/:pageid", h.GetByID)
		app.Patch("/projects/:projectid/pages/:pageid", h.Update)
		app.Delete("/projects/:projectid/pages/:pageid", h.Delete)
		app.Get("/nopage/:projectid", h.GetByID)
		app.Patch("/nopage/:projectid", h.Update)
		app.Delete("/nopage/:projectid", h.Delete)
		app.Get("/nopage/public/:projectid", h.GetPublicByID)
		app.Get("/noproject", h.ListByProject)
		app.Post("/noproject", h.Create)
	})
}

func TestDeletePage(t *testing.T) {
	svc := &pageHandlerStub{}
	kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "DELETE", "/projects/p1/pages/pg1", ""), 204)
	if svc.gotPageID != "pg1" || svc.gotProjectID != "p1" || svc.gotUser != "u1" {
		t.Fatalf("service got page=%q project=%q user=%q", svc.gotPageID, svc.gotProjectID, svc.gotUser)
	}
	kitExpect(t, kitSend(t, pageHandlerApp("", &pageHandlerStub{}), "DELETE", "/projects/p1/pages/pg1", ""), 401)
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "DELETE", "/nopage/p1", ""), 400, "pageid is required")
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: gorm.ErrRecordNotFound}), "DELETE", "/projects/p1/pages/pg1", ""), 404, "Page not found or not owned by user")
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: errInternal}), "DELETE", "/projects/p1/pages/pg1", ""), 500, "Failed to delete page")
}

func TestGetPagesByProject(t *testing.T) {
	t.Run("private read passes the signed-in user", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "GET", "/projects/p1/pages", ""), 200, "Home", "p1")
		if svc.gotProjectID != "p1" || svc.gotUser != "u1" {
			t.Fatalf("service got project=%q user=%q", svc.gotProjectID, svc.gotUser)
		}
	})
	t.Run("private read without a user passes an empty user", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("", svc), "GET", "/projects/p1/pages", ""), 200)
		if svc.gotUser != "" {
			t.Fatalf("user = %q", svc.gotUser)
		}
	})
	t.Run("public read never passes the user", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "GET", "/public/projects/p1/pages", ""), 200, "Home")
		if svc.gotProjectID != "p1" || svc.gotUser != "" {
			t.Fatalf("service got project=%q user=%q", svc.gotProjectID, svc.gotUser)
		}
	})
	t.Run("missing project id", func(t *testing.T) {
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "GET", "/noproject", ""), 400, "projectid is required")
	})
	t.Run("not found", func(t *testing.T) {
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: gorm.ErrRecordNotFound}), "GET", "/projects/p1/pages", ""), 404, "Project not found")
	})
	t.Run("failure", func(t *testing.T) {
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: errInternal}), "GET", "/projects/p1/pages", ""), 500, "Failed to retrieve pages")
	})
}

func TestGetPageByID(t *testing.T) {
	svc := &pageHandlerStub{}
	kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "GET", "/projects/p1/pages/pg1", ""), 200, `"id":"pg1"`)
	if svc.gotPageID != "pg1" {
		t.Fatalf("page id = %q", svc.gotPageID)
	}
	kitExpect(t, kitSend(t, pageHandlerApp("", &pageHandlerStub{}), "GET", "/projects/p1/pages/pg1", ""), 401)
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "GET", "/nopage/p1", ""), 400, "pageid is required")
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: gorm.ErrRecordNotFound}), "GET", "/projects/p1/pages/pg1", ""), 404, "Page not found")
	kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: errInternal}), "GET", "/projects/p1/pages/pg1", ""), 500, "Failed to retrieve page")
}

func TestGetPublicPageByID(t *testing.T) {
	svc := &pageHandlerStub{}
	kitExpect(t, kitSend(t, pageHandlerApp("", svc), "GET", "/public/projects/p1/pages/pg1", ""), 200, "Public", "p1")
	if svc.gotPublicProject != "p1" || svc.gotPublicPage != "pg1" {
		t.Fatalf("service got project=%q page=%q", svc.gotPublicProject, svc.gotPublicPage)
	}
	kitExpect(t, kitSend(t, pageHandlerApp("", &pageHandlerStub{}), "GET", "/nopage/public/p1", ""), 400, "pageid is required")
	kitExpect(t, kitSend(t, pageHandlerApp("", &pageHandlerStub{err: gorm.ErrRecordNotFound}), "GET", "/public/projects/p1/pages/pg1", ""), 404, "Page not found")
	kitExpect(t, kitSend(t, pageHandlerApp("", &pageHandlerStub{err: errInternal}), "GET", "/public/projects/p1/pages/pg1", ""), 500, "Failed to retrieve page")
}

func TestCreatePage(t *testing.T) {
	t.Run("generates an id and persists the request", func(t *testing.T) {
		svc := &pageHandlerStub{}
		r := kitSend(t, pageHandlerApp("u1", svc), "POST", "/projects/p1/pages", `{"name":"About","type":"page","styles":{"color":"red"}}`)
		kitExpect(t, r, 201, "About")
		p := svc.created
		if p == nil || p.Name != "About" || p.Type != "page" || p.ProjectId != "p1" || svc.gotUser != "u1" {
			t.Fatalf("created %+v by %q", p, svc.gotUser)
		}
		if _, err := uuid.Parse(p.Id); err != nil {
			t.Fatalf("generated id %q is not a uuid", p.Id)
		}
		if string(p.Styles) != `{"color":"red"}` {
			t.Fatalf("styles = %s", p.Styles)
		}
		if p.CreatedAt.IsZero() || !p.CreatedAt.Equal(p.UpdatedAt) {
			t.Fatalf("audit timestamps not set: %v %v", p.CreatedAt, p.UpdatedAt)
		}
		var body models.Page
		r.decode(t, &body)
		if body.Id != p.Id {
			t.Fatalf("response id %q != persisted %q", body.Id, p.Id)
		}
	})
	t.Run("keeps a client chosen id", func(t *testing.T) {
		svc := &pageHandlerStub{}
		id := uuid.NewString()
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "POST", "/projects/p1/pages", `{"id":"`+id+`","name":"About","type":"page"}`), 201, id)
		if svc.created.Id != id {
			t.Fatalf("id = %q, want %q", svc.created.Id, id)
		}
	})
	rejected := []struct {
		name, user, path, body string
		want                   int
		expect                 string
	}{
		{"anonymous", "", "/projects/p1/pages", `{"name":"a","type":"page"}`, 401, ""},
		{"missing project", "u1", "/noproject", `{"name":"a","type":"page"}`, 400, "projectid is required"},
		{"bad json", "u1", "/projects/p1/pages", `{`, 0, ""},
		{"missing name", "u1", "/projects/p1/pages", `{"type":"page"}`, 0, ""},
		{"missing type", "u1", "/projects/p1/pages", `{"name":"a"}`, 0, ""},
		{"id not a uuid", "u1", "/projects/p1/pages", `{"id":"nope","name":"a","type":"page"}`, 0, ""},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			svc := &pageHandlerStub{}
			r := kitSend(t, pageHandlerApp(tc.user, svc), "POST", tc.path, tc.body)
			if tc.expect == "" {
				kitExpect(t, r, tc.want)
			} else {
				kitExpect(t, r, tc.want, tc.expect)
			}
			if svc.created != nil {
				t.Fatal("page was created")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		err    error
		want   int
		expect string
	}{
		{"forbidden", ErrProjectUnauthorized, 403, "You cannot add pages to this project"},
		{"duplicate name", fmt.Errorf("insert: %w", ErrPageNameTaken), 409, "A page with this name already exists in the project"},
		{"failure", errInternal, 500, "Failed to create page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{err: tc.err}), "POST", "/projects/p1/pages", `{"name":"a","type":"page"}`), tc.want, tc.expect)
		})
	}
}

func TestUpdatePage(t *testing.T) {
	t.Run("updates only the supplied fields and returns the re-read page", func(t *testing.T) {
		svc := &pageHandlerStub{}
		r := kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"name":"New","type":"landing","styles":{"a":1}}`)
		kitExpect(t, r, 200, `"id":"pg1"`, "read-0")
		want := map[string]any{"Name": "New", "Type": "landing", "Styles": json.RawMessage(`{"a":1}`)}
		if !reflect.DeepEqual(svc.updates, want) {
			t.Fatalf("updates = %#v, want %#v", svc.updates, want)
		}
	})
	t.Run("a single field", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"name":"Only"}`), 200)
		if want := map[string]any{"Name": "Only"}; !reflect.DeepEqual(svc.updates, want) {
			t.Fatalf("updates = %#v, want %#v", svc.updates, want)
		}
	})
	t.Run("ignores fields outside the allowlist", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"id":"other","projectId":"x"}`), 400, "No valid fields to update")
		if svc.updates != nil {
			t.Fatalf("service updated %v", svc.updates)
		}
	})
	t.Run("missing page id", func(t *testing.T) {
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "PATCH", "/nopage/p1", `{"name":"a"}`), 400, "pageid is required")
	})
	t.Run("page missing", func(t *testing.T) {
		svc := &pageHandlerUpdateFails{updateErr: gorm.ErrRecordNotFound}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"name":"a"}`), 404, "Page not found")
	})
	t.Run("invalid dynamic slug on static page returns 400", func(t *testing.T) {
		svc := &pageHandlerUpdateFails{updateErr: ErrInvalidPageSlug}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"slug":"blog/:slug"}`), 400, "dynamic")
	})
	t.Run("update failure", func(t *testing.T) {
		svc := &pageHandlerUpdateFails{updateErr: errInternal}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"name":"a"}`), 500, "Failed to update page")
	})
	for _, body := range []string{`{`, `{"name":""}`, `{"type":""}`} {
		t.Run("invalid body "+body, func(t *testing.T) {
			svc := &pageHandlerStub{}
			kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", body), 0)
			if svc.updates != nil {
				t.Fatal("invalid body was applied")
			}
		})
	}
}

type pageHandlerUpdateFails struct {
	pageHandlerStub
	updateErr error
}

func (s *pageHandlerUpdateFails) UpdateFields(ctx context.Context, id string, u map[string]any) error {
	_ = s.pageHandlerStub.UpdateFields(ctx, id, u)
	return s.updateErr
}

func (s *pageHandlerUpdateFails) UpdateFieldsForUser(ctx context.Context, projectID, id, userID string, u map[string]any) error {
	_ = s.pageHandlerStub.UpdateFieldsForUser(ctx, projectID, id, userID, u)
	return s.updateErr
}

func TestUpdatePageServiceFailures(t *testing.T) {
	app := func(svc PageService) *fiber.App {
		h := NewPageHandler(svc)
		return newKitApp("u1", func(a *fiber.App) { a.Patch("/projects/:projectid/pages/:pageid", h.Update) })
	}
	kitExpect(t, kitSend(t, app(&pageHandlerUpdateFails{updateErr: gorm.ErrRecordNotFound}), "PATCH", "/projects/p1/pages/pg1", `{"name":"a"}`), 404, "Page not found")
	kitExpect(t, kitSend(t, app(&pageHandlerUpdateFails{updateErr: errInternal}), "PATCH", "/projects/p1/pages/pg1", `{"name":"a"}`), 500, "Failed to update page")
	reread := &pageHandlerStub{getErrs: []error{errInternal}}
	kitExpect(t, kitSend(t, app(reread), "PATCH", "/projects/p1/pages/pg1", `{"name":"a"}`), 500, "Failed to fetch updated page")
	if reread.updates == nil {
		t.Fatal("update was not applied before the re-read failed")
	}
}

func TestPageCodePreamble(t *testing.T) {
	const preamble = `{"version":1,"imports":"","top":"","body":"const n = 1;","compiledJs":"return function useCompiledPageBindings() { return {}; };"}`
	t.Run("create stores a valid preamble", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "POST", "/projects/p1/pages", `{"name":"About","type":"page","codePreamble":`+preamble+`}`), 201)
		if got := string(svc.created.CodePreamble); got != preamble {
			t.Fatalf("CodePreamble = %s, want %s", got, preamble)
		}
	})
	t.Run("create with null stores nothing", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "POST", "/projects/p1/pages", `{"name":"About","type":"page","codePreamble":null}`), 201)
		if svc.created.CodePreamble != nil {
			t.Fatalf("CodePreamble = %s, want nil", svc.created.CodePreamble)
		}
	})
	t.Run("update stores a valid preamble", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"codePreamble":`+preamble+`}`), 200)
		want := map[string]any{"CodePreamble": json.RawMessage(preamble)}
		if !reflect.DeepEqual(svc.updates, want) {
			t.Fatalf("updates = %#v, want %#v", svc.updates, want)
		}
	})
	t.Run("update with null clears the column", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"codePreamble":null}`), 200)
		value, ok := svc.updates["CodePreamble"]
		if !ok || value != nil || len(svc.updates) != 1 {
			t.Fatalf("updates = %#v, want CodePreamble: nil", svc.updates)
		}
	})
	for _, body := range []string{
		`{"codePreamble":[]}`,
		`{"codePreamble":"code"}`,
		`{"codePreamble":{"imports":"","top":"","body":"","extra":1}}`,
		`{"codePreamble":{"imports":"","top":"","body":"","compiledJs":"` + strings.Repeat("x", 250_000) + `"}}`,
	} {
		t.Run("rejects "+body[:min(len(body), 60)], func(t *testing.T) {
			created := &pageHandlerStub{}
			kitExpect(t, kitSend(t, pageHandlerApp("u1", created), "POST", "/projects/p1/pages", `{"name":"a","type":"page",`+body[1:]), 400, "codePreamble")
			if created.created != nil {
				t.Fatal("page was created")
			}
			updated := &pageHandlerStub{}
			kitExpect(t, kitSend(t, pageHandlerApp("u1", updated), "PATCH", "/projects/p1/pages/pg1", body), 400, "codePreamble")
			if updated.updates != nil {
				t.Fatalf("service updated %v", updated.updates)
			}
		})
	}
}

func TestPageAllowedRolesAndRequireAuth(t *testing.T) {
	t.Run("create normalizes allowedRoles and enables requireAuth automatically", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "POST", "/projects/p1/pages", `{"name":"VIP","type":"page","allowedRoles":[" VIP ","admin","vip"]}`), 201)
		if !svc.created.RequireAuth {
			t.Fatal("expected RequireAuth=true when allowedRoles is non-empty")
		}
		if !reflect.DeepEqual(svc.created.AllowedRoles, models.StringSlice{"vip", "admin"}) {
			t.Fatalf("AllowedRoles = %#v, want [vip admin]", svc.created.AllowedRoles)
		}
	})

	t.Run("update normalizes allowedRoles, clears roles when requireAuth disabled, and rejects invalid roles", func(t *testing.T) {
		svc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", svc), "PATCH", "/projects/p1/pages/pg1", `{"allowedRoles":["Editor"]}`), 200)
		if reqAuth, ok := svc.updates["RequireAuth"].(bool); !ok || !reqAuth {
			t.Fatalf("expected RequireAuth=true in updates, got %#v", svc.updates)
		}
		disableSvc := &pageHandlerStub{}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", disableSvc), "PATCH", "/projects/p1/pages/pg1", `{"requireAuth":false}`), 200)
		if roles, ok := disableSvc.updates["AllowedRoles"].(models.StringSlice); !ok || len(roles) != 0 {
			t.Fatalf("expected AllowedRoles cleared when requireAuth=false, got %#v", disableSvc.updates)
		}
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "POST", "/projects/p1/pages", `{"name":"Bad","type":"page","allowedRoles":["bad role!"]}`), 400)
		kitExpect(t, kitSend(t, pageHandlerApp("u1", &pageHandlerStub{}), "PATCH", "/projects/p1/pages/pg1", `{"allowedRoles":["bad role!"]}`), 400)
	})

	t.Run("public page reads redact codePreamble and logic on protected pages without internal secret", func(t *testing.T) {
		t.Setenv("SITE_AUTH_INTERNAL_SECRET", "internal-ssr-secret")
		protectedPage := &models.Page{
			Id:           "pg-vip",
			ProjectId:    "p1",
			Name:         "VIP",
			RequireAuth:  true,
			AllowedRoles: models.StringSlice{"vip"},
			CodePreamble: json.RawMessage(`{"imports":"","top":"","body":"secretCode()","compiledJs":"secretCode()"}`),
			Logic:        json.RawMessage(`{"variables":{"apiKey":"secret"}}`),
		}
		app := newKitApp("", func(app *fiber.App) {
			h := NewPageHandler(&protectedPageStub{page: protectedPage})
			app.Get("/public/projects/:projectid/pages", h.ListPublic)
			app.Get("/public/projects/:projectid/pages/:pageid", h.GetPublicByID)
		})

		pubList := kitSend(t, app, "GET", "/public/projects/p1/pages", "")
		kitExpect(t, pubList, 200)
		var pagesOut []models.Page
		pubList.decode(t, &pagesOut)
		isJSONBlank := func(raw json.RawMessage) bool {
			return len(raw) == 0 || string(raw) == "null"
		}
		if len(pagesOut) != 1 || !isJSONBlank(pagesOut[0].CodePreamble) || !isJSONBlank(pagesOut[0].Logic) || !pagesOut[0].RequireAuth {
			t.Fatalf("expected redacted CodePreamble/Logic for external caller, got %+v", pagesOut)
		}

		pubOne := kitSend(t, app, "GET", "/public/projects/p1/pages/pg-vip", "")
		kitExpect(t, pubOne, 200)
		var pageOut models.Page
		pubOne.decode(t, &pageOut)
		if !isJSONBlank(pageOut.CodePreamble) || !isJSONBlank(pageOut.Logic) {
			t.Fatalf("expected redacted CodePreamble/Logic on GetPublicByID, got %+v", pageOut)
		}

		req := httptest.NewRequest(http.MethodGet, "/public/projects/p1/pages", nil)
		req.Header.Set("X-Site-Internal-Secret", "internal-ssr-secret")
		ssrResp, err := app.Test(req)
		if err != nil || ssrResp.StatusCode != http.StatusOK {
			t.Fatalf("GET with internal secret failed: code=%d err=%v", ssrResp.StatusCode, err)
		}
		defer ssrResp.Body.Close()
		var ssrPages []models.Page
		if err := json.NewDecoder(ssrResp.Body).Decode(&ssrPages); err != nil {
			t.Fatal(err)
		}
		if len(ssrPages) != 1 || ssrPages[0].CodePreamble == nil || ssrPages[0].Logic == nil {
			t.Fatalf("expected internal SSR to retain CodePreamble/Logic, got %+v", ssrPages)
		}
	})
}

type protectedPageStub struct {
	PageService
	page *models.Page
}

func (s *protectedPageStub) ListByProject(_ context.Context, _, _ string) ([]models.Page, error) {
	copyPage := *s.page
	return []models.Page{copyPage}, nil
}

func (s *protectedPageStub) GetPublicByID(_ context.Context, _, _ string) (*models.Page, error) {
	copyPage := *s.page
	return &copyPage, nil
}

func TestValidateCodePreamble(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	for _, raw := range []string{
		``,
		`null`,
		` null `,
		`{"imports":"","top":"","body":""}`,
		`{"version":1,"imports":"import { useState } from \"react\";","top":"","body":"const [n] = useState(0);","compiledJs":"return function useCompiledPageBindings() { return {}; };"}`,
		`{"imports":"` + long(50_000) + `","top":"","body":"","compiledJs":"` + long(150_000) + `"}`,
		`{"imports":"` + strings.Repeat("é", 50_000) + `","top":"","body":""}`,
		`{"imports":"","top":"","body":"","program":{"version":1,"queries":[]}}`,
		`{"imports":"","top":"","body":"","program":null}`,
	} {
		if err := validateCodePreamble(json.RawMessage(raw)); err != nil {
			t.Errorf("validateCodePreamble(%.60q) = %v, want nil", raw, err)
		}
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"array", `[]`, "must be a JSON object"},
		{"string", `"code"`, "must be a JSON object"},
		{"number", `1`, "must be a JSON object"},
		{"unknown key", `{"imports":"","top":"","body":"","script":"x"}`, `unknown key "script"`},
		{"missing body", `{"imports":"","top":""}`, "codePreamble.body is required"},
		{"imports not a string", `{"imports":1,"top":"","body":""}`, "codePreamble.imports must be a string"},
		{"top null", `{"imports":"","top":null,"body":""}`, "codePreamble.top must be a string"},
		{"version not a number", `{"version":"1","imports":"","top":"","body":""}`, "codePreamble.version must be a number"},
		{"compiledJs not a string", `{"imports":"","top":"","body":"","compiledJs":{}}`, "codePreamble.compiledJs must be a string"},
		{"part too long", `{"imports":"","top":"` + long(50_001) + `","body":""}`, "codePreamble.top must be 50000 characters or fewer"},
		{"astral part too long", `{"imports":"","top":"","body":"` + strings.Repeat("😀", 25_001) + `"}`, "codePreamble.body must be 50000 characters or fewer"},
		{"compiledJs too long", `{"imports":"","top":"","body":"","compiledJs":"` + long(150_001) + `"}`, "codePreamble.compiledJs must be 150000 characters or fewer"},
		{"program not an object", `{"imports":"","top":"","body":"","program":[1]}`, "codePreamble.program must be an object"},
		{"program too large", `{"imports":"","top":"","body":"","program":{"x":"` + long(100_000) + `"}}`, "codePreamble.program must be 100000 bytes or fewer"},
		{"payload too large", `{"imports":"","top":"","body":"","compiledJs":"` + long(250_000) + `"}`, "codePreamble must be 250000 bytes or fewer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCodePreamble(json.RawMessage(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateCodePreamble = %v, want error containing %q", err, tc.want)
			}
		})
	}
}
