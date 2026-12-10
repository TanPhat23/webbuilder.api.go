package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/models"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"
	"my-go-app/internal/siteauth"
)

type stubPubProjRepo struct {
	repositories.ProjectRepositoryInterface
	project *models.Project
}

func (s *stubPubProjRepo) GetPublicByID(_ context.Context, id string) (*models.Project, error) {
	if s.project == nil || s.project.ID != id {
		return nil, repositories.ErrProjectNotFound
	}
	return s.project, nil
}

type stubPubCTRepo struct {
	repositories.ContentTypeRepositoryInterface
	ct *models.ContentType
}

func (s *stubPubCTRepo) GetByProjectAndSlugOrID(_ context.Context, projectID, slugOrID string) (*models.ContentType, error) {
	if s.ct == nil || s.ct.ProjectId == nil || *s.ct.ProjectId != projectID || (s.ct.Id != slugOrID && s.ct.Slug != slugOrID) {
		return nil, repositories.ErrContentTypeNotFound
	}
	return s.ct, nil
}

type stubPubItemRepo struct {
	repositories.ContentItemRepositoryInterface
	created []*models.ContentItem
	items   []models.ContentItem
}

func (s *stubPubItemRepo) ListPublic(_ context.Context, _ string, _ int, _, _ string) ([]models.ContentItem, error) {
	return s.items, nil
}

func (s *stubPubItemRepo) ListScopedPublic(_ context.Context, _ string, limit, offset int, _, _, siteUserID string) ([]models.ContentItem, int, error) {
	var out []models.ContentItem
	for _, it := range s.items {
		if siteUserID == "" || (it.SiteUserId != nil && *it.SiteUserId == siteUserID) {
			out = append(out, it)
		}
	}
	total := len(out)
	if offset >= len(out) {
		return []models.ContentItem{}, total, nil
	}
	out = out[offset:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total, nil
}

func (s *stubPubItemRepo) GetBySlug(_ context.Context, _ string, slug string) (*models.ContentItem, error) {
	for i := range s.items {
		if s.items[i].Slug == slug {
			return &s.items[i], nil
		}
	}
	return nil, repositories.ErrContentItemNotFound
}

func (s *stubPubItemRepo) DeleteOwnedBySiteUser(_ context.Context, _ string, itemID, siteUserID string) error {
	for i := range s.items {
		if s.items[i].Id == itemID && s.items[i].SiteUserId != nil && *s.items[i].SiteUserId == siteUserID {
			s.items = append(s.items[:i], s.items[i+1:]...)
			return nil
		}
	}
	return repositories.ErrContentItemNotFound
}

func (s *stubPubItemRepo) Create(_ context.Context, ci *models.ContentItem, fvs []models.ContentFieldValue) (*models.ContentItem, error) {
	ci.FieldValues = fvs
	ci.CreatedAt = time.Now()
	ci.UpdatedAt = ci.CreatedAt
	s.created = append(s.created, ci)
	s.items = append(s.items, *ci)
	return ci, nil
}

func TestPublicCollection_SubmitValidationHoneypotAndRateLimit(t *testing.T) {
	projID := "proj_1"
	ct := &models.ContentType{
		Id:               "ct_1",
		ProjectId:        &projID,
		Name:             "Catering Inquiries",
		Slug:             "catering-inquiries",
		PublicRead:       true,
		PublicCreate:     true,
		DefaultPublished: false,
		RateLimitPerMin:  2,
		Fields: []models.ContentField{
			{Id: "f1", Name: "name", Type: "text", Required: true},
			{Id: "f2", Name: "email", Type: "email", Required: true},
			{Id: "f3", Name: "guests", Type: "number", Required: false},
		},
	}

	itemRepo := &stubPubItemRepo{}
	svc := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, itemRepo)
	h := NewPublicCollectionHandler(svc)

	app := fiber.New()
	app.Get("/api/v1/public/projects/:projectId/collections/:collection/items", h.ListPublicItems)
	app.Post("/api/v1/public/projects/:projectId/collections/:collection/items", h.SubmitPublicItem)

	post := func(body string) (*httptest.ResponseRecorder, int, map[string]any) {
		req := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/catering-inquiries/items", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		var parsed map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		return nil, resp.StatusCode, parsed
	}

	// 1. Malformed JSON -> 400
	_, code, _ := post(`["not-an-object"]`)
	if code != fiber.StatusBadRequest {
		t.Fatalf("expected 400 for array body, got %d", code)
	}

	// 2. Honeypot -> 201 without creating item
	_, code, _ = post(`{"name":"Bot","email":"bot@example.com","_hp":"spam"}`)
	if code != fiber.StatusCreated {
		t.Fatalf("expected 201 for honeypot, got %d", code)
	}
	if len(itemRepo.created) != 0 {
		t.Fatalf("expected 0 items created for honeypot, got %d", len(itemRepo.created))
	}

	// 3. Invalid email -> 400 with fields.email
	_, code, body := post(`{"name":"Maya","email":"not-an-email"}`)
	if code != fiber.StatusBadRequest {
		t.Fatalf("expected 400 for invalid email, got %d", code)
	}
	fields, ok := body["fields"].(map[string]any)
	if !ok || fields["email"] == nil {
		t.Fatalf("expected fields.email error, got %v", body)
	}

	// 4. Third request in 1 minute exceeds RateLimitPerMin=2 -> 429
	_, code, _ = post(`{"name":"Maya","email":"maya@example.com","guests":40,"ignored":"x"}`)
	if code != fiber.StatusTooManyRequests {
		t.Fatalf("expected 429 on rate limit, got %d", code)
	}

	// 5. Fresh service with higher limit -> valid submission persists item with Published=false
	ct.RateLimitPerMin = 10
	svc2 := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, itemRepo)
	h2 := NewPublicCollectionHandler(svc2)
	app2 := fiber.New()
	app2.Post("/api/v1/public/projects/:projectId/collections/:collection/items", h2.SubmitPublicItem)
	req := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/catering-inquiries/items", bytes.NewBufferString(`{"name":"Maya Lin","email":"maya@example.com","guests":45,"unknown":"drop"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app2.Test(req)
	if err != nil {
		t.Fatalf("app2.Test failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201 for valid submission, got %d", resp.StatusCode)
	}
	if len(itemRepo.created) != 1 || itemRepo.created[0].Title != "Maya Lin" || itemRepo.created[0].Published {
		t.Fatalf("unexpected created item: %+v", itemRepo.created)
	}
}

func TestPublicCollection_AuthRoleAndOwnerScoping(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "test-site-auth-secret")
	projID := "proj_1"
	ct := &models.ContentType{
		Id:                 "ct_notes",
		ProjectId:          &projID,
		Name:               "Member Notes",
		Slug:               "member-notes",
		PublicRead:         false,
		PublicCreate:       false,
		DefaultPublished:   true,
		AuthRead:           true,
		AuthCreate:         true,
		OwnerScoped:        true,
		AllowedReadRoles:   models.StringSlice{"member", "vip"},
		AllowedCreateRoles: models.StringSlice{"member", "vip"},
		RateLimitPerMin:    30,
		Fields: []models.ContentField{
			{Id: "f1", Name: "note", Type: "text", Required: true},
		},
	}

	itemRepo := &stubPubItemRepo{}
	svc := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, itemRepo)
	h := NewPublicCollectionHandler(svc)

	app := fiber.New()
	app.Get("/api/v1/public/projects/:projectId/collections/:collection/items", h.ListPublicItems)
	app.Get("/api/v1/public/projects/:projectId/collections/:collection/items/*", h.GetPublicItem)
	app.Post("/api/v1/public/projects/:projectId/collections/:collection/items", h.SubmitPublicItem)
	app.Delete("/api/v1/public/projects/:projectId/collections/:collection/items/:itemId", h.DeletePublicItem)

	sign := func(userID string, roles []string) string {
		tok, err := siteauth.SignAssertion(siteauth.SiteVisitor{
			UserID:    userID,
			ProjectID: projID,
			Roles:     roles,
		}, "test-site-auth-secret", time.Minute, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	// 1. Unauthenticated and spoofed requests get 401
	reqUnauth := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/member-notes/items", nil)
	resp, err := app.Test(reqUnauth)
	if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated list, got %d err=%v", resp.StatusCode, err)
	}
	reqSpoof := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/member-notes/items", bytes.NewBufferString(`{"note":"spoof"}`))
	reqSpoof.Header.Set("Content-Type", "application/json")
	reqSpoof.Header.Set(siteauth.HeaderSiteUserAssertion, "fake.signature")
	resp, err = app.Test(reqSpoof)
	if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 for spoofed assertion, got %d err=%v", resp.StatusCode, err)
	}

	// 2. Visitor lacking required role gets 403
	reqGuestRole := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/member-notes/items", bytes.NewBufferString(`{"note":"hello"}`))
	reqGuestRole.Header.Set("Content-Type", "application/json")
	reqGuestRole.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-guest", []string{"trial"}))
	resp, err = app.Test(reqGuestRole)
	if err != nil || resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("expected 403 for disallowed role, got %d err=%v", resp.StatusCode, err)
	}

	// 3. Visitor A submits an item -> SiteUserId stamped and visible only to Visitor A
	reqCreateA := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/member-notes/items", bytes.NewBufferString(`{"note":"Secret A"}`))
	reqCreateA.Header.Set("Content-Type", "application/json")
	reqCreateA.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-a", []string{"member"}))
	resp, err = app.Test(reqCreateA)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201 for user-a submit, got %d err=%v", resp.StatusCode, err)
	}
	if len(itemRepo.created) != 1 || itemRepo.created[0].SiteUserId == nil || *itemRepo.created[0].SiteUserId != "user-a" {
		t.Fatalf("expected SiteUserId=user-a, got %+v", itemRepo.created)
	}
	createdID := itemRepo.created[0].Id
	createdSlug := itemRepo.created[0].Slug

	reqListA := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/member-notes/items", nil)
	reqListA.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-a", []string{"member"}))
	resp, _ = app.Test(reqListA)
	var pageA struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&pageA)
	if len(pageA.Items) != 1 {
		t.Fatalf("expected 1 item for user-a, got %d", len(pageA.Items))
	}

	// 4. Visitor B sees 0 items and cannot get or delete Visitor A's item
	reqListB := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/member-notes/items", nil)
	reqListB.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-b", []string{"vip"}))
	resp, _ = app.Test(reqListB)
	var pageB struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&pageB)
	if len(pageB.Items) != 0 {
		t.Fatalf("expected 0 items for user-b, got %d", len(pageB.Items))
	}

	reqGetB := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/member-notes/items/"+createdSlug, nil)
	reqGetB.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-b", []string{"vip"}))
	resp, _ = app.Test(reqGetB)
	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("expected 404 when user-b fetches user-a item, got %d", resp.StatusCode)
	}

	reqDelB := httptest.NewRequest(fiber.MethodDelete, "/api/v1/public/projects/proj_1/collections/member-notes/items/"+createdID, nil)
	reqDelB.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-b", []string{"vip"}))
	resp, _ = app.Test(reqDelB)
	if resp.StatusCode != fiber.StatusNotFound {
		t.Fatalf("expected 404 when user-b deletes user-a item, got %d", resp.StatusCode)
	}

	// 5. Visitor A deletes their own item -> 204
	reqDelA := httptest.NewRequest(fiber.MethodDelete, "/api/v1/public/projects/proj_1/collections/member-notes/items/"+createdID, nil)
	reqDelA.Header.Set("Content-Type", "application/json")
	reqDelA.Header.Set(siteauth.HeaderSiteUserAssertion, sign("user-a", []string{"member"}))
	resp, _ = app.Test(reqDelA)
	if resp.StatusCode != fiber.StatusNoContent {
		t.Fatalf("expected 204 when user-a deletes own item, got %d", resp.StatusCode)
	}
}

func TestPublicCollection_SupabaseTokenFallbackAndFailClosed(t *testing.T) {
	supabaseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/user" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer sb-vip-jwt":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           "sb-u1",
				"app_metadata": map[string]any{"roles": []string{"vip"}},
			})
		case "Bearer sb-spoofed-jwt":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            "sb-u2",
				"user_metadata": map[string]any{"role": "vip"},
			})
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer supabaseSrv.Close()

	authCfgBytes := json.RawMessage(`{"provider":"supabase","supabaseUrl":"` + supabaseSrv.URL + `","supabaseAnonKey":"sb_publishable_123"}`)
	projID := "proj_1"
	ct := &models.ContentType{
		Id:               "ct_vip",
		ProjectId:        &projID,
		Name:             "VIP Perks",
		Slug:             "vip-perks",
		PublicRead:       false,
		AuthRead:         true,
		AllowedReadRoles: models.StringSlice{"vip"},
	}
	itemRepo := &stubPubItemRepo{
		items: []models.ContentItem{
			{Id: "it_1", ContentTypeId: "ct_vip", Slug: "perk-1", Title: "Lounge Pass", Published: true},
		},
	}
	svc := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, itemRepo)
	h := NewPublicCollectionHandler(svc).WithProjectRepo(&stubPubProjRepo{
		project: &models.Project{ID: projID, Published: true, AuthConfig: &authCfgBytes},
	})
	h.httpClient = supabaseSrv.Client()

	app := fiber.New()
	app.Get("/api/v1/public/projects/:projectId/collections/:collection/items", h.ListPublicItems)

	reqSpoofRole := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/vip-perks/items", nil)
	reqSpoofRole.Header.Set(siteauth.HeaderSiteAuthToken, "sb-spoofed-jwt")
	resp, err := app.Test(reqSpoofRole)
	if err != nil || resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("expected 403 for user_metadata spoofed role, got %d err=%v", resp.StatusCode, err)
	}

	reqVIP := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/vip-perks/items", nil)
	reqVIP.Header.Set(siteauth.HeaderSiteAuthToken, "sb-vip-jwt")
	resp, err = app.Test(reqVIP)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200 for verified VIP token, got %d err=%v", resp.StatusCode, err)
	}

	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "")
	t.Setenv("PREVIEW_INTERNAL_SECRET", "")
	reqNoSecret := httptest.NewRequest(fiber.MethodGet, "/api/v1/public/projects/proj_1/collections/vip-perks/items", nil)
	reqNoSecret.Header.Set(siteauth.HeaderSiteUserAssertion, "any.token")
	resp, err = app.Test(reqNoSecret)
	if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("expected 401 when internal assertion secret is unset, got %d err=%v", resp.StatusCode, err)
	}
}

func TestPublicCollection_BodyLimitAndDuplicateSlug(t *testing.T) {
	projID := "proj_1"
	ct := &models.ContentType{
		Id: "ct_1", ProjectId: &projID, Name: "Posts", Slug: "posts",
		PublicCreate: true, RateLimitPerMin: 10,
	}
	itemRepo := &stubPubItemRepo{}
	svc := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, itemRepo)
	h := NewPublicCollectionHandler(svc)
	app := fiber.New(fiber.Config{BodyLimit: 2 * 1024 * 1024})
	app.Post("/api/v1/public/projects/:projectId/collections/:collection/items", h.SubmitPublicItem)

	oversized := `{"note":"` + string(bytes.Repeat([]byte("a"), maxPublicSubmitBodyBytes+16)) + `"}`
	reqBig := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/posts/items", bytes.NewBufferString(oversized))
	reqBig.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(reqBig)
	if err != nil || resp.StatusCode != fiber.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized submit body, got %d err=%v", resp.StatusCode, err)
	}

	dupSvc := services.NewPublicCollectionService(&stubPubCTRepo{ct: ct}, &dupSlugPubItemRepo{stubPubItemRepo: itemRepo})
	dupH := NewPublicCollectionHandler(dupSvc)
	dupApp := fiber.New()
	dupApp.Post("/api/v1/public/projects/:projectId/collections/:collection/items", dupH.SubmitPublicItem)
	reqDup := httptest.NewRequest(fiber.MethodPost, "/api/v1/public/projects/proj_1/collections/posts/items", bytes.NewBufferString(`{"slug":"taken"}`))
	reqDup.Header.Set("Content-Type", "application/json")
	resp, err = dupApp.Test(reqDup)
	if err != nil || resp.StatusCode != fiber.StatusConflict {
		t.Fatalf("expected 409 for duplicate slug, got %d err=%v", resp.StatusCode, err)
	}
}

type dupSlugPubItemRepo struct {
	*stubPubItemRepo
}

func (d *dupSlugPubItemRepo) Create(_ context.Context, _ *models.ContentItem, _ []models.ContentFieldValue) (*models.ContentItem, error) {
	return nil, repositories.ErrContentItemDuplicate
}
