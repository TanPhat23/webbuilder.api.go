package siteauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"my-go-app/internal/models"
)

const (
	HeaderSiteUserAssertion  = "X-Site-User-Assertion"
	HeaderSiteAuthToken      = "X-Site-Auth-Token"
	HeaderSiteInternalSecret = "X-Site-Internal-Secret"
	maxAssertionSkewSeconds  = 300
	maxSupabaseBodyBytes     = 1 << 20
)

var (
	ErrInvalidSiteAuth = errors.New("invalid site visitor authentication")
)

type SiteVisitor struct {
	UserID    string   `json:"userId"`
	ProjectID string   `json:"projectId"`
	Roles     []string `json:"roles,omitempty"`
}

type assertionPayload struct {
	ProjectID string   `json:"projectId"`
	UserID    string   `json:"userId"`
	Roles     []string `json:"roles,omitempty"`
	Exp       int64    `json:"exp"`
}

func ResolveInternalSecret() string {
	if s := strings.TrimSpace(os.Getenv("SITE_AUTH_INTERNAL_SECRET")); s != "" {
		return s
	}
	return strings.TrimSpace(os.Getenv("PREVIEW_INTERNAL_SECRET"))
}

// HasValidInternalSecret checks candidate against ResolveInternalSecret in constant time.
func HasValidInternalSecret(candidate string) bool {
	secret := ResolveInternalSecret()
	provided := strings.TrimSpace(candidate)
	if secret == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) == 1
}

func SignAssertion(visitor SiteVisitor, secret string, ttl time.Duration, now time.Time) (string, error) {
	if strings.TrimSpace(secret) == "" || visitor.UserID == "" || visitor.ProjectID == "" {
		return "", errors.New("secret, projectId, and userId are required")
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	payloadBytes, err := json.Marshal(assertionPayload{
		ProjectID: visitor.ProjectID,
		UserID:    visitor.UserID,
		Roles:     normalizeVisitorRoles(visitor.Roles),
		Exp:       now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(encodedPayload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedPayload + "." + sig, nil
}

func VerifyAssertion(token, expectedProjectID, secret string, now time.Time) (*SiteVisitor, bool) {
	if strings.TrimSpace(secret) == "" || expectedProjectID == "" || token == "" {
		return nil, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, false
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expectedSig) {
		return nil, false
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var payload assertionPayload
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return nil, false
	}
	if payload.UserID == "" || payload.ProjectID != expectedProjectID {
		return nil, false
	}
	nowUnix := now.Unix()
	if payload.Exp < nowUnix || payload.Exp > nowUnix+maxAssertionSkewSeconds {
		return nil, false
	}

	return &SiteVisitor{
		UserID:    payload.UserID,
		ProjectID: payload.ProjectID,
		Roles:     normalizeVisitorRoles(payload.Roles),
	}, true
}

func VerifySupabaseToken(
	ctx context.Context,
	cfg *models.ProjectAuthConfig,
	accessToken, expectedProjectID string,
	client *http.Client,
) (*SiteVisitor, error) {
	if cfg == nil || cfg.SupabaseURL == "" || cfg.SupabaseAnonKey == "" || strings.TrimSpace(accessToken) == "" {
		return nil, ErrInvalidSiteAuth
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.SupabaseURL+"/auth/v1/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", cfg.SupabaseAnonKey)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrInvalidSiteAuth
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrInvalidSiteAuth
	}

	var body struct {
		ID          string         `json:"id"`
		Role        string         `json:"role"`
		AppMetadata map[string]any `json:"app_metadata"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSupabaseBodyBytes)).Decode(&body); err != nil || body.ID == "" {
		return nil, ErrInvalidSiteAuth
	}

	roles := extractRolesFromSupabase(body.Role, body.AppMetadata)
	return &SiteVisitor{
		UserID:    body.ID,
		ProjectID: expectedProjectID,
		Roles:     roles,
	}, nil
}

func HasAnyRole(visitor *SiteVisitor, allowed []string) bool {
	required := normalizeVisitorRoles(allowed)
	if len(required) == 0 {
		return visitor != nil
	}
	if visitor == nil || len(visitor.Roles) == 0 {
		return false
	}
	roleSet := make(map[string]struct{}, len(visitor.Roles))
	for _, r := range visitor.Roles {
		clean := strings.ToLower(strings.TrimSpace(r))
		if clean != "" {
			roleSet[clean] = struct{}{}
		}
	}
	for _, want := range required {
		if _, ok := roleSet[want]; ok {
			return true
		}
	}
	return false
}

func extractRolesFromSupabase(topRole string, appMeta map[string]any) []string {
	var candidates []string
	if appMeta != nil {
		if single, ok := appMeta["role"].(string); ok {
			candidates = append(candidates, single)
		}
		switch rawList := appMeta["roles"].(type) {
		case []any:
			for _, item := range rawList {
				if s, ok := item.(string); ok {
					candidates = append(candidates, s)
				}
			}
		case []string:
			candidates = append(candidates, rawList...)
		}
	}
	if topRole != "" {
		candidates = append(candidates, topRole)
	}
	return normalizeVisitorRoles(candidates)
}

func normalizeVisitorRoles(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		clean := strings.ToLower(strings.TrimSpace(entry))
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}
