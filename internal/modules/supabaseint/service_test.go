package supabaseint

import (
	"context"
	"crypto/rand"
	"errors"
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

	// 9b. Supabase Users & Roles (RBAC).
	api.sqlRows = []map[string]any{
		{
			"id":             "11111111-1111-4111-8111-111111111111",
			"email":          "alice@example.com",
			"name":           "Alice",
			"app_metadata":   map[string]any{"roles": []any{"admin", "customer"}, "role": "admin"},
			"email_verified": true,
			"created_at":     "2026-12-12T10:00:00Z",
		},
	}
	sbUsers, err := svc.ListSupabaseUsers(ctx, "user-1", "proj-1", "abcdefghijklmnop")
	if err != nil || len(sbUsers) != 1 || sbUsers[0].Email != "alice@example.com" || len(sbUsers[0].Roles) != 2 {
		t.Fatalf("unexpected ListSupabaseUsers: %+v err=%v", sbUsers, err)
	}
	updatedUser, err := svc.UpdateSupabaseUserRoles(ctx, "user-1", "proj-1", "abcdefghijklmnop", "11111111-1111-4111-8111-111111111111", []string{"admin", "staff"})
	if err != nil || updatedUser.ID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("UpdateSupabaseUserRoles failed: %+v err=%v", updatedUser, err)
	}
	if !strings.Contains(api.lastSQL, `["admin","staff"]`) {
		t.Fatalf("expected roles JSON in SQL, got %q", api.lastSQL)
	}
	if _, err := svc.UpdateSupabaseUserRoles(ctx, "user-1", "proj-1", "abcdefghijklmnop", "not-a-uuid", []string{"admin"}); err == nil {
		t.Fatalf("expected error for invalid UUID")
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
