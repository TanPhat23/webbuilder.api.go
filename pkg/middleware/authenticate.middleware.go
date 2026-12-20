package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

const (
	agentTokenPrefix   = "wbk_"
	maxAgentTokenLen   = 128
	agentTokenTouchGap = time.Minute
)

// AgentTokenLookup resolves an active (non-revoked) agent token by its SHA-256 hex hash.
type AgentTokenLookup interface {
	GetActiveByHash(ctx context.Context, hash string) (*models.AgentToken, error)
	Touch(ctx context.Context, id string, at time.Time) error
}

type authOptions struct {
	verifier auth.TokenVerifier
	resolver auth.IdentityResolver
	userInfo auth.UserInfoFetcher
}

// AuthOption configures NewAuthenticate.
type AuthOption func(*authOptions)

// WithTokenVerifier configures the Zitadel JWT verifier used for Bearer tokens.
func WithTokenVerifier(v auth.TokenVerifier) AuthOption {
	return func(o *authOptions) {
		o.verifier = v
	}
}

// WithIdentityResolver configures JIT user provisioning/lookup for verified JWT claims.
func WithIdentityResolver(r auth.IdentityResolver) AuthOption {
	return func(o *authOptions) {
		o.resolver = r
	}
}

// WithUserInfoFetcher configures the optional OIDC userinfo fallback client.
func WithUserInfoFetcher(f auth.UserInfoFetcher) AuthOption {
	return func(o *authOptions) {
		o.userInfo = f
	}
}

// ValidateAuthEnv refuses to start when TEST_AUTH_BYPASS is enabled outside
// the explicit local/test allowlist or when required Zitadel env vars are missing in prod/staging.
func ValidateAuthEnv() error {
	return auth.ValidateAuthEnv()
}

func isTestBypassAllowed() bool {
	return auth.IsTestBypassAllowed()
}

func hashAgentSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func attachIdentity(c fiber.Ctx, id auth.Identity) {
	auth.SetFiber(c, id)
	ctx := auth.WithIdentity(c.RequestCtx(), id)
	ctx = authz.WithRequestCache(ctx)
	c.SetContext(ctx)
}

// NewAuthenticate enforces builder authentication (Zitadel JWT, agent token, or test bypass)
// on every request that reaches it. Public vs. private access is declared per route via httpx.Router.
func NewAuthenticate(tokenLookup AgentTokenLookup, opts ...AuthOption) fiber.Handler {
	var cfg authOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(c fiber.Ctx) error {
		if isTestBypassAllowed() {
			if testUserID := strings.TrimSpace(c.Get("X-Test-User-Id")); testUserID != "" {
				attachIdentity(c, auth.Identity{
					UserID:     testUserID,
					AuthMethod: "test_bypass",
				})
				return c.Next()
			}
		}

		authHeader := c.Get("Authorization")
		if authHeader == "" {
			log.Println("Missing Authorization header")
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: Missing Authorization header",
			})
		}
		sessionToken := strings.TrimPrefix(authHeader, "Bearer ")
		if sessionToken == "" || sessionToken == authHeader {
			log.Println("Authorization header present but token missing or malformed")
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: Token missing or malformed",
			})
		}

		if strings.HasPrefix(sessionToken, agentTokenPrefix) {
			if tokenLookup == nil || len(sessionToken) <= len(agentTokenPrefix) || len(sessionToken) > maxAgentTokenLen {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error": "Unauthorized: Invalid agent token",
				})
			}
			rec, err := tokenLookup.GetActiveByHash(c.RequestCtx(), hashAgentSecret(sessionToken))
			if err != nil {
				log.Printf("Agent token lookup failed: %v", err)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error": "Unauthorized: Agent token verification failed",
				})
			}
			if rec == nil || rec.RevokedAt != nil {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"error": "Unauthorized: Invalid or revoked agent token",
				})
			}
			now := time.Now()
			if rec.LastUsedAt == nil || now.Sub(*rec.LastUsedAt) >= agentTokenTouchGap {
				_ = tokenLookup.Touch(c.RequestCtx(), rec.Id, now)
			}
			attachIdentity(c, auth.Identity{
				UserID:     rec.UserId,
				AuthMethod: "agent_token",
			})
			return c.Next()
		}

		if cfg.verifier == nil {
			log.Println("JWT verification failed: Zitadel verifier is not configured")
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: Invalid token",
			})
		}

		claims, err := cfg.verifier.Verify(c.RequestCtx(), sessionToken)
		if err != nil {
			log.Printf("JWT verification failed: %v", err)
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: Invalid token",
			})
		}

		if cfg.resolver == nil {
			log.Println("Identity provisioning failed: resolver is not configured")
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"error": "Service unavailable: Authentication provisioning is not configured",
			})
		}

		var fetchUserInfo func(context.Context) (*auth.UserInfo, error)
		if cfg.userInfo != nil {
			fetchUserInfo = func(ctx context.Context) (*auth.UserInfo, error) {
				return cfg.userInfo.Fetch(ctx, sessionToken, claims.Subject, claims.ExpiresAt)
			}
		}

		identity, err := cfg.resolver.ResolveIdentity(c.RequestCtx(), claims, fetchUserInfo)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrEmailUnverifiedConflict):
				log.Printf("Identity resolution rejected for subject %s: email_unverified (%v)", claims.Subject, err)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"code":  "email_unverified",
					"error": "Unauthorized: Email address must be verified before linking an existing account",
				})
			case errors.Is(err, auth.ErrIdentityConflict):
				log.Printf("Identity resolution rejected for subject %s: identity_conflict (%v)", claims.Subject, err)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"code":  "identity_conflict",
					"error": "Unauthorized: Account identity conflict",
				})
			case errors.Is(err, auth.ErrEmailRequired):
				log.Printf("Identity resolution rejected for subject %s: email_required (%v)", claims.Subject, err)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"code":  "email_required",
					"error": "Unauthorized: Email claim is required",
				})
			case errors.Is(err, auth.ErrInvalidToken):
				log.Printf("Identity resolution rejected for subject %s: invalid_token (%v)", claims.Subject, err)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"code":  "invalid_token",
					"error": "Unauthorized: Invalid token",
				})
			default:
				log.Printf("Identity resolution failed for subject %s: %v", claims.Subject, err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
					"code":  "auth_failed",
					"error": "Internal server error",
				})
			}
		}

		attachIdentity(c, identity)
		return c.Next()
	}
}
