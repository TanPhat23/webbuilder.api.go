package platformauth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"

	"my-go-app/internal/auth"
)

const (
	minSessionSecretBytes = 32
	defaultEditorBaseURL  = "http://localhost:3000"
)

// Config holds all Zitadel OIDC BFF, Login V2, and cookie-encryption settings
// owned exclusively by the Go backend.
type Config struct {
	Issuer                string
	ClientID              string
	ClientSecret          string
	ProjectID             string
	Scopes                string
	RedirectURI           string
	PostLogoutRedirectURI string
	EditorBaseURL         string
	AllowedOrigins        map[string]struct{}
	LoginServiceToken     string
	LoginOrgID            string
	SessionSecret         []byte
	IsProd                bool
}

var (
	devSecretMu sync.Mutex
	devSecret   []byte
	warnedDev   bool
)

// LoadConfigFromEnv loads platform auth settings from environment variables.
// Missing OIDC/session variables do not panic so startup remains safe while
// environment variables are migrated; handlers respond 503 until configured.
func LoadConfigFromEnv() Config {
	isProd := auth.IsProdEnv()
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv("ZITADEL_ISSUER")), "/")
	clientID := strings.TrimSpace(os.Getenv("ZITADEL_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("ZITADEL_CLIENT_SECRET"))
	projectID := strings.TrimSpace(os.Getenv("ZITADEL_PROJECT_ID"))
	editorBase := normalizeOrigin(firstNonEmpty(
		os.Getenv("EDITOR_BASE_URL"),
		os.Getenv("BASE_URL"),
		firstAllowedOrigin(os.Getenv("ALLOWED_ORIGINS")),
		defaultEditorBaseURL,
	))
	if editorBase == "" {
		editorBase = defaultEditorBaseURL
	}

	scopes := strings.TrimSpace(os.Getenv("ZITADEL_SCOPES"))
	if scopes == "" {
		if projectID != "" {
			scopes = "openid profile email offline_access urn:zitadel:iam:org:project:id:" + projectID + ":aud"
		} else {
			scopes = "openid profile email offline_access"
		}
	}

	redirectURI := strings.TrimSpace(os.Getenv("ZITADEL_REDIRECT_URI"))
	if redirectURI == "" {
		redirectURI = editorBase + "/api/auth/callback"
	}

	postLogout := strings.TrimSpace(os.Getenv("ZITADEL_POST_LOGOUT_REDIRECT_URI"))
	if postLogout == "" {
		postLogout = editorBase + "/"
	}

	allowed := make(map[string]struct{})
	if editorBase != "" {
		allowed[editorBase] = struct{}{}
	}
	for _, raw := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o := normalizeOrigin(raw); o != "" {
			allowed[o] = struct{}{}
		}
	}

	var sessionSecret []byte
	rawSecret := strings.TrimSpace(os.Getenv("SESSION_SECRET"))
	if len(rawSecret) >= minSessionSecretBytes {
		sessionSecret = []byte(rawSecret)
	} else if !isProd {
		sessionSecret = getOrCreateDevSecret()
	} else if rawSecret != "" {
		log.Printf("Warning: SESSION_SECRET is shorter than %d bytes; platform auth cookies disabled", minSessionSecretBytes)
	}

	return Config{
		Issuer:                issuer,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		ProjectID:             projectID,
		Scopes:                scopes,
		RedirectURI:           redirectURI,
		PostLogoutRedirectURI: postLogout,
		EditorBaseURL:         editorBase,
		AllowedOrigins:        allowed,
		LoginServiceToken:     strings.TrimSpace(os.Getenv("ZITADEL_LOGIN_SERVICE_TOKEN")),
		LoginOrgID:            strings.TrimSpace(os.Getenv("ZITADEL_LOGIN_ORG_ID")),
		SessionSecret:         sessionSecret,
		IsProd:                isProd,
	}
}

// IsOIDCReady reports whether OIDC authorization code + session cookies are configured.
func (c Config) IsOIDCReady() bool {
	return c.Issuer != "" && c.ClientID != "" && len(c.SessionSecret) >= minSessionSecretBytes
}

// IsCustomLoginEnabled reports whether Zitadel Login V2 APIs can be called.
func (c Config) IsCustomLoginEnabled() bool {
	return c.IsOIDCReady() && c.LoginServiceToken != ""
}

// ValidateOrigin checks whether an Origin or Referer header belongs to an allowed editor origin.
func (c Config) ValidateOrigin(originHeader, refererHeader string) bool {
	if trimmed := strings.TrimSpace(originHeader); trimmed != "" {
		o := normalizeOrigin(trimmed)
		if o == "" {
			return false
		}
		_, ok := c.AllowedOrigins[o]
		return ok
	}
	if trimmed := strings.TrimSpace(refererHeader); trimmed != "" {
		o := normalizeOrigin(trimmed)
		if o == "" {
			return false
		}
		_, ok := c.AllowedOrigins[o]
		return ok
	}
	return false
}

func (c Config) validateReady() error {
	if c.Issuer == "" {
		return errors.New("ZITADEL_ISSUER is not configured")
	}
	if c.ClientID == "" {
		return errors.New("ZITADEL_CLIENT_ID is not configured")
	}
	if len(c.SessionSecret) < minSessionSecretBytes {
		return errors.New("SESSION_SECRET must be at least 32 bytes")
	}
	return nil
}

func getOrCreateDevSecret() []byte {
	devSecretMu.Lock()
	defer devSecretMu.Unlock()
	if len(devSecret) == 0 {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			panic("platformauth: failed to generate dev session secret: " + err.Error())
		}
		devSecret = []byte(base64.RawURLEncoding.EncodeToString(buf))
		if !warnedDev {
			warnedDev = true
			log.Println("[platformauth] SESSION_SECRET not set; using ephemeral development key")
		}
	}
	return devSecret
}

func normalizeOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + strings.ToLower(u.Host)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func firstAllowedOrigin(csv string) string {
	for _, part := range strings.Split(csv, ",") {
		if t := strings.TrimSpace(part); t != "" {
			return t
		}
	}
	return ""
}
