package siteauthmod

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"my-go-app/internal/models"
	"my-go-app/internal/siteauth"
)

var dummyBcryptHash = mustDummyHash()

func mustDummyHash() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("dummy-constant-time-password"), bcrypt.DefaultCost)
	if err != nil {
		return []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")
	}
	return h
}

func generateVerificationToken() (raw string, hashHex string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), nil
}

func hashVerificationToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func buildConfirmationLink(callbackURL string, proj models.Project, rawToken string) string {
	if trimmed := strings.TrimSpace(callbackURL); trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil &&
			(parsed.Scheme == "https" || parsed.Scheme == "http") &&
			parsed.User == nil &&
			parsed.Host != "" &&
			parsed.Path == "/api/site-auth/callback" {
			q := parsed.Query()
			q.Set("projectId", proj.ID)
			q.Set("token", rawToken)
			q.Set("type", "native_signup")
			parsed.RawQuery = q.Encode()
			parsed.Fragment = ""
			return parsed.String()
		}
	}
	base := ""
	if proj.CustomDomain != nil && strings.TrimSpace(*proj.CustomDomain) != "" {
		base = "https://" + strings.TrimSpace(*proj.CustomDomain)
	} else if proj.Subdomain != nil && strings.TrimSpace(*proj.Subdomain) != "" && strings.TrimSpace(os.Getenv("SITE_ROOT_DOMAIN")) != "" {
		root := strings.TrimPrefix(strings.TrimSpace(os.Getenv("SITE_ROOT_DOMAIN")), ".")
		base = "https://" + strings.TrimSpace(*proj.Subdomain) + "." + root
	} else if sitesBase := strings.TrimRight(strings.TrimSpace(os.Getenv("SITES_BASE_URL")), "/"); sitesBase != "" {
		base = sitesBase
	}
	q := url.Values{}
	q.Set("projectId", proj.ID)
	q.Set("token", rawToken)
	q.Set("type", "native_signup")
	return base + "/api/site-auth/callback?" + q.Encode()
}

func issueTokenForUser(u models.SiteUser) (AuthResult, error) {
	secret := siteauth.ResolveNativeTokenSecret()
	if secret == "" {
		return AuthResult{}, errors.New("site auth signing secret is not configured")
	}
	roles := u.ParseRoles()
	tv := u.TokenVersion
	if tv <= 0 {
		tv = 1
	}
	token, err := siteauth.SignNativeToken(
		siteauth.SiteVisitor{UserID: u.ID, ProjectID: u.ProjectID, Roles: roles},
		u.Email,
		u.Name,
		tv,
		secret,
		siteauth.DefaultNativeTokenTTL,
		time.Now(),
	)
	if err != nil {
		return AuthResult{}, err
	}
	return AuthResult{
		User:        toSiteUserView(u),
		AccessToken: token,
		ExpiresIn:   int(siteauth.DefaultNativeTokenTTL.Seconds()),
	}, nil
}
