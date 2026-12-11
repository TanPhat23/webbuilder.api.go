package projects

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/events"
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

func assertProjectGetter(
	t *testing.T,
	call func(*ProjectService, string, string) (*models.Project, error),
	hook func(*fkProjectRepo, func(context.Context, string, string) (*models.Project, error)),
) {
	t.Helper()
	emptyRepo := &fkProjectRepo{}
	svc := NewProjectService(emptyRepo)
	_, err := call(svc, "", "u1")
	wantErr(t, err, "projectId is required")
	_, err = call(svc, "p1", "")
	wantErr(t, err, "userId is required")
	wantCalls(t, emptyRepo.Calls)

	repo := &fkProjectRepo{}
	hook(repo, func(_ context.Context, p, u string) (*models.Project, error) {
		return &models.Project{ID: p, OwnerId: u}, nil
	})
	got, err := call(NewProjectService(repo), "p1", "u1")
	wantNoErr(t, err)
	if got.ID != "p1" || got.OwnerId != "u1" {
		t.Fatalf("got %+v", got)
	}
	hook(repo, func(context.Context, string, string) (*models.Project, error) { return nil, errBoom })
	_, err = call(NewProjectService(repo), "p1", "u1")
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectServiceGetters(t *testing.T) {
	ctx := context.Background()
	repo := &fkProjectRepo{OnGetPublicByID: func(_ context.Context, id string) (*models.Project, error) {
		return &models.Project{ID: id}, nil
	}}
	p, err := NewProjectService(repo).GetPublicByID(ctx, "p1")
	wantNoErr(t, err)
	if p.ID != "p1" {
		t.Fatalf("id = %q", p.ID)
	}

	assertProjectGetter(t,
		func(s *ProjectService, p, u string) (*models.Project, error) { return s.GetByID(ctx, p, u) },
		func(r *fkProjectRepo, f func(context.Context, string, string) (*models.Project, error)) {
			r.OnGetByID = f
		})
	assertProjectGetter(t,
		func(s *ProjectService, p, u string) (*models.Project, error) { return s.GetWithAccess(ctx, p, u) },
		func(r *fkProjectRepo, f func(context.Context, string, string) (*models.Project, error)) {
			r.OnGetWithAccess = f
		})
	assertProjectGetter(t,
		func(s *ProjectService, p, u string) (*models.Project, error) { return s.GetWithLock(ctx, p, u) },
		func(r *fkProjectRepo, f func(context.Context, string, string) (*models.Project, error)) {
			r.OnGetWithLock = f
		})

	nilRepo := &fkProjectRepo{
		OnGetByID:       func(context.Context, string, string) (*models.Project, error) { return nil, nil },
		OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) { return nil, nil },
	}
	svc := NewProjectService(nilRepo)
	_, err = svc.GetByID(ctx, "p1", "u1")
	wantErr(t, err, "project does not exist")
	_, err = svc.GetWithAccess(ctx, "p1", "u1")
	wantErr(t, err, "project does not exist")
}

func TestProjectServiceListings(t *testing.T) {
	ctx := context.Background()
	repo := &fkProjectRepo{
		OnListByUser: func(_ context.Context, u string) ([]models.Project, error) {
			return []models.Project{{ID: "mine", OwnerId: u}}, nil
		},
		OnListByCollaborator: func(_ context.Context, u string) ([]models.Project, error) {
			return []models.Project{{ID: "shared"}}, nil
		},
	}
	svc := NewProjectService(repo)

	got, err := svc.ListByUser(ctx, "u1")
	wantNoErr(t, err)
	if len(got) != 1 || got[0].ID != "mine" {
		t.Fatalf("got %+v", got)
	}
	got, err = svc.ListByCollaborator(ctx, "u1")
	wantNoErr(t, err)
	if len(got) != 1 || got[0].ID != "shared" {
		t.Fatalf("got %+v", got)
	}

	_, err = svc.ListByUser(ctx, "")
	wantErr(t, err, "userId is required")
	_, err = svc.ListByCollaborator(ctx, "")
	wantErr(t, err, "userId is required")
	wantCalls(t, repo.Calls, "ListByUser", "ListByCollaborator")
}

func TestProjectServiceGetProjectPages(t *testing.T) {
	ctx := context.Background()

	t.Run("requires projectId", func(t *testing.T) {
		_, err := NewProjectService(&fkProjectRepo{}).ListPages(ctx, "", "u1")
		wantErr(t, err, "projectId is required")
	})
	t.Run("invisible project is wrapped and pages are not read", func(t *testing.T) {
		repo := &fkProjectRepo{
			OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
				return nil, ErrProjectNotFound
			},
			OnGetPublicByID: func(context.Context, string) (*models.Project, error) { return nil, nil },
		}
		_, err := NewProjectService(repo).ListPages(ctx, "p1", "u1")
		if !errors.Is(err, ErrProjectNotFound) {
			t.Fatalf("err = %v", err)
		}
		wantErr(t, err, "failed to verify project")
		if repo.Called("ListPages") {
			t.Fatal("pages read for invisible project")
		}
	})
	t.Run("visible project returns pages", func(t *testing.T) {
		repo := &fkProjectRepo{
			OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
				return &models.Project{ID: "p1"}, nil
			},
			OnListPages: func(_ context.Context, p, u string) ([]models.Page, error) {
				return []models.Page{{Id: "pg", ProjectId: p}}, nil
			},
		}
		pages, err := NewProjectService(repo).ListPages(ctx, "p1", "u1")
		wantNoErr(t, err)
		if len(pages) != 1 || pages[0].ProjectId != "p1" {
			t.Fatalf("pages = %+v", pages)
		}
	})
}

func TestProjectServiceCreateErrorPaths(t *testing.T) {
	ctx := context.Background()
	repo := &fkProjectRepo{OnCreate: func(context.Context, *models.Project) error { return errBoom }}
	got, err := NewProjectService(repo).Create(ctx, &models.Project{Name: "n", OwnerId: "o"})
	if !errors.Is(err, errBoom) || got != nil {
		t.Fatalf("got %v, err %v", got, err)
	}

	failRepo := &fkProjectRepo{OnCreateWithPage: func(context.Context, *models.Project, *models.Page) error { return errBoom }}
	got, err = NewProjectService(failRepo).CreateWithPage(ctx, &models.Project{Name: "n", OwnerId: "o"})
	if !errors.Is(err, errBoom) || got != nil {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestProjectServiceCreateWithPageValidationAndEmptyPage(t *testing.T) {
	ctx := context.Background()
	for name, p := range map[string]*models.Project{
		"nil":           nil,
		"missing name":  {OwnerId: "o"},
		"missing owner": {Name: "n"},
	} {
		repo := &fkProjectRepo{}
		_, err := NewProjectService(repo).CreateWithPage(ctx, p)
		wantErr(t, err, "project name and ownerId are required")
		if len(repo.Calls) != 0 {
			t.Fatalf("%s: repo called", name)
		}
	}

	var gotPage *models.Page
	repo := &fkProjectRepo{OnCreateWithPage: func(_ context.Context, _ *models.Project, pg *models.Page) error {
		gotPage = pg
		return nil
	}}
	_, err := NewProjectService(repo).CreateWithPage(ctx, &models.Project{Name: "n", OwnerId: "o"})
	wantNoErr(t, err)
	if gotPage.Type != "page" || gotPage.Name != "" || string(gotPage.Styles) != "{}" {
		t.Fatalf("page = %+v", gotPage)
	}
}

func TestCreateProjectWithPageIDs(t *testing.T) {
	for _, supplied := range []string{"", uuid.NewString(), uuid.Must(uuid.NewV7()).String()} {
		t.Run(supplied, func(t *testing.T) {
			var gotProject *models.Project
			var gotPage *models.Page
			repo := &fkProjectRepo{
				OnCreateWithPage: func(_ context.Context, p *models.Project, page *models.Page) error {
					gotProject = p
					gotPage = page
					return nil
				},
			}
			service := NewProjectService(repo)
			result, err := service.CreateWithPage(context.Background(), &models.Project{ID: supplied, Name: "test", OwnerId: "owner"})
			if err != nil {
				t.Fatal(err)
			}
			if supplied != "" && result.ID != supplied {
				t.Fatalf("supplied ID changed: %q", result.ID)
			}
			if gotProject == nil || gotPage == nil {
				t.Fatal("expected project and page to be passed to repo")
			}
			for _, id := range []string{gotPage.Id, result.ID} {
				parsed, err := uuid.Parse(id)
				if err != nil {
					t.Fatal(err)
				}
				if id != supplied && parsed.Version() != 7 {
					t.Fatalf("expected UUIDv7, got %s", id)
				}
			}
		})
	}
}

func TestProjectServiceUpdateProjectValidationAndAccessDenied(t *testing.T) {
	ctx := context.Background()
	svc := NewProjectService(&fkProjectRepo{})
	_, err := svc.Update(ctx, "", "u", &models.Project{})
	wantErr(t, err, "projectId is required")
	_, err = svc.Update(ctx, "p", "", &models.Project{})
	wantErr(t, err, "userId is required")
	_, err = svc.Update(ctx, "p", "u", nil)
	wantErr(t, err, "project cannot be nil")

	deniedRepo := &fkProjectRepo{OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
		return nil, ErrProjectUnauthorized
	}}
	_, err = NewProjectService(deniedRepo).Update(ctx, "p1", "u1", &models.Project{Name: "x"})
	if !errors.Is(err, ErrProjectUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	if deniedRepo.Called("Update") {
		t.Fatal("Update called without access")
	}
}

func TestProjectServiceUpdateProjectFieldInheritanceAndOverride(t *testing.T) {
	ctx := context.Background()
	desc, sub := strp("old description"), strp("old-sub")
	styles, header := rawp(`{"a":1}`), rawp(`{"h":1}`)
	existing := &models.Project{ID: "p1", Name: "old", Description: desc, Subdomain: sub, Styles: styles, Header: header}

	var got map[string]any
	captureRepo := &fkProjectRepo{
		OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) { return existing, nil },
		OnUpdate: func(_ context.Context, _, _ string, u map[string]any) (*models.Project, error) {
			got = u
			return &models.Project{ID: "p1"}, nil
		},
	}
	_, err := NewProjectService(captureRepo).Update(ctx, "p1", "u1", &models.Project{Published: true})
	wantNoErr(t, err)
	if got["Name"] != "old" || got["Description"] != desc || got["Subdomain"] != sub {
		t.Fatalf("updates = %+v", got)
	}
	if got["Styles"] != styles || got["Header"] != header || got["Published"] != true {
		t.Fatalf("updates = %+v", got)
	}

	newDesc := strp("new")
	_, err = NewProjectService(captureRepo).Update(ctx, "p1", "u1", &models.Project{Name: "fresh", Description: newDesc})
	wantNoErr(t, err)
	if got["Name"] != "fresh" || got["Description"] != newDesc {
		t.Fatalf("updates = %+v", got)
	}
}

func TestProjectServiceAccessGuardedMutations(t *testing.T) {
	ctx := context.Background()
	type op struct {
		name string
		repo string
		run  func(*ProjectService, string, string) error
	}
	ops := []op{
		{"Delete", "Delete", func(s *ProjectService, p, u string) error { return s.Delete(ctx, p, u) }},
		{"HardDelete", "HardDelete", func(s *ProjectService, p, u string) error { return s.HardDelete(ctx, p, u) }},
		{"Restore", "Restore", func(s *ProjectService, p, u string) error { return s.Restore(ctx, p, u) }},
	}
	for _, o := range ops {
		newRepo := func(accessErr, opErr error) *fkProjectRepo {
			return &fkProjectRepo{
				OnGetWithAccess: func(context.Context, string, string) (*models.Project, error) {
					if accessErr != nil {
						return nil, accessErr
					}
					return &models.Project{ID: "p1"}, nil
				},
				OnDelete:     func(context.Context, string, string) error { return opErr },
				OnHardDelete: func(context.Context, string, string) error { return opErr },
				OnRestore:    func(context.Context, string, string) error { return opErr },
			}
		}
		t.Run(o.name+" validation", func(t *testing.T) {
			svc := NewProjectService(newRepo(nil, nil))
			wantErr(t, o.run(svc, "", "u"), "projectId is required")
			wantErr(t, o.run(svc, "p", ""), "userId is required")
		})
		t.Run(o.name+" denied", func(t *testing.T) {
			repo := newRepo(ErrProjectUnauthorized, nil)
			err := o.run(NewProjectService(repo), "p1", "u1")
			if !errors.Is(err, ErrProjectUnauthorized) {
				t.Fatalf("err = %v", err)
			}
			if repo.Called(o.repo) {
				t.Fatalf("%s reached repository without access", o.name)
			}
		})
		t.Run(o.name+" success", func(t *testing.T) {
			repo := newRepo(nil, nil)
			wantNoErr(t, o.run(NewProjectService(repo), "p1", "u1"))
			wantCalls(t, repo.Calls, "GetWithAccess", o.repo)
		})
		t.Run(o.name+" repo error", func(t *testing.T) {
			err := o.run(NewProjectService(newRepo(nil, errBoom)), "p1", "u1")
			if !errors.Is(err, errBoom) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestProjectServiceExistsForUserAndAccess(t *testing.T) {
	ctx := context.Background()
	repo := &fkProjectRepo{
		OnExistsForUser: func(_ context.Context, p, u string) (bool, error) { return p == "p1" && u == "u1", nil },
		OnGetAccess: func(_ context.Context, p, u string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{ProjectId: p, UserId: u, Role: models.RoleViewer}, nil
		},
	}
	svc := NewProjectService(repo)

	_, err := svc.ExistsForUser(ctx, "", "u1")
	wantErr(t, err, "projectId is required")
	_, err = svc.ExistsForUser(ctx, "p1", "")
	wantErr(t, err, "userId is required")
	ok, err := svc.ExistsForUser(ctx, "p1", "u1")
	wantNoErr(t, err)
	if !ok {
		t.Fatal("expected project to exist")
	}
	ok, err = svc.ExistsForUser(ctx, "p2", "u1")
	wantNoErr(t, err)
	if ok {
		t.Fatal("unexpected existence")
	}

	access, err := svc.GetAccess(ctx, "p1", "u1")
	wantNoErr(t, err)
	if access.Role != models.RoleViewer || access.ProjectId != "p1" {
		t.Fatalf("access = %+v", access)
	}
}

func TestProjectService_AuthConfigRequiresOwnerSettingsPermission(t *testing.T) {
	ctx := context.Background()
	rawCfg := []byte(`{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123"}`)

	for _, role := range []models.CollaboratorRole{models.RoleViewer, models.RoleEditor} {
		updateCalled := false
		projRepo := &fkProjectRepo{
			OnGetAccess: func(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
				return &models.ProjectAccess{
					UserId:         userID,
					ProjectId:      projectID,
					Role:           role,
					IsCollaborator: true,
				}, nil
			},
			OnUpdateFields: func(context.Context, string, string, map[string]any) (*models.Project, error) {
				updateCalled = true
				return &models.Project{}, nil
			},
		}
		svc := NewProjectService(projRepo)
		_, err := svc.UpdateFieldsForUser(ctx, "proj-1", "collab-1", map[string]any{
			"AuthConfig": rawCfg,
		})
		if !errors.Is(err, authz.ErrForbidden) {
			t.Fatalf("role %s: expected authz.ErrForbidden on AuthConfig update, got %v", role, err)
		}
		if updateCalled {
			t.Fatalf("role %s: repo UpdateFields must not be called on forbidden AuthConfig update", role)
		}
	}

	ownerUpdated := false
	ownerRepo := &fkProjectRepo{
		OnGetAccess: func(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{
				UserId:    userID,
				ProjectId: projectID,
				Role:      models.RoleOwner,
				IsOwner:   true,
			}, nil
		},
		OnUpdateFields: func(context.Context, string, string, map[string]any) (*models.Project, error) {
			ownerUpdated = true
			return &models.Project{ID: "proj-1"}, nil
		},
	}
	ownerSvc := NewProjectService(ownerRepo)
	if _, err := ownerSvc.UpdateFieldsForUser(ctx, "proj-1", "owner-1", map[string]any{
		"AuthConfig": rawCfg,
	}); err != nil {
		t.Fatalf("owner expected nil error on AuthConfig update, got %v", err)
	}
	if !ownerUpdated {
		t.Fatal("expected owner AuthConfig update to persist")
	}
}

func TestProjectServiceTransferOwnershipEmitsAccessChanged(t *testing.T) {
	ctx := context.Background()
	bus := events.NewBus()
	var busEvents []events.AccessChanged
	unsub := events.Subscribe(bus, func(_ context.Context, ev events.AccessChanged) error {
		busEvents = append(busEvents, ev)
		return nil
	})
	defer unsub()

	var hookCalls []string
	repo := &fkProjectRepo{
		OnGetAccess: func(_ context.Context, pid, uid string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{ProjectId: pid, UserId: uid, Role: models.RoleOwner, IsOwner: true}, nil
		},
		OnTransferOwnership: func(context.Context, string, string, string) error { return nil },
	}
	svc := NewProjectService(repo)
	svc.SetEventBus(bus)
	svc.SetAccessChangedHook(func(pid, uid string) {
		hookCalls = append(hookCalls, pid+":"+uid)
	})

	wantNoErr(t, svc.TransferOwnership(ctx, "p1", "old-owner", "new-owner"))
	if len(busEvents) != 2 || busEvents[0] != (events.AccessChanged{ProjectID: "p1", UserID: "old-owner"}) || busEvents[1] != (events.AccessChanged{ProjectID: "p1", UserID: "new-owner"}) {
		t.Fatalf("busEvents = %+v", busEvents)
	}
	if len(hookCalls) != 2 || hookCalls[0] != "p1:old-owner" || hookCalls[1] != "p1:new-owner" {
		t.Fatalf("hookCalls = %v", hookCalls)
	}
}
