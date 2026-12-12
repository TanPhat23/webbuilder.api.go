package supabaseint

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/security"
)

const (
	oauthStateAAD      = "supabase-oauth-state:v1"
	oauthStateTTL      = 10 * time.Minute
	tokenRefreshMargin = 60 * time.Second
)

var validProjectRefRe = regexp.MustCompile(`^[a-z0-9]{10,40}$`)

// OAuthConfig holds server-side Supabase OAuth App settings.
type OAuthConfig struct {
	ClientID       string
	ClientSecret   string
	RedirectURL    string
	APIBaseURL     string
	SitesBaseURL   string
	SiteRootDomain string
}

// ConfigFromEnv reads Supabase OAuth configuration from environment variables.
func ConfigFromEnv() OAuthConfig {
	return OAuthConfig{
		ClientID:       strings.TrimSpace(os.Getenv("SUPABASE_OAUTH_CLIENT_ID")),
		ClientSecret:   strings.TrimSpace(os.Getenv("SUPABASE_OAUTH_CLIENT_SECRET")),
		RedirectURL:    strings.TrimSpace(os.Getenv("SUPABASE_OAUTH_REDIRECT_URL")),
		APIBaseURL:     strings.TrimSpace(os.Getenv("SUPABASE_API_BASE_URL")),
		SitesBaseURL:   strings.TrimSpace(os.Getenv("SITES_BASE_URL")),
		SiteRootDomain: strings.TrimSpace(os.Getenv("SITE_ROOT_DOMAIN")),
	}
}

func (c OAuthConfig) configured() bool {
	return c.ClientID != "" && c.ClientSecret != "" && c.RedirectURL != ""
}

// ProjectLookup reads project metadata (subdomain/customDomain) for redirect URL registration.
type ProjectLookup interface {
	GetByID(ctx context.Context, projectID, userID string) (*models.Project, error)
}

// Status is the public integration status returned to the editor.
type Status struct {
	Available     bool       `json:"available"`
	Connected     bool       `json:"connected"`
	AccountHandle string     `json:"accountHandle,omitempty"`
	UpdatedAt     *time.Time `json:"updatedAt,omitempty"`
}

// ProjectSummary is a lightweight Supabase project entry for the editor dropdown.
type ProjectSummary struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId"`
	Name           string `json:"name"`
	Region         string `json:"region"`
	Status         string `json:"status"`
}

// LinkResult is returned after linking a Supabase project to a WebBuilder project.
type LinkResult struct {
	ProjectRef             string   `json:"projectRef"`
	SupabaseURL            string   `json:"supabaseUrl"`
	SupabaseAnonKey        string   `json:"supabaseAnonKey"`
	RedirectURLsConfigured []string `json:"redirectUrlsConfigured,omitempty"`
	RedirectURLWarning     string   `json:"redirectUrlWarning,omitempty"`
}

// EmailBrandingConfig is the sanitized Supabase Auth SMTP & email confirmation state.
// SMTP password is never returned.
type EmailBrandingConfig struct {
	ProjectRef               string `json:"projectRef"`
	RequireEmailConfirmation bool   `json:"requireEmailConfirmation"`
	CustomSMTPConfigured     bool   `json:"customSmtpConfigured"`
	SMTPHost                 string `json:"smtpHost"`
	SMTPPort                 string `json:"smtpPort"`
	SMTPUser                 string `json:"smtpUser"`
	SMTPAdminEmail           string `json:"smtpAdminEmail"`
	SMTPSenderName           string `json:"smtpSenderName"`
	ConfirmationSubject      string `json:"confirmationSubject"`
}

// UpdateEmailBrandingInput updates Supabase Auth email confirmation, custom SMTP, and white-label templates.
type UpdateEmailBrandingInput struct {
	ProjectRef               string `json:"projectRef"`
	RequireEmailConfirmation *bool  `json:"requireEmailConfirmation"`
	SMTPHost                 string `json:"smtpHost"`
	SMTPPort                 string `json:"smtpPort"`
	SMTPUser                 string `json:"smtpUser"`
	SMTPPass                 string `json:"smtpPass"`
	SMTPAdminEmail           string `json:"smtpAdminEmail"`
	SMTPSenderName           string `json:"smtpSenderName"`
	ConfirmationSubject      string `json:"confirmationSubject"`
	ApplyWhiteLabelTemplates *bool  `json:"applyWhiteLabelTemplates"`
}

// SupabaseUserSummary represents an end-user in Supabase's auth.users table.
type SupabaseUserSummary struct {
	ID            string   `json:"id"`
	Email         string   `json:"email"`
	Name          string   `json:"name,omitempty"`
	Roles         []string `json:"roles"`
	EmailVerified bool     `json:"emailVerified"`
	CreatedAt     string   `json:"createdAt,omitempty"`
}

// CallbackOutcome carries the result of completing an OAuth callback.
type CallbackOutcome struct {
	ReturnOrigin  string
	AccountHandle string
}

type storedTokens struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

type oauthStatePayload struct {
	Nonce        string `json:"n"`
	UserID       string `json:"u"`
	CodeVerifier string `json:"v"`
	ReturnOrigin string `json:"o,omitempty"`
	ExpiresAt    int64  `json:"e"`
}

// Service implements Supabase OAuth 2.0 + PKCE and Management API operations.
type Service struct {
	store    Store
	sealer   security.Sealer
	api      ManagementAPI
	projects ProjectLookup
	cfg      OAuthConfig
	now      func() time.Time

	replayMu   sync.Mutex
	usedNonces map[string]time.Time
}

// NewService constructs a Supabase integration Service.
func NewService(
	store Store,
	sealer security.Sealer,
	api ManagementAPI,
	projects ProjectLookup,
	cfg OAuthConfig,
) *Service {
	return &Service{
		store:      store,
		sealer:     sealer,
		api:        api,
		projects:   projects,
		cfg:        cfg,
		now:        time.Now,
		usedNonces: make(map[string]time.Time),
	}
}

func (s *Service) isAvailable() bool {
	return s != nil && s.store != nil && s.sealer != nil && s.api != nil && s.cfg.configured()
}

func tokenAAD(userID string) []byte {
	return []byte(providerName + ":" + userID)
}

func randomBase64URL(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Service) consumeNonce(nonce string, expiresAt time.Time) bool {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	now := s.now()
	for k, exp := range s.usedNonces {
		if now.After(exp) {
			delete(s.usedNonces, k)
		}
	}
	if _, seen := s.usedNonces[nonce]; seen {
		return false
	}
	s.usedNonces[nonce] = expiresAt
	return true
}

// Status reports whether Supabase OAuth is configured and whether userID has connected an account.
func (s *Service) Status(ctx context.Context, userID string) (Status, error) {
	if !s.isAvailable() {
		return Status{Available: false, Connected: false}, nil
	}
	rec, err := s.store.Get(ctx, userID, providerName)
	if err != nil {
		return Status{}, err
	}
	if rec == nil || len(rec.SecretCipher) == 0 {
		return Status{Available: true, Connected: false}, nil
	}
	handle := ""
	if rec.AccountHandle != nil {
		handle = *rec.AccountHandle
	}
	updated := rec.UpdatedAt
	return Status{
		Available:     true,
		Connected:     true,
		AccountHandle: handle,
		UpdatedAt:     &updated,
	}, nil
}

// AuthorizeURL generates a PKCE S256 + AEAD-sealed-state Supabase OAuth authorize URL.
func (s *Service) AuthorizeURL(userID, returnOrigin string) (string, error) {
	if !s.isAvailable() {
		return "", ErrUnavailable
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		return "", err
	}
	nonce, err := randomBase64URL(16)
	if err != nil {
		return "", err
	}
	payload := oauthStatePayload{
		Nonce:        nonce,
		UserID:       userID,
		CodeVerifier: verifier,
		ReturnOrigin: returnOrigin,
		ExpiresAt:    s.now().Add(oauthStateTTL).Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sealed, err := s.sealer.Seal(raw, []byte(oauthStateAAD))
	if err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(sealed)

	apiBase := strings.TrimRight(s.cfg.APIBaseURL, "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	q := url.Values{}
	q.Set("client_id", s.cfg.ClientID)
	q.Set("redirect_uri", s.cfg.RedirectURL)
	q.Set("response_type", "code")
	q.Set("code_challenge", pkceS256(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	return apiBase + "/v1/oauth/authorize?" + q.Encode(), nil
}

// ParseStateOrigin extracts the verified returnOrigin from a sealed OAuth state, even if
// the user denied consent on Supabase's screen.
func (s *Service) ParseStateOrigin(state string) string {
	if !s.isAvailable() || strings.TrimSpace(state) == "" {
		return ""
	}
	sealed, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return ""
	}
	plain, err := s.sealer.Open(sealed, []byte(oauthStateAAD))
	if err != nil {
		return ""
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return ""
	}
	return payload.ReturnOrigin
}

// CompleteCallback verifies state, exchanges the authorization code for tokens, and stores them encrypted.
func (s *Service) CompleteCallback(ctx context.Context, code, state string) (CallbackOutcome, error) {
	if !s.isAvailable() {
		return CallbackOutcome{}, ErrUnavailable
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(state) == "" {
		return CallbackOutcome{}, ErrInvalidState
	}
	sealed, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	plain, err := s.sealer.Open(sealed, []byte(oauthStateAAD))
	if err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	expiresAt := time.Unix(payload.ExpiresAt, 0)
	if payload.UserID == "" || payload.CodeVerifier == "" || payload.Nonce == "" || s.now().After(expiresAt) {
		return CallbackOutcome{}, ErrInvalidState
	}
	if !s.consumeNonce(payload.Nonce, expiresAt) {
		return CallbackOutcome{}, ErrInvalidState
	}

	tok, err := s.api.ExchangeCode(ctx, code, payload.CodeVerifier, s.cfg.RedirectURL)
	if err != nil {
		return CallbackOutcome{ReturnOrigin: payload.ReturnOrigin}, err
	}

	handle := "Supabase"
	if orgs, orgErr := s.api.ListOrganizations(ctx, tok.AccessToken); orgErr == nil && len(orgs) > 0 {
		if name := strings.TrimSpace(orgs[0].Name); name != "" {
			handle = name
		}
	}

	if err := s.saveTokens(ctx, payload.UserID, tok, handle); err != nil {
		return CallbackOutcome{ReturnOrigin: payload.ReturnOrigin}, err
	}
	return CallbackOutcome{
		ReturnOrigin:  payload.ReturnOrigin,
		AccountHandle: handle,
	}, nil
}

func (s *Service) saveTokens(ctx context.Context, userID string, tok *TokenResponse, accountHandle string) error {
	ttl := time.Duration(tok.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	st := storedTokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    s.now().Add(ttl),
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	cipher, err := s.sealer.Seal(raw, tokenAAD(userID))
	if err != nil {
		return err
	}
	now := s.now()
	var handlePtr *string
	if strings.TrimSpace(accountHandle) != "" {
		h := strings.TrimSpace(accountHandle)
		handlePtr = &h
	}
	return s.store.Upsert(ctx, &models.UserIntegration{
		Id:            uuid.NewString(),
		UserId:        userID,
		Provider:      providerName,
		SecretCipher:  cipher,
		AccountHandle: handlePtr,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
}

func (s *Service) validAccessToken(ctx context.Context, userID string) (string, error) {
	if !s.isAvailable() {
		return "", ErrUnavailable
	}
	rec, err := s.store.Get(ctx, userID, providerName)
	if err != nil {
		return "", err
	}
	if rec == nil || len(rec.SecretCipher) == 0 {
		return "", ErrNotConnected
	}
	plain, err := s.sealer.Open(rec.SecretCipher, tokenAAD(userID))
	if err != nil {
		return "", ErrTokenExpired
	}
	var st storedTokens
	if err := json.Unmarshal(plain, &st); err != nil || st.AccessToken == "" {
		return "", ErrTokenExpired
	}
	if s.now().Add(tokenRefreshMargin).Before(st.ExpiresAt) {
		return st.AccessToken, nil
	}
	if st.RefreshToken == "" {
		return "", ErrTokenExpired
	}
	refreshed, err := s.api.RefreshToken(ctx, st.RefreshToken)
	if err != nil {
		return "", err
	}
	if refreshed.RefreshToken == "" {
		refreshed.RefreshToken = st.RefreshToken
	}
	handle := ""
	if rec.AccountHandle != nil {
		handle = *rec.AccountHandle
	}
	if err := s.saveTokens(ctx, userID, refreshed, handle); err != nil {
		return "", err
	}
	return refreshed.AccessToken, nil
}

// Disconnect removes the user's stored Supabase OAuth tokens.
func (s *Service) Disconnect(ctx context.Context, userID string) error {
	if !s.isAvailable() {
		return ErrUnavailable
	}
	return s.store.Delete(ctx, userID, providerName)
}

// ListProjects returns the user's Supabase projects via the Management API.
func (s *Service) ListProjects(ctx context.Context, userID string) ([]ProjectSummary, error) {
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	projects, err := s.api.ListProjects(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectSummary, 0, len(projects))
	for _, p := range projects {
		out = append(out, ProjectSummary{
			ID:             p.ID,
			OrganizationID: p.OrganizationID,
			Name:           p.Name,
			Region:         p.Region,
			Status:         p.Status,
		})
	}
	return out, nil
}

func isServiceRoleJWT(key string) bool {
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false
	}
	role, _ := claims["role"].(string)
	return strings.EqualFold(role, "service_role")
}

func isSafePublicKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.HasPrefix(trimmed, "sb_secret_") || isServiceRoleJWT(trimmed) {
		return false
	}
	return true
}

func pickPublicAPIKey(keys []APIKey) string {
	// Prefer modern publishable key when available.
	for _, k := range keys {
		val := strings.TrimSpace(k.APIKey)
		if strings.HasPrefix(val, "sb_publishable_") && isSafePublicKey(val) {
			return val
		}
	}
	// Fall back to legacy anon key.
	for _, k := range keys {
		if strings.EqualFold(strings.TrimSpace(k.Name), "anon") && isSafePublicKey(k.APIKey) {
			return strings.TrimSpace(k.APIKey)
		}
	}
	return ""
}

func (s *Service) primarySiteOrigin(project *models.Project) string {
	if project != nil {
		if project.CustomDomain != nil && strings.TrimSpace(*project.CustomDomain) != "" {
			return "https://" + strings.TrimSpace(*project.CustomDomain)
		}
		if project.Subdomain != nil && strings.TrimSpace(*project.Subdomain) != "" {
			root := strings.TrimPrefix(strings.TrimSpace(s.cfg.SiteRootDomain), ".")
			if root == "" && strings.TrimSpace(s.cfg.SitesBaseURL) != "" {
				if parsed, err := url.Parse(strings.TrimSpace(s.cfg.SitesBaseURL)); err == nil && parsed.Hostname() != "" {
					root = parsed.Hostname()
				}
			}
			if root != "" {
				return "https://" + strings.TrimSpace(*project.Subdomain) + "." + root
			}
		}
	}
	return strings.TrimRight(strings.TrimSpace(s.cfg.SitesBaseURL), "/")
}

func isDefaultLocalhostSiteURL(siteURL string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(siteURL))
	return trimmed == "" || strings.HasPrefix(trimmed, "http://localhost") || strings.HasPrefix(trimmed, "http://127.0.0.1")
}

func (s *Service) buildCallbackURLs(project *models.Project) []string {
	var urls []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		if _, exists := seen[u]; exists {
			return
		}
		seen[u] = struct{}{}
		urls = append(urls, u)
	}
	addOrigin := func(origin string) {
		clean := strings.TrimRight(strings.TrimSpace(origin), "/")
		if clean == "" {
			return
		}
		add(clean + "/api/site-auth/callback")
		add(clean + "/api/site-auth/callback**")
	}

	if base := strings.TrimRight(s.cfg.SitesBaseURL, "/"); base != "" {
		addOrigin(base)
	}
	if project != nil {
		if project.Subdomain != nil && strings.TrimSpace(*project.Subdomain) != "" {
			root := strings.TrimPrefix(strings.TrimSpace(s.cfg.SiteRootDomain), ".")
			if root == "" && strings.TrimSpace(s.cfg.SitesBaseURL) != "" {
				if parsed, err := url.Parse(strings.TrimSpace(s.cfg.SitesBaseURL)); err == nil && parsed.Hostname() != "" {
					root = parsed.Hostname()
				}
			}
			if root != "" {
				addOrigin("https://" + strings.TrimSpace(*project.Subdomain) + "." + root)
			}
		}
		if project.CustomDomain != nil && strings.TrimSpace(*project.CustomDomain) != "" {
			addOrigin("https://" + strings.TrimSpace(*project.CustomDomain))
		}
	}
	return urls
}

func mergeURIAllowList(existing string, additions []string) (string, bool) {
	seen := make(map[string]struct{})
	var items []string
	for _, part := range strings.Split(existing, ",") {
		clean := strings.TrimSpace(part)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		items = append(items, clean)
	}
	changed := false
	for _, add := range additions {
		clean := strings.TrimSpace(add)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		items = append(items, clean)
		changed = true
	}
	return strings.Join(items, ","), changed
}

// LinkProject fetches the public anon/publishable key for projectRef and optionally
// adds the WebBuilder site's auth callback URLs to Supabase's redirect allow-list.
func (s *Service) LinkProject(
	ctx context.Context,
	userID, projectID, projectRef string,
	configureRedirects bool,
) (LinkResult, error) {
	ref := strings.ToLower(strings.TrimSpace(projectRef))
	if !validProjectRefRe.MatchString(ref) {
		return LinkResult{}, ErrInvalidProjectRef
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return LinkResult{}, err
	}

	keys, err := s.api.GetAPIKeys(ctx, accessToken, ref)
	if err != nil {
		return LinkResult{}, err
	}
	publicKey := pickPublicAPIKey(keys)
	if publicKey == "" {
		return LinkResult{}, ErrNoPublicKey
	}

	result := LinkResult{
		ProjectRef:      ref,
		SupabaseURL:     "https://" + ref + ".supabase.co",
		SupabaseAnonKey: publicKey,
	}

	if configureRedirects {
		var project *models.Project
		if s.projects != nil && projectID != "" {
			if p, lookupErr := s.projects.GetByID(ctx, projectID, userID); lookupErr == nil {
				project = p
			}
		}
		callbackURLs := s.buildCallbackURLs(project)
		if len(callbackURLs) > 0 {
			authCfg, cfgErr := s.api.GetAuthConfig(ctx, accessToken, ref)
			if cfgErr != nil {
				result.RedirectURLWarning = "Linked project keys, but could not read Supabase Auth redirect URLs."
			} else {
				merged, changed := mergeURIAllowList(authCfg.URIAllowList, callbackURLs)
				patch := map[string]any{}
				if changed {
					patch["uri_allow_list"] = merged
				}
				if primaryOrigin := s.primarySiteOrigin(project); primaryOrigin != "" && isDefaultLocalhostSiteURL(authCfg.SiteURL) {
					patch["site_url"] = primaryOrigin
				}
				if len(patch) == 0 {
					result.RedirectURLsConfigured = callbackURLs
				} else if updErr := s.api.PatchAuthConfig(ctx, accessToken, ref, patch); updErr != nil {
					if errors.Is(updErr, ErrTokenExpired) {
						result.RedirectURLWarning = "Linked project keys, but token expired while updating redirect URLs."
					} else {
						result.RedirectURLWarning = "Linked project keys, but could not update Supabase Auth redirect URLs automatically."
					}
				} else {
					result.RedirectURLsConfigured = callbackURLs
				}
			}
		}
	}

	return result, nil
}

func extractSupabaseRefFromProject(project *models.Project) string {
	if project == nil || project.AuthConfig == nil {
		return ""
	}
	var cfg models.ProjectAuthConfig
	if err := json.Unmarshal(*project.AuthConfig, &cfg); err != nil {
		return ""
	}
	parsed, err := url.Parse(strings.TrimSpace(cfg.SupabaseURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	idx := strings.IndexByte(host, '.')
	if idx <= 0 {
		return ""
	}
	ref := host[:idx]
	if !validProjectRefRe.MatchString(ref) {
		return ""
	}
	return ref
}

func whiteLabelEmailTemplate(brand, heading, bodyCopy, ctaLabel string) string {
	safeBrand := html.EscapeString(brand)
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<body style="margin:0;padding:24px;background-color:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#18181b;">
  <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="max-width:520px;margin:0 auto;background:#ffffff;border-radius:12px;border:1px solid #e4e4e7;overflow:hidden;">
    <tr>
      <td style="padding:32px 28px;">
        <h1 style="margin:0 0 12px;font-size:20px;font-weight:600;color:#09090b;">%s</h1>
        <p style="margin:0 0 20px;font-size:14px;line-height:1.6;color:#3f3f46;">%s</p>
        <p style="margin:0 0 24px;">
          <a href="{{ .ConfirmationURL }}" style="display:inline-block;background-color:#18181b;color:#ffffff;font-size:14px;font-weight:500;text-decoration:none;padding:10px 20px;border-radius:8px;">%s</a>
        </p>
        <p style="margin:0;font-size:12px;line-height:1.5;color:#71717a;">
          If you did not request this email from %s, you can safely ignore it.
        </p>
      </td>
    </tr>
  </table>
</body>
</html>`, heading, bodyCopy, ctaLabel, safeBrand)
}

func (s *Service) resolveProjectAndRef(ctx context.Context, userID, projectID, explicitRef string) (*models.Project, string, error) {
	var project *models.Project
	if s.projects != nil && projectID != "" {
		if p, err := s.projects.GetByID(ctx, projectID, userID); err == nil {
			project = p
		}
	}
	ref := strings.ToLower(strings.TrimSpace(explicitRef))
	if ref == "" {
		ref = extractSupabaseRefFromProject(project)
	}
	if !validProjectRefRe.MatchString(ref) {
		return project, "", ErrInvalidProjectRef
	}
	return project, ref, nil
}

// GetEmailBranding reads the current email confirmation and custom SMTP settings from Supabase Auth.
func (s *Service) GetEmailBranding(ctx context.Context, userID, projectID, explicitRef string) (EmailBrandingConfig, error) {
	project, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	authCfg, err := s.api.GetAuthConfig(ctx, accessToken, ref)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	senderName := strings.TrimSpace(authCfg.SMTPSenderName)
	if senderName == "" && project != nil {
		senderName = strings.TrimSpace(project.Name)
	}
	subject := strings.TrimSpace(authCfg.MailerSubjectsConfirmation)
	if subject == "" && senderName != "" {
		subject = fmt.Sprintf("Confirm your email for %s", senderName)
	}
	return EmailBrandingConfig{
		ProjectRef:               ref,
		RequireEmailConfirmation: !authCfg.MailerAutoconfirm,
		CustomSMTPConfigured:     strings.TrimSpace(authCfg.SMTPHost) != "",
		SMTPHost:                 strings.TrimSpace(authCfg.SMTPHost),
		SMTPPort:                 strings.TrimSpace(authCfg.SMTPPort),
		SMTPUser:                 strings.TrimSpace(authCfg.SMTPUser),
		SMTPAdminEmail:           strings.TrimSpace(authCfg.SMTPAdminEmail),
		SMTPSenderName:           senderName,
		ConfirmationSubject:      subject,
	}, nil
}

// UpdateEmailBranding configures Supabase Auth email confirmation, custom SMTP, and white-label templates.
func (s *Service) UpdateEmailBranding(ctx context.Context, userID, projectID string, in UpdateEmailBrandingInput) (EmailBrandingConfig, error) {
	project, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, in.ProjectRef)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return EmailBrandingConfig{}, err
	}

	basePatch := map[string]any{}
	if in.RequireEmailConfirmation != nil {
		basePatch["mailer_autoconfirm"] = !*in.RequireEmailConfirmation
	}

	smtpHost := strings.TrimSpace(in.SMTPHost)
	smtpPort := strings.TrimSpace(in.SMTPPort)
	smtpUser := strings.TrimSpace(in.SMTPUser)
	smtpAdminEmail := strings.TrimSpace(in.SMTPAdminEmail)
	smtpSenderName := strings.TrimSpace(in.SMTPSenderName)
	if smtpSenderName == "" && project != nil {
		smtpSenderName = strings.TrimSpace(project.Name)
	}

	if smtpHost != "" {
		if len(smtpHost) > 255 || strings.ContainsAny(smtpHost, " \t\r\n") {
			return EmailBrandingConfig{}, &CodedError{
				Status: 400,
				Code:   "invalid_smtp_host",
				Detail: "SMTP host must be a valid hostname.",
			}
		}
		if smtpPort == "" {
			smtpPort = "587"
		}
		portNum, convErr := strconv.Atoi(smtpPort)
		if convErr != nil || portNum < 1 || portNum > 65535 {
			return EmailBrandingConfig{}, &CodedError{
				Status: 400,
				Code:   "invalid_smtp_port",
				Detail: "SMTP port must be a number between 1 and 65535.",
			}
		}
		if smtpAdminEmail == "" || !strings.Contains(smtpAdminEmail, "@") || len(smtpAdminEmail) > 320 {
			return EmailBrandingConfig{}, &CodedError{
				Status: 400,
				Code:   "invalid_smtp_admin_email",
				Detail: "Sender email address is required when configuring custom SMTP.",
			}
		}
		basePatch["smtp_host"] = smtpHost
		basePatch["smtp_port"] = strconv.Itoa(portNum)
		basePatch["smtp_user"] = smtpUser
		basePatch["smtp_admin_email"] = smtpAdminEmail
		if smtpSenderName != "" {
			basePatch["smtp_sender_name"] = smtpSenderName
		}
		if in.SMTPPass != "" {
			basePatch["smtp_pass"] = in.SMTPPass
		}
	}

	if len(basePatch) > 0 {
		if err := s.api.PatchAuthConfig(ctx, accessToken, ref, basePatch); err != nil {
			return EmailBrandingConfig{}, err
		}
	}

	// Supabase Free tier only allows modifying email templates/subjects once Custom SMTP is configured.
	// Check whether Custom SMTP is now configured (either just provided or already present on the project).
	hasCustomSMTP := smtpHost != ""
	if !hasCustomSMTP {
		if existing, getErr := s.api.GetAuthConfig(ctx, accessToken, ref); getErr == nil && existing != nil {
			hasCustomSMTP = strings.TrimSpace(existing.SMTPHost) != ""
		}
	}

	applyTemplates := true
	if in.ApplyWhiteLabelTemplates != nil {
		applyTemplates = *in.ApplyWhiteLabelTemplates
	}
	if hasCustomSMTP && applyTemplates {
		brand := smtpSenderName
		if brand == "" {
			brand = "your account"
		}
		confirmSubject := strings.TrimSpace(in.ConfirmationSubject)
		if confirmSubject == "" {
			confirmSubject = fmt.Sprintf("Confirm your email for %s", brand)
		}
		safeBrand := html.EscapeString(brand)
		templatePatch := map[string]any{
			"mailer_subjects_confirmation": confirmSubject,
			"mailer_templates_confirmation_content": whiteLabelEmailTemplate(
				brand,
				"Confirm your email address",
				fmt.Sprintf("Thanks for signing up for <strong>%s</strong>. Click the button below to confirm your email address.", safeBrand),
				"Confirm email address",
			),
			"mailer_subjects_recovery": fmt.Sprintf("Reset your password for %s", brand),
			"mailer_templates_recovery_content": whiteLabelEmailTemplate(
				brand,
				"Reset your password",
				fmt.Sprintf("We received a request to reset your password for <strong>%s</strong>. Click the button below to choose a new password.", safeBrand),
				"Reset password",
			),
			"mailer_subjects_magic_link": fmt.Sprintf("Your sign-in link for %s", brand),
			"mailer_templates_magic_link_content": whiteLabelEmailTemplate(
				brand,
				"Sign in to "+safeBrand,
				fmt.Sprintf("Click the button below to sign in to <strong>%s</strong>.", safeBrand),
				"Sign in",
			),
		}
		if err := s.api.PatchAuthConfig(ctx, accessToken, ref, templatePatch); err != nil {
			return EmailBrandingConfig{}, err
		}
	}

	return s.GetEmailBranding(ctx, userID, projectID, ref)
}

func extractRolesFromAppMetadata(raw any) []string {
	var meta map[string]any
	switch v := raw.(type) {
	case map[string]any:
		meta = v
	case string:
		if strings.TrimSpace(v) != "" {
			_ = json.Unmarshal([]byte(v), &meta)
		}
	}
	var candidates []string
	if meta != nil {
		if r, ok := meta["role"].(string); ok && strings.TrimSpace(r) != "" {
			candidates = append(candidates, r)
		}
		if list, ok := meta["roles"].([]any); ok {
			for _, item := range list {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					candidates = append(candidates, s)
				}
			}
		}
	}
	normalized, err := models.NormalizeAllowedRoles(candidates)
	if err != nil || len(normalized) == 0 {
		return []string{"customer"}
	}
	return []string(normalized)
}

func parseSupabaseUserRow(row map[string]any) SupabaseUserSummary {
	str := func(k string) string {
		if v, ok := row[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	verified, _ := row["email_verified"].(bool)
	return SupabaseUserSummary{
		ID:            str("id"),
		Email:         str("email"),
		Name:          str("name"),
		Roles:         extractRolesFromAppMetadata(row["app_metadata"]),
		EmailVerified: verified,
		CreatedAt:     str("created_at"),
	}
}

// ListSupabaseUsers lists up to 200 users from auth.users in the linked Supabase project.
func (s *Service) ListSupabaseUsers(ctx context.Context, userID, projectID, explicitRef string) ([]SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return nil, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	const query = `SELECT
  id::text AS id,
  COALESCE(email, '') AS email,
  COALESCE(raw_user_meta_data->>'full_name', raw_user_meta_data->>'name', '') AS name,
  COALESCE(raw_app_meta_data, '{}'::jsonb) AS app_metadata,
  email_confirmed_at IS NOT NULL AS email_verified,
  created_at::text AS created_at
FROM auth.users
ORDER BY created_at DESC
LIMIT 200;`
	rows, err := s.api.RunSQL(ctx, accessToken, ref, query)
	if err != nil {
		return nil, err
	}
	out := make([]SupabaseUserSummary, 0, len(rows))
	for _, row := range rows {
		u := parseSupabaseUserRow(row)
		if u.ID != "" {
			out = append(out, u)
		}
	}
	return out, nil
}

// UpdateSupabaseUserRoles updates raw_app_meta_data.roles and raw_app_meta_data.role for a user in auth.users.
func (s *Service) UpdateSupabaseUserRoles(
	ctx context.Context,
	userID, projectID, explicitRef, targetUserID string,
	rawRoles []string,
) (SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	parsedUID, err := uuid.Parse(strings.TrimSpace(targetUserID))
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_user_id",
			Detail: "Invalid Supabase user ID.",
		}
	}
	normalized, err := models.NormalizeAllowedRoles(rawRoles)
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_roles",
			Detail: err.Error(),
		}
	}
	roles := []string(normalized)
	if len(roles) == 0 {
		roles = []string{"customer"}
	}
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	primaryRole := roles[0]

	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	// Both parsedUID (strict UUID) and roles (strict ^[a-z0-9_:-]{1,64}$) cannot contain quotes or SQL metacharacters.
	query := fmt.Sprintf(`UPDATE auth.users
SET raw_app_meta_data = COALESCE(raw_app_meta_data, '{}'::jsonb)
  || jsonb_build_object('roles', '%s'::jsonb, 'role', '%s'::text),
    updated_at = NOW()
WHERE id = '%s'::uuid
RETURNING
  id::text AS id,
  COALESCE(email, '') AS email,
  COALESCE(raw_user_meta_data->>'full_name', raw_user_meta_data->>'name', '') AS name,
  COALESCE(raw_app_meta_data, '{}'::jsonb) AS app_metadata,
  email_confirmed_at IS NOT NULL AS email_verified,
  created_at::text AS created_at;`, string(rolesJSON), primaryRole, parsedUID.String())

	rows, err := s.api.RunSQL(ctx, accessToken, ref, query)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	if len(rows) == 0 {
		return SupabaseUserSummary{}, &CodedError{
			Status: 404,
			Code:   "user_not_found",
			Detail: "Supabase user not found.",
		}
	}
	return parseSupabaseUserRow(rows[0]), nil
}
