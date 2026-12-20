package auth

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrInvalidToken indicates the bearer JWT failed signature, format, or claim validation.
	ErrInvalidToken = errors.New("invalid token")
	// ErrEmailRequired indicates provisioning could not proceed without an email address.
	ErrEmailRequired = errors.New("email claim is required for provisioning")
	// ErrEmailUnverifiedConflict indicates an existing unlinked account matches an unverified email.
	ErrEmailUnverifiedConflict = errors.New("email must be verified to link an existing account")
	// ErrIdentityConflict indicates an existing account with the same email is already linked to another subject.
	ErrIdentityConflict = errors.New("account email is already linked to another identity")
	// ErrUserInfoUnavailable indicates the OIDC userinfo endpoint could not be reached or failed.
	ErrUserInfoUnavailable = errors.New("userinfo endpoint unavailable")
)

// Claims contains the validated OIDC claims extracted from a Zitadel JWT access token.
type Claims struct {
	Subject          string
	Issuer           string
	Audiences        []string
	ExpiresAt        time.Time
	Email            string
	EmailVerified    bool
	HasEmailVerified bool
	GivenName        string
	FamilyName       string
	Name             string
	Picture          string
}

// UserInfo contains the OIDC profile claims returned by Zitadel's userinfo endpoint.
type UserInfo struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

// TokenVerifier validates a bearer JWT and returns its verified claims.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (*Claims, error)
}

// UserInfoFetcher loads OIDC profile claims for a validated bearer token.
type UserInfoFetcher interface {
	Fetch(ctx context.Context, accessToken, expectedSub string, tokenExp time.Time) (*UserInfo, error)
}

// IdentityResolver maps verified external OIDC claims to an internal application Identity,
// performing JIT user provisioning or verified-email linking when needed.
type IdentityResolver interface {
	ResolveIdentity(ctx context.Context, claims *Claims, fetchUserInfo func(context.Context) (*UserInfo, error)) (Identity, error)
}
