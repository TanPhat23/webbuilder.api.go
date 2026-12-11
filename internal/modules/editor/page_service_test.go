package editor

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

type visibleProjectCase struct {
	name       string
	userID     string
	access     func(context.Context, string, string) (*models.Project, error)
	public     func(context.Context, string) (*models.Project, error)
	wantErr    error
	wantAccess bool
	wantPublic bool
}

func runVisibleProjectCases(t *testing.T, tests []visibleProjectCase) {
	t.Helper()
	ctx := context.Background()
	for _, tc := range tests {
		repo := &fkProjectRepo{OnGetWithAccess: tc.access, OnGetPublicByID: tc.public}
		err := ensureProjectVisible(ctx, repo, "p1", tc.userID)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
		}
		if tc.wantErr == nil && err != nil {
			t.Fatalf("%s: unexpected err = %v", tc.name, err)
		}
		if repo.Called("GetWithAccess") != tc.wantAccess {
			t.Fatalf("%s: access called = %v, want %v", tc.name, repo.Called("GetWithAccess"), tc.wantAccess)
		}
		if repo.Called("GetPublicByID") != tc.wantPublic {
			t.Fatalf("%s: public called = %v, want %v", tc.name, repo.Called("GetPublicByID"), tc.wantPublic)
		}
	}
}

func TestEnsureProjectVisibleMembersAndErrors(t *testing.T) {
	project := &models.Project{ID: "p1"}
	runVisibleProjectCases(t, []visibleProjectCase{
		{
			name:       "member passes without public lookup",
			userID:     "u1",
			access:     func(context.Context, string, string) (*models.Project, error) { return project, nil },
			wantAccess: true,
		},
		{
			name:   "not found falls back to published project",
			userID: "u1",
			access: func(context.Context, string, string) (*models.Project, error) {
				return nil, ErrProjectNotFound
			},
			public:     func(context.Context, string) (*models.Project, error) { return project, nil },
			wantAccess: true, wantPublic: true,
		},
		{
			name:   "unauthorized and unpublished hides project",
			userID: "u1",
			access: func(context.Context, string, string) (*models.Project, error) {
				return nil, ErrProjectUnauthorized
			},
			public:     func(context.Context, string) (*models.Project, error) { return nil, nil },
			wantErr:    ErrProjectNotFound,
			wantAccess: true, wantPublic: true,
		},
		{
			name:       "nil project without error falls back to public",
			userID:     "u1",
			access:     func(context.Context, string, string) (*models.Project, error) { return nil, nil },
			public:     func(context.Context, string) (*models.Project, error) { return project, nil },
			wantAccess: true, wantPublic: true,
		},
		{
			name:       "unexpected access error is returned and public is not consulted",
			userID:     "u1",
			access:     func(context.Context, string, string) (*models.Project, error) { return nil, errBoom },
			wantErr:    errBoom,
			wantAccess: true,
		},
	})
}

func TestEnsureProjectVisibleAnonymous(t *testing.T) {
	project := &models.Project{ID: "p1"}
	runVisibleProjectCases(t, []visibleProjectCase{
		{
			name:       "anonymous user skips access check for published project",
			public:     func(context.Context, string) (*models.Project, error) { return project, nil },
			wantPublic: true,
		},
		{
			name:       "anonymous user cannot see unpublished project",
			public:     func(context.Context, string) (*models.Project, error) { return nil, nil },
			wantErr:    ErrProjectNotFound,
			wantPublic: true,
		},
		{
			name:       "public lookup error is returned",
			public:     func(context.Context, string) (*models.Project, error) { return nil, errBoom },
			wantErr:    errBoom,
			wantPublic: true,
		},
	})
}

func newPageSvc(pages *fkPageRepo, projects *fkProjectRepo) *pageService {
	return NewPageService(pages, projects).(*pageService)
}

func publishedProject() *fkProjectRepo {
	return &fkProjectRepo{
		OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
			return nil, ErrProjectNotFound
		},
		OnGetPublicByID: func(_ context.Context, id string) (*models.Project, error) {
			return &models.Project{ID: id, Published: true}, nil
		},
	}
}

func TestPageServiceGetPagesByProjectID(t *testing.T) {
	ctx := context.Background()
	all := []models.Page{
		{Id: "a", Type: "page"},
		{Id: "b", Type: models.PageTypeComponent, Name: "Navbar", CodePreamble: json.RawMessage(`{"version":1,"imports":"import x","top":"const secret = 1;","body":"b","compiledJs":"return 1;"}`)},
		{Id: "c", Type: "page"},
		{Id: "d", Type: models.PageTypeComponent, CodePreamble: json.RawMessage(`{"imports":"","top":"","body":""}`)},
	}
	pages := func() *fkPageRepo {
		return &fkPageRepo{OnListByProject: func(context.Context, string) ([]models.Page, error) { return all, nil }}
	}

	t.Run("requires projectId", func(t *testing.T) {
		_, err := newPageSvc(pages(), &fkProjectRepo{}).ListByProject(ctx, "", "u")
		wantErr(t, err, "projectId is required")
	})
	t.Run("anonymous callers get routable pages and only the compiled code of component pages", func(t *testing.T) {
		got, err := newPageSvc(pages(), publishedProject()).ListByProject(ctx, "p1", "")
		wantNoErr(t, err)
		if len(got) != 3 || got[0].Id != "a" || got[1].Id != "b" || got[2].Id != "c" {
			t.Fatalf("got %+v", got)
		}
		component := got[1]
		if component.Type != models.PageTypeComponent || component.Name != "" {
			t.Fatalf("component page = %+v", component)
		}
		var code map[string]any
		if err := json.Unmarshal(component.CodePreamble, &code); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"version": float64(1), "imports": "", "top": "", "body": "", "compiledJs": "return 1;"}
		if !reflect.DeepEqual(code, want) {
			t.Fatalf("codePreamble = %v", code)
		}
	})
	t.Run("signed-in members also get component pages", func(t *testing.T) {
		projects := &fkProjectRepo{OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
			return &models.Project{ID: "p1"}, nil
		}}
		got, err := newPageSvc(pages(), projects).ListByProject(ctx, "p1", "u1")
		wantNoErr(t, err)
		if len(got) != 4 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("signed-in non-collaborators get the same reduced component pages as anonymous callers", func(t *testing.T) {
		got, err := newPageSvc(pages(), publishedProject()).ListByProject(ctx, "p1", "stranger")
		wantNoErr(t, err)
		if len(got) != 3 || got[0].Id != "a" || got[1].Id != "b" || got[2].Id != "c" {
			t.Fatalf("got %+v", got)
		}
		var code map[string]any
		if err := json.Unmarshal(got[1].CodePreamble, &code); err != nil {
			t.Fatal(err)
		}
		if code["top"] != "" || code["body"] != "" || code["imports"] != "" || code["compiledJs"] != "return 1;" {
			t.Fatalf("non-member received component source: %v", code)
		}
	})
	t.Run("unpublished project is hidden", func(t *testing.T) {
		projects := &fkProjectRepo{OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return nil, nil }}
		pr := pages()
		_, err := newPageSvc(pr, projects).ListByProject(ctx, "p1", "")
		if !errors.Is(err, ErrProjectNotFound) {
			t.Fatalf("err = %v", err)
		}
		if len(pr.Calls) != 0 {
			t.Fatal("pages read for hidden project")
		}
	})
	t.Run("repository error is returned", func(t *testing.T) {
		pr := &fkPageRepo{OnListByProject: func(context.Context, string) ([]models.Page, error) { return nil, errBoom }}
		_, err := newPageSvc(pr, publishedProject()).ListByProject(ctx, "p1", "")
		if !errors.Is(err, errBoom) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPageServiceGetPageByID(t *testing.T) {
	ctx := context.Background()
	var gotProject string
	pr := &fkPageRepo{OnGetByID: func(_ context.Context, id, project string) (*models.Page, error) {
		gotProject = project
		return &models.Page{Id: id}, nil
	}}
	svc := newPageSvc(pr, nil)
	_, err := svc.GetByID(ctx, "")
	wantErr(t, err, "pageId is required")
	p, err := svc.GetByID(ctx, "pg")
	wantNoErr(t, err)
	if p.Id != "pg" || gotProject != "" {
		t.Fatalf("page %+v project filter %q", p, gotProject)
	}
}

func TestPageServiceGetPublicPageByID(t *testing.T) {
	ctx := context.Background()
	pubProject := func(p *models.Project, err error) *fkProjectRepo {
		return &fkProjectRepo{OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return p, err }}
	}
	pageRepo := func(p *models.Page, err error) *fkPageRepo {
		return &fkPageRepo{OnGetByID: func(context.Context, string, string) (*models.Page, error) { return p, err }}
	}
	tests := []struct {
		name     string
		projects *fkProjectRepo
		pages    *fkPageRepo
		project  string
		page     string
		want     error
		wantMsg  string
	}{
		{"missing ids", pubProject(nil, nil), pageRepo(nil, nil), "", "pg", nil, "projectId and pageId are required"},
		{"missing page id", pubProject(nil, nil), pageRepo(nil, nil), "p", "", nil, "projectId and pageId are required"},
		{"project lookup error", pubProject(nil, errBoom), pageRepo(nil, nil), "p", "pg", errBoom, ""},
		{"unpublished project", pubProject(nil, nil), pageRepo(nil, nil), "p", "pg", ErrProjectNotFound, ""},
		{"page lookup error", pubProject(&models.Project{}, nil), pageRepo(nil, errBoom), "p", "pg", errBoom, ""},
		{"missing page", pubProject(&models.Project{}, nil), pageRepo(nil, nil), "p", "pg", ErrPageNotFound, ""},
		{"component pages are not public", pubProject(&models.Project{}, nil), pageRepo(&models.Page{Id: "pg", Type: models.PageTypeComponent}, nil), "p", "pg", ErrPageNotFound, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newPageSvc(tc.pages, tc.projects).GetPublicByID(ctx, tc.project, tc.page)
			if got != nil {
				t.Fatalf("got page %+v", got)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.wantMsg != "" {
				wantErr(t, err, tc.wantMsg)
			}
		})
	}

	t.Run("routable page of a published project", func(t *testing.T) {
		var gotProject string
		pr := &fkPageRepo{OnGetByID: func(_ context.Context, id, project string) (*models.Page, error) {
			gotProject = project
			return &models.Page{Id: id, Type: "page"}, nil
		}}
		got, err := newPageSvc(pr, pubProject(&models.Project{}, nil)).GetPublicByID(ctx, "p", "pg")
		wantNoErr(t, err)
		if got.Id != "pg" || gotProject != "p" {
			t.Fatalf("page %+v scoped to project %q", got, gotProject)
		}
	})
}

func newValidTestPage() *models.Page {
	return &models.Page{ProjectId: "p", Name: "Home", Type: "page"}
}

func TestPageServiceCreatePageValidation(t *testing.T) {
	ctx := context.Background()
	validation := map[string]func(*models.Page) *models.Page{
		"page cannot be nil":    func(*models.Page) *models.Page { return nil },
		"projectId is required": func(p *models.Page) *models.Page { p.ProjectId = ""; return p },
		"page name is required": func(p *models.Page) *models.Page { p.Name = ""; return p },
		"page type is required": func(p *models.Page) *models.Page { p.Type = ""; return p },
	}
	for msg, mutate := range validation {
		pr := &fkPageRepo{}
		_, err := newPageSvc(pr, &fkProjectRepo{}).Create(ctx, mutate(newValidTestPage()))
		wantErr(t, err, msg)
		if len(pr.Calls) != 0 {
			t.Fatalf("%s: page repo called", msg)
		}
	}
}

func TestPageServiceCreatePageLookupAndInsert(t *testing.T) {
	ctx := context.Background()

	errProjects := &fkProjectRepo{OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return nil, errBoom }}
	_, err := newPageSvc(&fkPageRepo{}, errProjects).Create(ctx, newValidTestPage())
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}

	missingProjects := &fkProjectRepo{OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return nil, nil }}
	pr := &fkPageRepo{}
	_, err = newPageSvc(pr, missingProjects).Create(ctx, newValidTestPage())
	wantErr(t, err, "project does not exist")
	if len(pr.Calls) != 0 {
		t.Fatal("page created for missing project")
	}

	projects := &fkProjectRepo{OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return &models.Project{}, nil }}
	var stored *models.Page
	pr = &fkPageRepo{OnCreate: func(_ context.Context, p *models.Page) error { stored = p; return nil }}
	in := newValidTestPage()
	got, err := newPageSvc(pr, projects).Create(ctx, in)
	wantNoErr(t, err)
	if got != in || stored != in {
		t.Fatal("page not stored/returned as given")
	}
	pr.OnCreate = func(context.Context, *models.Page) error { return errBoom }
	got, err = newPageSvc(pr, projects).Create(ctx, newValidTestPage())
	if !errors.Is(err, errBoom) || got != nil {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestPageServiceUpdates(t *testing.T) {
	ctx := context.Background()

	t.Run("Update forces the path ID onto the page", func(t *testing.T) {
		var stored *models.Page
		pr := &fkPageRepo{OnUpdate: func(_ context.Context, p *models.Page) error { stored = p; return nil }}
		svc := newPageSvc(pr, nil)
		got, err := svc.Update(ctx, "pg", &models.Page{Id: "spoofed", Name: "x"})
		wantNoErr(t, err)
		if got.Id != "pg" || stored.Id != "pg" {
			t.Fatalf("id = %q / %q", got.Id, stored.Id)
		}
		_, err = svc.Update(ctx, "", &models.Page{})
		wantErr(t, err, "pageId is required")
		_, err = svc.Update(ctx, "pg", nil)
		wantErr(t, err, "page cannot be nil")
		pr.OnUpdate = func(context.Context, *models.Page) error { return errBoom }
		got, err = svc.Update(ctx, "pg", &models.Page{})
		if !errors.Is(err, errBoom) || got != nil {
			t.Fatalf("got %v err %v", got, err)
		}
	})

	t.Run("UpdateFields", func(t *testing.T) {
		var gotUpdates map[string]any
		pr := &fkPageRepo{OnUpdateFields: func(_ context.Context, id string, u map[string]any) error { gotUpdates = u; return nil }}
		svc := newPageSvc(pr, nil)
		wantErr(t, svc.UpdateFields(ctx, "", map[string]any{"a": 1}), "pageId is required")
		wantErr(t, svc.UpdateFields(ctx, "pg", nil), "no updates provided")
		wantErr(t, svc.UpdateFields(ctx, "pg", map[string]any{}), "no updates provided")
		wantNoErr(t, svc.UpdateFields(ctx, "pg", map[string]any{"Name": "n"}))
		if gotUpdates["Name"] != "n" {
			t.Fatalf("updates = %+v", gotUpdates)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		pr := &fkPageRepo{OnDelete: func(_ context.Context, id string) error { return nil }}
		svc := newPageSvc(pr, nil)
		wantErr(t, svc.Delete(ctx, ""), "pageId is required")
		wantNoErr(t, svc.Delete(ctx, "pg"))
		wantCalls(t, pr.Calls, "Delete")
	})
}

func TestPageServiceDeleteByProject(t *testing.T) {
	ctx := context.Background()

	t.Run("validation", func(t *testing.T) {
		svc := newPageSvc(&fkPageRepo{}, &fkProjectRepo{})
		wantErr(t, svc.DeleteForUser(ctx, "", "p", "u"), "pageId is required")
		wantErr(t, svc.DeleteForUser(ctx, "pg", "", "u"), "projectId is required")
		wantErr(t, svc.DeleteForUser(ctx, "pg", "p", ""), "userId is required")
		wantErr(t, svc.DeleteInProject(ctx, "", "p"), "pageId is required")
		wantErr(t, svc.DeleteInProject(ctx, "pg", ""), "projectId is required")
	})
	t.Run("access denied blocks delete", func(t *testing.T) {
		projects := &fkProjectRepo{OnGetAccess: func(context.Context, string, string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{Role: models.RoleViewer}, nil
		}}
		pr := &fkPageRepo{}
		err := newPageSvc(pr, projects).DeleteForUser(ctx, "pg", "p", "u")
		if err == nil {
			t.Fatal("expected forbidden error")
		}
		if len(pr.Calls) != 0 {
			t.Fatal("page deleted without access")
		}
	})
	t.Run("authorized delete forwards user", func(t *testing.T) {
		projects := &fkProjectRepo{OnGetAccess: func(context.Context, string, string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{Role: models.RoleEditor}, nil
		}}
		var got [3]string
		pr := &fkPageRepo{OnDeleteForUser: func(_ context.Context, pg, p, u string) error { got = [3]string{pg, p, u}; return nil }}
		wantNoErr(t, newPageSvc(pr, projects).DeleteForUser(ctx, "pg", "p", "u"))
		if got != [3]string{"pg", "p", "u"} {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("without verification passes empty user", func(t *testing.T) {
		var got [3]string
		pr := &fkPageRepo{OnDeleteForUser: func(_ context.Context, pg, p, u string) error { got = [3]string{pg, p, u}; return nil }}
		wantNoErr(t, newPageSvc(pr, &fkProjectRepo{}).DeleteInProject(ctx, "pg", "p"))
		if got != [3]string{"pg", "p", ""} {
			t.Fatalf("got %v", got)
		}
	})
}

func TestPageServiceCreatePageAsUser(t *testing.T) {
	ctx := context.Background()
	access := func(role models.CollaboratorRole, err error) *fkProjectRepo {
		return &fkProjectRepo{OnGetAccess: func(context.Context, string, string) (*models.ProjectAccess, error) {
			if err != nil {
				return nil, err
			}
			return &models.ProjectAccess{Role: role}, nil
		}}
	}
	valid := func() *models.Page { return &models.Page{ProjectId: "p", Name: "n", Type: "page"} }

	t.Run("nil page", func(t *testing.T) {
		_, err := newPageSvc(&fkPageRepo{}, &fkProjectRepo{}).CreateForUser(ctx, nil, "u")
		wantErr(t, err, "page cannot be nil")
	})

	for _, tc := range []struct {
		name    string
		project *fkProjectRepo
		want    error
		created bool
	}{
		{"owner may create", access(models.RoleOwner, nil), nil, true},
		{"editor may create", access(models.RoleEditor, nil), nil, true},
		{"viewer is unauthorized", access(models.RoleViewer, nil), authz.ErrForbidden, false},
		{"stranger sees unauthorized not not-found", access("", ErrProjectNotFound), authz.ErrForbidden, false},
		{"other access errors pass through", access("", errBoom), errBoom, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := false
			pr := &fkPageRepo{OnCreate: func(context.Context, *models.Page) error { created = true; return nil }}
			got, err := newPageSvc(pr, tc.project).CreateForUser(ctx, valid(), "u")
			if tc.want == nil {
				wantNoErr(t, err)
				if got == nil {
					t.Fatal("no page returned")
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if created != tc.created {
				t.Fatalf("created = %v, want %v", created, tc.created)
			}
		})
	}

	t.Run("authorized caller still needs name and type", func(t *testing.T) {
		svc := newPageSvc(&fkPageRepo{}, access(models.RoleEditor, nil))
		_, err := svc.CreateForUser(ctx, &models.Page{ProjectId: "p", Type: "page"}, "u")
		wantErr(t, err, "page name is required")
		_, err = svc.CreateForUser(ctx, &models.Page{ProjectId: "p", Name: "n"}, "u")
		wantErr(t, err, "page type is required")
	})
}
