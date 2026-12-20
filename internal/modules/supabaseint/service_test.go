package supabaseint

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/security"
)

type memStore struct {
	rows map[string]*models.UserIntegration
}

func newMemStore() *memStore {
	return &memStore{rows: make(map[string]*models.UserIntegration)}
}

func (m *memStore) key(userID, provider string) string { return userID + ":" + provider }

func (m *memStore) Get(_ context.Context, userID, provider string) (*models.UserIntegration, error) {
	return m.rows[m.key(userID, provider)], nil
}

func (m *memStore) Upsert(_ context.Context, in *models.UserIntegration) error {
	cp := *in
	m.rows[m.key(in.UserId, in.Provider)] = &cp
	return nil
}

func (m *memStore) Delete(_ context.Context, userID, provider string) error {
	delete(m.rows, m.key(userID, provider))
	return nil
}

type fakeAPI struct {
	tokenResp      *TokenResponse
	refreshResp    *TokenResponse
	orgs           []Organization
	projects       []SupabaseProject
	keys           []APIKey
	authCfg        *AuthConfig
	updatedURIList string
	lastPatch      map[string]any
	lastSQL        string
	sqlRows        []map[string]any
	listedUsers    []AuthAdminUser
	createdAuthReq *CreateAuthUserRequest
	updatedAuthReq *UpdateAuthUserRequest
	deletedUserID  string
	authAdminUser  *AuthAdminUser
	refreshCalls   int
}

func (f *fakeAPI) ExchangeCode(_ context.Context, _, _, _ string) (*TokenResponse, error) {
	return f.tokenResp, nil
}

func (f *fakeAPI) RefreshToken(_ context.Context, _ string) (*TokenResponse, error) {
	f.refreshCalls++
	return f.refreshResp, nil
}

func (f *fakeAPI) ListOrganizations(_ context.Context, _ string) ([]Organization, error) {
	return f.orgs, nil
}

func (f *fakeAPI) ListProjects(_ context.Context, _ string) ([]SupabaseProject, error) {
	return f.projects, nil
}

func (f *fakeAPI) GetAPIKeys(_ context.Context, _, _ string) ([]APIKey, error) {
	return f.keys, nil
}

func (f *fakeAPI) GetAuthConfig(_ context.Context, _, _ string) (*AuthConfig, error) {
	return f.authCfg, nil
}

func (f *fakeAPI) UpdateAuthConfig(_ context.Context, _, _ string, uriAllowList string) error {
	f.updatedURIList = uriAllowList
	return nil
}

func (f *fakeAPI) PatchAuthConfig(_ context.Context, _, _ string, patch map[string]any) error {
	f.lastPatch = patch
	if f.authCfg == nil {
		f.authCfg = &AuthConfig{}
	}
	if v, ok := patch["uri_allow_list"].(string); ok {
		f.updatedURIList = v
		f.authCfg.URIAllowList = v
	}
	if v, ok := patch["site_url"].(string); ok {
		f.authCfg.SiteURL = v
	}
	if v, ok := patch["mailer_autoconfirm"].(bool); ok {
		f.authCfg.MailerAutoconfirm = v
	}
	if v, ok := patch["smtp_host"].(string); ok {
		f.authCfg.SMTPHost = v
	}
	if v, ok := patch["smtp_port"].(string); ok {
		f.authCfg.SMTPPort = v
	}
	if v, ok := patch["smtp_user"].(string); ok {
		f.authCfg.SMTPUser = v
	}
	if v, ok := patch["smtp_admin_email"].(string); ok {
		f.authCfg.SMTPAdminEmail = v
	}
	if v, ok := patch["smtp_sender_name"].(string); ok {
		f.authCfg.SMTPSenderName = v
	}
	if v, ok := patch["mailer_subjects_confirmation"].(string); ok {
		f.authCfg.MailerSubjectsConfirmation = v
	}
	return nil
}

func (f *fakeAPI) RunSQL(_ context.Context, _, _, query string) ([]map[string]any, error) {
	f.lastSQL = query
	return f.sqlRows, nil
}

func (f *fakeAPI) ListAuthUsers(_ context.Context, _, _ string, _ int) ([]AuthAdminUser, error) {
	return f.listedUsers, nil
}

func (f *fakeAPI) CreateAuthUser(_ context.Context, _, _ string, req CreateAuthUserRequest) (*AuthAdminUser, error) {
	cp := req
	f.createdAuthReq = &cp
	if f.authAdminUser != nil {
		return f.authAdminUser, nil
	}
	return &AuthAdminUser{
		ID:               "22222222-2222-4222-8222-222222222222",
		Email:            req.Email,
		EmailConfirmedAt: "2026-12-20T12:00:00Z",
		UserMetadata:     req.UserMetadata,
		AppMetadata:      req.AppMetadata,
		CreatedAt:        "2026-12-20T12:00:00Z",
	}, nil
}

func (f *fakeAPI) UpdateAuthUser(_ context.Context, _, _, targetUserID string, req UpdateAuthUserRequest) (*AuthAdminUser, error) {
	cp := req
	f.updatedAuthReq = &cp
	return &AuthAdminUser{
		ID:               targetUserID,
		Email:            "admin@example.com",
		EmailConfirmedAt: "2026-12-20T12:00:00Z",
		UserMetadata:     req.UserMetadata,
		AppMetadata:      req.AppMetadata,
	}, nil
}

func (f *fakeAPI) DeleteAuthUser(_ context.Context, _, _, targetUserID string) error {
	f.deletedUserID = targetUserID
	return nil
}

type fakeProjects struct {
	proj *models.Project
}

func (f *fakeProjects) GetByID(_ context.Context, _, _ string) (*models.Project, error) {
	return f.proj, nil
}

func newTestSealer(t *testing.T) *security.SecretBox {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	box, err := security.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestOAuthFlowAndProjectLinking(t *testing.T) {
	store := newMemStore()
	sealer := newTestSealer(t)
	api := &fakeAPI{
		tokenResp: &TokenResponse{
			AccessToken:  "sbp_access_1",
			RefreshToken: "sbp_refresh_1",
			ExpiresIn:    3600,
		},
		refreshResp: &TokenResponse{
			AccessToken:  "sbp_access_2",
			RefreshToken: "sbp_refresh_2",
			ExpiresIn:    3600,
		},
		orgs: []Organization{{ID: "org-1", Name: "Stride Footwear"}},
		projects: []SupabaseProject{
			{ID: "abcdefghijklmnop", OrganizationID: "org-1", Name: "stride-prod", Region: "ap-southeast-1", Status: "ACTIVE_HEALTHY"},
		},
		keys: []APIKey{
			{Name: "service_role", APIKey: "sb_secret_never_use"},
			{Name: "anon", APIKey: "sb_publishable_safe_public_key"},
		},
		authCfg: &AuthConfig{URIAllowList: "https://existing.example.com/cb"},
	}
	sub := "stride"
	svc := NewService(store, sealer, api, &fakeProjects{
		proj: &models.Project{ID: "proj-1", Subdomain: &sub},
	}, OAuthConfig{
		ClientID:       "cid",
		ClientSecret:   "csec",
		RedirectURL:    "https://api.example.com/api/v1/integrations/supabase/callback",
		SitesBaseURL:   "https://sites.example.com",
		SiteRootDomain: "sites.example.com",
	})

	ctx := context.Background()

	// 1. Initial status: available, not connected.
	st, err := svc.Status(ctx, "user-1")
	if err != nil || !st.Available || st.Connected {
		t.Fatalf("unexpected initial status: %+v err=%v", st, err)
	}

	// 2. Generate authorize URL with PKCE + sealed state.
	authURL, err := svc.AuthorizeURL("user-1", "https://editor.example.com")
	if err != nil {
		t.Fatalf("AuthorizeURL failed: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("invalid authorize URL: %v", err)
	}
	state := parsed.Query().Get("state")
	if state == "" || parsed.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("expected PKCE S256 and state in authorize URL: %s", authURL)
	}

	// 3. Complete callback -> stores encrypted tokens.
	outcome, err := svc.CompleteCallback(ctx, "auth-code-123", state)
	if err != nil {
		t.Fatalf("CompleteCallback failed: %v", err)
	}
	if outcome.ReturnOrigin != "https://editor.example.com" || outcome.AccountHandle != "Stride Footwear" {
		t.Fatalf("unexpected callback outcome: %+v", outcome)
	}

	// 4. Replaying the same state must fail.
	if _, err := svc.CompleteCallback(ctx, "auth-code-123", state); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState on replay, got %v", err)
	}

	// 5. Status is now connected.
	st, err = svc.Status(ctx, "user-1")
	if err != nil || !st.Connected || st.AccountHandle != "Stride Footwear" {
		t.Fatalf("unexpected connected status: %+v err=%v", st, err)
	}

	// 6. ListProjects returns the user's Supabase projects.
	projects, err := svc.ListProjects(ctx, "user-1")
	if err != nil || len(projects) != 1 || projects[0].ID != "abcdefghijklmnop" {
		t.Fatalf("unexpected projects: %+v err=%v", projects, err)
	}

	// 7. LinkProject picks publishable key (never secret) and merges redirect URLs.
	linked, err := svc.LinkProject(ctx, "user-1", "proj-1", "abcdefghijklmnop", true)
	if err != nil {
		t.Fatalf("LinkProject failed: %v", err)
	}
	if linked.SupabaseURL != "https://abcdefghijklmnop.supabase.co" || linked.SupabaseAnonKey != "sb_publishable_safe_public_key" {
		t.Fatalf("unexpected linked result: %+v", linked)
	}
	expectedURIList := "https://existing.example.com/cb,https://sites.example.com/api/site-auth/callback,https://sites.example.com/api/site-auth/callback**,https://stride.sites.example.com/api/site-auth/callback,https://stride.sites.example.com/api/site-auth/callback**"
	if api.updatedURIList != expectedURIList {
		t.Fatalf("unexpected updated URI allow list: %q", api.updatedURIList)
	}
	if api.authCfg.SiteURL != "https://stride.sites.example.com" {
		t.Fatalf("expected site_url updated from empty/localhost, got %q", api.authCfg.SiteURL)
	}

	// 8. Token auto-refresh when near expiry.
	svc.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := svc.ListProjects(ctx, "user-1"); err != nil {
		t.Fatalf("ListProjects after expiry failed: %v", err)
	}
	if api.refreshCalls != 1 {
		t.Fatalf("expected 1 refresh call, got %d", api.refreshCalls)
	}

	// 9. White-label SMTP & email confirmation update.
	reqConfirm := true
	emailCfg, err := svc.UpdateEmailBranding(ctx, "user-1", "proj-1", UpdateEmailBrandingInput{
		ProjectRef:               "abcdefghijklmnop",
		RequireEmailConfirmation: &reqConfirm,
		SMTPHost:                 "smtp.resend.com",
		SMTPPort:                 "587",
		SMTPUser:                 "resend",
		SMTPPass:                 "re_secret_123",
		SMTPAdminEmail:           "hello@stride.shop",
		SMTPSenderName:           "Stride Footwear",
	})
	if err != nil {
		t.Fatalf("UpdateEmailBranding failed: %v", err)
	}
	if !emailCfg.RequireEmailConfirmation || !emailCfg.CustomSMTPConfigured || emailCfg.SMTPHost != "smtp.resend.com" {
		t.Fatalf("unexpected emailCfg: %+v", emailCfg)
	}
	if tpl, _ := api.lastPatch["mailer_templates_confirmation_content"].(string); !strings.Contains(tpl, "Stride Footwear") || strings.Contains(strings.ToLower(tpl), "supabase") || strings.Contains(strings.ToLower(tpl), "webbuilder") {
		t.Fatalf("confirmation template leaked infra or missed brand: %q", tpl)
	}

	// 9b. Supabase Users & Roles (RBAC) via Auth Admin API (no database_read OAuth scope required).
	api.keys = append(api.keys, APIKey{Name: "service_role", APIKey: "sb_secret_test_123", Type: "secret"})
	api.listedUsers = []AuthAdminUser{
		{
			ID:               "11111111-1111-4111-8111-111111111111",
			Email:            "alice@example.com",
			UserMetadata:     map[string]any{"full_name": "Alice"},
			AppMetadata:      map[string]any{"roles": []any{"admin", "customer"}, "role": "admin"},
			EmailConfirmedAt: "2026-12-12T10:00:00Z",
			CreatedAt:        "2026-12-12T10:00:00Z",
		},
	}
	sbUsers, err := svc.ListSupabaseUsers(ctx, "user-1", "proj-1", "abcdefghijklmnop")
	if err != nil || len(sbUsers) != 1 || sbUsers[0].Email != "alice@example.com" || len(sbUsers[0].Roles) != 2 || !sbUsers[0].EmailVerified {
		t.Fatalf("unexpected ListSupabaseUsers: %+v err=%v", sbUsers, err)
	}
	if api.lastSQL != "" {
		t.Fatalf("ListSupabaseUsers should not call RunSQL, got %q", api.lastSQL)
	}
	updatedUser, err := svc.UpdateSupabaseUserRoles(ctx, "user-1", "proj-1", "abcdefghijklmnop", "11111111-1111-4111-8111-111111111111", []string{"admin", "staff"})
	if err != nil || updatedUser.ID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("UpdateSupabaseUserRoles failed: %+v err=%v", updatedUser, err)
	}
	if api.updatedAuthReq == nil || api.updatedAuthReq.AppMetadata == nil || api.updatedAuthReq.AppMetadata["role"] != "admin" {
		t.Fatalf("expected UpdateAuthUser app_metadata roles update, got %+v", api.updatedAuthReq)
	}
	if _, err := svc.UpdateSupabaseUserRoles(ctx, "user-1", "proj-1", "abcdefghijklmnop", "not-a-uuid", []string{"admin"}); err == nil {
		t.Fatalf("expected error for invalid UUID")
	}

	// 9c. Create, update, and delete Supabase users via Auth Admin API.
	createdUser, err := svc.CreateSupabaseUser(ctx, "user-1", "proj-1", CreateSupabaseUserInput{
		ProjectRef: "abcdefghijklmnop",
		Email:      "StoreAdmin@Example.com",
		Password:   "strongpass",
		Name:       "Store Admin",
		Roles:      []string{"admin", "staff"},
	})
	if err != nil {
		t.Fatalf("CreateSupabaseUser failed: %v", err)
	}
	if createdUser.Email != "storeadmin@example.com" || !createdUser.EmailVerified || len(createdUser.Roles) != 2 || createdUser.Name != "Store Admin" {
		t.Fatalf("unexpected created user: %+v", createdUser)
	}
	if api.createdAuthReq == nil || !api.createdAuthReq.EmailConfirm {
		t.Fatalf("expected EmailConfirm=true on create, got %+v", api.createdAuthReq)
	}

	if _, err := svc.CreateSupabaseUser(ctx, "user-1", "proj-1", CreateSupabaseUserInput{
		ProjectRef: "abcdefghijklmnop",
		Email:      "bad-email",
		Password:   "strongpass",
	}); err == nil {
		t.Fatal("expected invalid email error")
	}
	if _, err := svc.CreateSupabaseUser(ctx, "user-1", "proj-1", CreateSupabaseUserInput{
		ProjectRef: "abcdefghijklmnop",
		Email:      "ok@example.com",
		Password:   "123",
	}); err == nil {
		t.Fatal("expected short password error")
	}

	newName := "Lead Admin"
	newPass := "newpassword123"
	verified := true
	updatedFull, err := svc.UpdateSupabaseUser(ctx, "user-1", "proj-1", "22222222-2222-4222-8222-222222222222", UpdateSupabaseUserInput{
		ProjectRef:    "abcdefghijklmnop",
		Name:          &newName,
		Password:      &newPass,
		Roles:         []string{"admin"},
		EmailVerified: &verified,
	})
	if err != nil || updatedFull.Name != "Lead Admin" || api.updatedAuthReq == nil || api.updatedAuthReq.Password == nil {
		t.Fatalf("UpdateSupabaseUser failed: %+v err=%v", updatedFull, err)
	}

	if err := svc.DeleteSupabaseUser(ctx, "user-1", "proj-1", "abcdefghijklmnop", "22222222-2222-4222-8222-222222222222"); err != nil {
		t.Fatalf("DeleteSupabaseUser failed: %v", err)
	}
	if api.deletedUserID != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("expected deleted user ID to match, got %q", api.deletedUserID)
	}

	// 10. Reject invalid project ref (SSRF / path traversal guard).
	if _, err := svc.LinkProject(ctx, "user-1", "proj-1", "../evil", false); !errors.Is(err, ErrInvalidProjectRef) {
		t.Fatalf("expected ErrInvalidProjectRef, got %v", err)
	}

	// 11. Disconnect clears stored tokens.
	if err := svc.Disconnect(ctx, "user-1"); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	st, err = svc.Status(ctx, "user-1")
	if err != nil || st.Connected {
		t.Fatalf("expected disconnected status, got %+v err=%v", st, err)
	}
}

func TestPickAdminAPIKey(t *testing.T) {
	keys := []APIKey{
		{Name: "anon", APIKey: "sb_publishable_abc"},
		{Name: "service_role", APIKey: "eyJhbGciOiJIUzI1NiJ9.eyJyb2xlIjoic2VydmljZV9yb2xlIn0.sig"},
	}
	if got := pickAdminAPIKey(keys); !strings.HasPrefix(got, "eyJ") {
		t.Fatalf("expected legacy service_role fallback, got %q", got)
	}
	keys = append(keys, APIKey{Name: "default", APIKey: "sb_secret_xyz", Type: "secret"})
	if got := pickAdminAPIKey(keys); got != "sb_secret_xyz" {
		t.Fatalf("expected sb_secret_ preference, got %q", got)
	}
}

func TestClientAuthAdminHeaders(t *testing.T) {
	var lastAuthHeader, lastAPIKey, lastPath, lastMethod string
	statusToReturn := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuthHeader = r.Header.Get("Authorization")
		lastAPIKey = r.Header.Get("apikey")
		lastPath = r.URL.Path
		lastMethod = r.Method
		w.WriteHeader(statusToReturn)
		if statusToReturn == http.StatusUnprocessableEntity {
			_, _ = w.Write([]byte(`{"msg":"A user with this email address has already been registered"}`))
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"users": []AuthAdminUser{{ID: "uid-1", Email: "a@b.com"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(AuthAdminUser{ID: "uid-1", Email: "a@b.com"})
	}))
	defer srv.Close()

	client := NewClient("https://api.supabase.com", "id", "secret", srv.Client())
	client.authBaseURLFunc = func(string) string { return srv.URL }

	// Secret key must NOT be sent as Authorization: Bearer.
	listed, err := client.ListAuthUsers(context.Background(), "sb_secret_123", "abcdefghijklmnop", 200)
	if err != nil || len(listed) != 1 || listed[0].ID != "uid-1" {
		t.Fatalf("ListAuthUsers failed: %+v err=%v", listed, err)
	}
	if lastAPIKey != "sb_secret_123" || lastAuthHeader != "" || lastMethod != http.MethodGet || lastPath != "/auth/v1/admin/users" {
		t.Fatalf("unexpected list headers/req: apikey=%q auth=%q %s %s", lastAPIKey, lastAuthHeader, lastMethod, lastPath)
	}

	if _, err := client.CreateAuthUser(context.Background(), "sb_secret_123", "abcdefghijklmnop", CreateAuthUserRequest{
		Email:        "a@b.com",
		Password:     "password123",
		EmailConfirm: true,
	}); err != nil {
		t.Fatalf("CreateAuthUser failed: %v", err)
	}
	if lastAPIKey != "sb_secret_123" || lastAuthHeader != "" || lastMethod != http.MethodPost || lastPath != "/auth/v1/admin/users" {
		t.Fatalf("unexpected secret-key headers/req: apikey=%q auth=%q %s %s", lastAPIKey, lastAuthHeader, lastMethod, lastPath)
	}

	// Legacy JWT sends both apikey and Bearer Authorization.
	legacy := "eyJhbGciOiJIUzI1NiJ9.payload.sig"
	if err := client.DeleteAuthUser(context.Background(), legacy, "abcdefghijklmnop", "uid-1"); err != nil {
		t.Fatalf("DeleteAuthUser failed: %v", err)
	}
	if lastAPIKey != legacy || lastAuthHeader != "Bearer "+legacy || lastMethod != http.MethodDelete || lastPath != "/auth/v1/admin/users/uid-1" {
		t.Fatalf("unexpected legacy headers/req: apikey=%q auth=%q %s %s", lastAPIKey, lastAuthHeader, lastMethod, lastPath)
	}

	// 422 duplicate email maps to 409 Conflict with message preserved.
	statusToReturn = http.StatusUnprocessableEntity
	_, err = client.CreateAuthUser(context.Background(), "sb_secret_123", "abcdefghijklmnop", CreateAuthUserRequest{
		Email:        "a@b.com",
		Password:     "password123",
		EmailConfirm: true,
	})
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Status != http.StatusConflict || !strings.Contains(coded.Detail, "already been registered") {
		t.Fatalf("expected 409 CodedError, got %+v", err)
	}
}
