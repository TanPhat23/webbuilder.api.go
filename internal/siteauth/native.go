package siteauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

const (
	NativeTokenPrefix     = "wb."
	DefaultNativeTokenTTL = 24 * time.Hour
)

// NativeTokenClaims represents a signed native site-visitor access token.
type NativeTokenClaims struct {
	ProjectID    string   `json:"projectId"`
	UserID       string   `json:"userId"`
	Email        string   `json:"email"`
	Name         string   `json:"name,omitempty"`
	Roles        []string `json:"roles,omitempty"`
	TokenVersion int      `json:"tv"`
	Exp          int64    `json:"exp"`
}

// ResolveNativeTokenSecret returns the HMAC secret used for native site-visitor tokens.
func ResolveNativeTokenSecret() string {
	if s := ResolveInternalSecret(); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("SITE_AUTH_TOKEN_SECRET")); s != "" {
		return s
	}
	return strings.TrimSpace(os.Getenv("JWT_SECRET"))
}

// SignNativeToken mints an HMAC-SHA256 signed token for a built-in site user.
func SignNativeToken(visitor SiteVisitor, email, name string, tokenVersion int, secret string, ttl time.Duration, now time.Time) (string, error) {
	if strings.TrimSpace(secret) == "" || visitor.UserID == "" || visitor.ProjectID == "" {
		return "", errors.New("secret, projectId, and userId are required")
	}
	if ttl <= 0 {
		ttl = DefaultNativeTokenTTL
	}
	if tokenVersion <= 0 {
		tokenVersion = 1
	}
	payloadBytes, err := json.Marshal(NativeTokenClaims{
		ProjectID:    visitor.ProjectID,
		UserID:       visitor.UserID,
		Email:        strings.ToLower(strings.TrimSpace(email)),
		Name:         strings.TrimSpace(name),
		Roles:        normalizeVisitorRoles(visitor.Roles),
		TokenVersion: tokenVersion,
		Exp:          now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(encodedPayload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return NativeTokenPrefix + encodedPayload + "." + sig, nil
}

// VerifyNativeToken validates a native site-visitor token for expectedProjectID.
func VerifyNativeToken(token, expectedProjectID, secret string, now time.Time) (*NativeTokenClaims, bool) {
	if strings.TrimSpace(secret) == "" || expectedProjectID == "" || !strings.HasPrefix(token, NativeTokenPrefix) {
		return nil, false
	}
	trimmed := strings.TrimPrefix(token, NativeTokenPrefix)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, false
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(sigBytes, mac.Sum(nil)) {
		return nil, false
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var claims NativeTokenClaims
	if err := json.Unmarshal(rawPayload, &claims); err != nil {
		return nil, false
	}
	if claims.UserID == "" || claims.ProjectID != expectedProjectID || claims.Exp < now.Unix() {
		return nil, false
	}
	claims.Roles = normalizeVisitorRoles(claims.Roles)
	return &claims, true
}
