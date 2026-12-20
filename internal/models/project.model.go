package models

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	validSubdomainRe   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{1,61}[a-z0-9])$`)
	validSupabaseHost  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}\.supabase\.(?:co|in)$`)
	reservedSubdomains = map[string]bool{
		"www": true, "api": true, "app": true, "admin": true, "ws": true,
		"mcp": true, "preview": true, "editor": true, "dashboard": true,
		"sign-in": true, "sign-up": true, "help": true, "helppage": true,
		"static": true, "assets": true, "cdn": true, "mail": true, "webhook": true,
	}
)

var validOAuthProviders = map[string]struct{}{
	"google":        {},
	"github":        {},
	"discord":       {},
	"apple":         {},
	"facebook":      {},
	"twitter":       {},
	"linkedin_oidc": {},
}

var validSiteRoleRe = regexp.MustCompile(`^[a-z0-9_:-]{1,64}$`)

// NormalizeAllowedRoles trims, lowercases, deduplicates, and validates site role names.
func NormalizeAllowedRoles(raw []string) (StringSlice, error) {
	if len(raw) == 0 {
		return StringSlice{}, nil
	}
	if len(raw) > 20 {
		return nil, errors.New("at most 20 roles can be configured")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make(StringSlice, 0, len(raw))
	for _, entry := range raw {
		clean := strings.ToLower(strings.TrimSpace(entry))
		if clean == "" {
			continue
		}
		if !validSiteRoleRe.MatchString(clean) {
			return nil, errors.New("roles may only contain lowercase letters, numbers, _, :, or - (max 64 chars)")
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out, nil
}

func normalizeOAuthProviders(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		clean := strings.ToLower(strings.TrimSpace(entry))
		if clean == "" {
			continue
		}
		if _, ok := validOAuthProviders[clean]; !ok {
			return nil, errors.New("unsupported oauth provider: " + clean)
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

type ProjectAuthConfig struct {
	Provider                 string   `json:"provider"`
	SupabaseURL              string   `json:"supabaseUrl"`
	SupabaseAnonKey          string   `json:"supabaseAnonKey"`
	LoginPath                string   `json:"loginPath,omitempty"`
	AfterLoginPath           string   `json:"afterLoginPath,omitempty"`
	ResetPasswordPath        string   `json:"resetPasswordPath,omitempty"`
	OAuthProviders           []string `json:"oauthProviders,omitempty"`
	RequireEmailConfirmation bool     `json:"requireEmailConfirmation,omitempty"`
}

type Project struct {
	Pages         []Page         `gorm:"foreignKey:ProjectId;references:Id;constraint:OnDelete:Cascade" json:"pages,omitempty"`
	Snapshots     []Snapshot     `gorm:"foreignKey:ProjectId;references:Id;constraint:OnDelete:Cascade" json:"snapshots,omitempty"`
	Collaborators []Collaborator `gorm:"foreignKey:ProjectId;references:Id;constraint:OnDelete:Cascade" json:"collaborators,omitempty"`
	Invitations   []Invitation   `gorm:"foreignKey:ProjectId;references:Id;constraint:OnDelete:Cascade" json:"invitations,omitempty"`

	ID      string `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	Name    string `gorm:"column:Name;type:varchar(255);not null" json:"name"`
	OwnerId string `gorm:"column:OwnerId;type:varchar(255);not null" json:"ownerId"`

	Owner           User             `gorm:"foreignKey:OwnerId" json:"owner,omitempty"`
	Logic           json.RawMessage  `gorm:"column:Logic;type:jsonb" json:"logic,omitempty"`
	Styles          *json.RawMessage `gorm:"column:Styles;type:jsonb" json:"styles,omitempty"`
	Header          *json.RawMessage `gorm:"column:Header;type:jsonb" json:"header,omitempty"`
	AuthConfig      *json.RawMessage `gorm:"column:AuthConfig;type:jsonb" json:"authConfig,omitempty"`
	Description          *string    `gorm:"column:Description;type:text" json:"description,omitempty"`
	Subdomain            *string    `gorm:"column:Subdomain;type:varchar(255)" json:"subdomain,omitempty"`
	ActiveSnapshotId     *string    `gorm:"column:ActiveSnapshotId;type:varchar(255)" json:"activeSnapshotId,omitempty"`
	PublishedAt          *time.Time `gorm:"column:PublishedAt" json:"publishedAt,omitempty"`
	CustomDomain         *string    `gorm:"column:CustomDomain;type:varchar(255)" json:"customDomain,omitempty"`
	CustomDomainVerified bool       `gorm:"column:CustomDomainVerified;not null;default:false" json:"customDomainVerified"`
	CustomDomainToken    *string    `gorm:"column:CustomDomainToken;type:varchar(255)" json:"customDomainToken,omitempty"`

	Published             bool `gorm:"column:Published;not null;default:false" json:"published"`
	HasUnpublishedChanges bool `gorm:"-" json:"hasUnpublishedChanges"`

	*AuditFields

	// Owned by realtime: incremented on every committed logic update.
	LogicRevision int64 `gorm:"column:LogicRevision;not null;default:0;<-:false" json:"-"`
}

func (Project) TableName() string {
	return `public."Project"`
}

// NormalizeSubdomain validates and normalizes a subdomain label. Empty input
// returns ("", false, nil) so callers can clear an existing subdomain.
func NormalizeSubdomain(raw string) (string, bool, error) {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", false, nil
	}
	if !validSubdomainRe.MatchString(cleaned) || strings.Contains(cleaned, "--") {
		return "", false, errors.New("subdomain must be 3-63 characters using lowercase letters, numbers, and single hyphens")
	}
	if reservedSubdomains[cleaned] {
		return "", false, errors.New("this subdomain is reserved")
	}
	return cleaned, true, nil
}

var validCustomDomainRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// NormalizeCustomDomain validates and normalizes a custom domain hostname.
// Empty input returns ("", false, nil) so callers can clear an existing custom domain.
func NormalizeCustomDomain(raw string) (string, bool, error) {
	cleaned := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	cleaned = strings.TrimPrefix(cleaned, "https://")
	cleaned = strings.TrimPrefix(cleaned, "http://")
	if idx := strings.IndexByte(cleaned, '/'); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	if cleaned == "" {
		return "", false, nil
	}
	if len(cleaned) > 253 || net.ParseIP(cleaned) != nil {
		return "", false, errors.New("custom domain must be a valid hostname, not an IP address")
	}
	if cleaned == "localhost" || strings.HasSuffix(cleaned, ".localhost") || strings.HasSuffix(cleaned, ".local") || strings.HasSuffix(cleaned, ".internal") {
		return "", false, errors.New("this domain is not allowed")
	}
	if !validCustomDomainRe.MatchString(cleaned) {
		return "", false, errors.New("custom domain must be a valid domain name (e.g. shop.example.com)")
	}
	return cleaned, true, nil
}

// ComputeHasUnpublishedChanges sets HasUnpublishedChanges when a published project
// has edits newer than PublishedAt.
func (p *Project) ComputeHasUnpublishedChanges() {
	if p == nil || !p.Published {
		if p != nil {
			p.HasUnpublishedChanges = false
		}
		return
	}
	if p.PublishedAt == nil || p.AuditFields == nil {
		p.HasUnpublishedChanges = true
		return
	}
	p.HasUnpublishedChanges = p.AuditFields.UpdatedAt.After(*p.PublishedAt)
}

func validateSafeRelativePath(raw, fallback string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	if len(trimmed) > 200 || !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") || strings.ContainsAny(trimmed, "\\\r\n\t") {
		return "", errors.New("auth redirect paths must be relative paths starting with /")
	}
	return trimmed, nil
}

// IsSupabaseServiceRoleJWT reports whether key is a JWT whose role claim is service_role.
func IsSupabaseServiceRoleJWT(key string) bool {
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

// ValidateProjectAuthConfig validates and normalizes a project's Supabase Auth
// configuration. It enforces strict HTTPS Supabase hostnames (SSRF protection)
// and explicitly rejects service_role / secret keys.
func ValidateProjectAuthConfig(raw json.RawMessage) (*json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var cfg ProjectAuthConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, errors.New("invalid authConfig JSON")
	}
	cfg.Provider = strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch cfg.Provider {
	case "webbuilder":
		cfg.SupabaseURL = ""
		cfg.SupabaseAnonKey = ""
		cfg.OAuthProviders = nil
	case "supabase":
		parsedURL, err := url.Parse(strings.TrimSpace(cfg.SupabaseURL))
		if err != nil || parsedURL.Scheme != "https" || parsedURL.User != nil || parsedURL.Port() != "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
			return nil, errors.New("supabaseUrl must be a valid https://<project>.supabase.co URL without paths, ports, or credentials")
		}
		if parsedURL.Path != "" && parsedURL.Path != "/" {
			return nil, errors.New("supabaseUrl must not include a path")
		}
		host := strings.ToLower(parsedURL.Hostname())
		if !validSupabaseHost.MatchString(host) {
			return nil, errors.New("supabaseUrl must point to a *.supabase.co or *.supabase.in project")
		}
		cfg.SupabaseURL = "https://" + host

		cfg.SupabaseAnonKey = strings.TrimSpace(cfg.SupabaseAnonKey)
		if cfg.SupabaseAnonKey == "" || len(cfg.SupabaseAnonKey) > 1024 || strings.ContainsAny(cfg.SupabaseAnonKey, " \t\r\n") {
			return nil, errors.New("supabaseAnonKey is required and must not contain whitespace")
		}
		if strings.HasPrefix(cfg.SupabaseAnonKey, "sb_secret_") || IsSupabaseServiceRoleJWT(cfg.SupabaseAnonKey) {
			return nil, errors.New("do not use a Supabase secret or service_role key; use the public anon or publishable key")
		}
		oauthProviders, err := normalizeOAuthProviders(cfg.OAuthProviders)
		if err != nil {
			return nil, err
		}
		cfg.OAuthProviders = oauthProviders
	default:
		return nil, errors.New("authConfig.provider must be \"webbuilder\" or \"supabase\"")
	}

	loginPath, err := validateSafeRelativePath(cfg.LoginPath, "/login")
	if err != nil {
		return nil, err
	}
	afterLoginPath, err := validateSafeRelativePath(cfg.AfterLoginPath, "/")
	if err != nil {
		return nil, err
	}
	resetPasswordPath, err := validateSafeRelativePath(cfg.ResetPasswordPath, "/reset-password")
	if err != nil {
		return nil, err
	}
	cfg.LoginPath = loginPath
	cfg.AfterLoginPath = afterLoginPath
	cfg.ResetPasswordPath = resetPasswordPath

	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	msg := json.RawMessage(encoded)
	return &msg, nil
}
