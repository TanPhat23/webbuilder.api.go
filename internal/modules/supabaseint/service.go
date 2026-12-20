package supabaseint

import (
	"context"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/security"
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

// Disconnect removes the user's stored Supabase OAuth tokens.
func (s *Service) Disconnect(ctx context.Context, userID string) error {
	if !s.isAvailable() {
		return ErrUnavailable
	}
	return s.store.Delete(ctx, userID, providerName)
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
