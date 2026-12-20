package auth

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// Config holds Zitadel OIDC verification settings.
type Config struct {
	Issuer      string
	Audiences   []string
	JWKSURL     string
	UserInfoURL string
}

// IsProdEnv reports whether ENV, RAILWAY_ENVIRONMENT, or RAILWAY_ENVIRONMENT_NAME
// designates a deployed production or staging runtime.
func IsProdEnv() bool {
	for _, key := range []string{"ENV", "RAILWAY_ENVIRONMENT", "RAILWAY_ENVIRONMENT_NAME"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "production", "prod", "staging":
			return true
		}
	}
	return false
}

// ValidateAuthEnv checks auth environment configuration at process startup.
// TEST_AUTH_BYPASS is restricted to test, local, and development environments.
// ZITADEL_ISSUER and ZITADEL_AUDIENCE are required in production/staging.
func ValidateAuthEnv() error {
	env := strings.ToLower(strings.TrimSpace(os.Getenv("ENV")))
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TEST_AUTH_BYPASS")), "true") {
		if IsProdEnv() {
			return errors.New("TEST_AUTH_BYPASS is forbidden in production/staging")
		}
		switch env {
		case "test", "local", "development":
		default:
			return errors.New("TEST_AUTH_BYPASS is only allowed when ENV is test, local, or development")
		}
	}

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		return err
	}

	if IsProdEnv() {
		if cfg.Issuer == "" {
			return errors.New("ZITADEL_ISSUER is required in production/staging")
		}
		if len(cfg.Audiences) == 0 {
			return errors.New("ZITADEL_AUDIENCE is required in production/staging")
		}
		if err := validateEndpointURL("ZITADEL_ISSUER", cfg.Issuer, true); err != nil {
			return err
		}
		if err := validateEndpointURL("ZITADEL_JWKS_URL", cfg.JWKSURL, true); err != nil {
			return err
		}
		if err := validateEndpointURL("ZITADEL_USERINFO_URL", cfg.UserInfoURL, true); err != nil {
			return err
		}
		return nil
	}

	if cfg.Issuer != "" {
		if err := validateEndpointURL("ZITADEL_ISSUER", cfg.Issuer, false); err != nil {
			return err
		}
	}
	if cfg.JWKSURL != "" {
		if err := validateEndpointURL("ZITADEL_JWKS_URL", cfg.JWKSURL, false); err != nil {
			return err
		}
	}
	if cfg.UserInfoURL != "" {
		if err := validateEndpointURL("ZITADEL_USERINFO_URL", cfg.UserInfoURL, false); err != nil {
			return err
		}
	}
	return nil
}

// IsTestBypassAllowed reports whether TEST_AUTH_BYPASS=true is currently permitted.
func IsTestBypassAllowed() bool {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("TEST_AUTH_BYPASS")), "true") || IsProdEnv() {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENV"))) {
	case "test", "local", "development":
		return true
	default:
		return false
	}
}

// LoadConfigFromEnv reads Zitadel OIDC settings from environment variables.
func LoadConfigFromEnv() (Config, error) {
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv("ZITADEL_ISSUER")), "/")
	audiences := parseCSV(os.Getenv("ZITADEL_AUDIENCE"))

	jwksURL := strings.TrimSpace(os.Getenv("ZITADEL_JWKS_URL"))
	if jwksURL == "" && issuer != "" {
		jwksURL = issuer + "/oauth/v2/keys"
	}

	userInfoURL := strings.TrimSpace(os.Getenv("ZITADEL_USERINFO_URL"))
	if userInfoURL == "" && issuer != "" {
		userInfoURL = issuer + "/oidc/v1/userinfo"
	}

	return Config{
		Issuer:      issuer,
		Audiences:   audiences,
		JWKSURL:     jwksURL,
		UserInfoURL: userInfoURL,
	}, nil
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func validateEndpointURL(name, raw string, requireHTTPS bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s must be a valid URL", name)
	}
	scheme := strings.ToLower(u.Scheme)
	if requireHTTPS {
		if scheme != "https" {
			return fmt.Errorf("%s must use https in production/staging", name)
		}
		return nil
	}
	if scheme != "https" && scheme != "http" {
		return fmt.Errorf("%s must use http or https", name)
	}
	return nil
}
