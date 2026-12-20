package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"my-go-app/internal/auth"
	"my-go-app/internal/realtime/config"
	"my-go-app/internal/realtime/domain/entity"
	"my-go-app/internal/realtime/utils/logger"
)

const (
	wsTicketRedisPrefix = "ws:ticket:"
	wsUserCachePrefix   = "ws:user:"
	wsUserCacheTTL      = 5 * time.Minute
)

// WSUserFetcher loads a user profile from the application database for a consumed WS ticket.
type WSUserFetcher func(ctx context.Context, subject string) (*entity.User, error)

type wsTicketRecord struct {
	UserID    string `json:"userId"`
	ProjectID string `json:"projectId"`
}

// Auth configures /ws authentication without a Redis ticket store (DEV_MODE only).
// Use AuthWithRedis in production to authenticate via single-use ?ticket= credentials.
func Auth(cfg *config.Config) fiber.Handler {
	return AuthWithRedis(cfg, nil)
}

// AuthWithRedis authenticates /ws connections exclusively via:
//   - DEV_MODE=true (only when ENV is not production/prod/staging)
//   - ?ticket=<opaque> single-use ticket consumed atomically from Redis
//
// An optional WSUserFetcher enriches the attached entity.User (cached in Redis for 5m);
// on lookup failure or omission, authentication falls back safely to &entity.User{ID: subject}.
func AuthWithRedis(cfg *config.Config, rdb *redis.Client, fetchers ...WSUserFetcher) fiber.Handler {
	var fetcher WSUserFetcher
	if len(fetchers) > 0 {
		fetcher = fetchers[0]
	}
	return authWithRedisAndFetcher(cfg, rdb, fetcher)
}

func authWithRedisAndFetcher(cfg *config.Config, rdb *redis.Client, fetcher WSUserFetcher) fiber.Handler {
	return func(c fiber.Ctx) error {
		if cfg != nil && cfg.DevMode && !isProdEnv() {
			return authenticateDevUser(c)
		}

		if ticket := strings.TrimSpace(c.Query("ticket")); ticket != "" {
			return authenticateWSTicket(c, rdb, fetcher, ticket)
		}

		return writeAuthError(c, fiber.StatusUnauthorized, "Unauthorized: Missing or invalid WebSocket ticket")
	}
}

func writeAuthError(c fiber.Ctx, status int, message string) error {
	return c.Status(status).JSON(fiber.Map{"error": message})
}

func attachAuthenticatedUser(c fiber.Ctx, u *entity.User) error {
	c.Locals("userId", u.ID)
	c.Locals("user", u)
	return c.Next()
}

func isProdEnv() bool {
	return auth.IsProdEnv()
}

func authenticateWSTicket(c fiber.Ctx, rdb *redis.Client, fetcher WSUserFetcher, rawTicket string) error {
	if rdb == nil {
		logger.Default().Errorf("Auth: Redis is not configured for WebSocket ticket verification")
		return writeAuthError(c, fiber.StatusInternalServerError, "Server misconfigured: missing ticket store")
	}

	sum := sha256.Sum256([]byte(rawTicket))
	key := wsTicketRedisPrefix + hex.EncodeToString(sum[:])

	ctx := c.Context()
	raw, err := rdb.GetDel(ctx, key).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			logger.Default().Errorf("Auth: failed to consume ws ticket: %v", err)
		}
		return writeAuthError(c, fiber.StatusUnauthorized, "Unauthorized: Invalid or expired ticket")
	}

	var payload wsTicketRecord
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || payload.UserID == "" || payload.ProjectID == "" {
		return writeAuthError(c, fiber.StatusUnauthorized, "Unauthorized: Invalid ticket payload")
	}

	mappedUser := resolveWSTicketUser(ctx, rdb, fetcher, payload.UserID)

	auth.SetFiber(c, auth.Identity{
		UserID:     mappedUser.ID,
		Email:      mappedUser.Email,
		AuthMethod: "ws_ticket",
	})
	c.Locals("ticketProjectId", payload.ProjectID)
	return attachAuthenticatedUser(c, mappedUser)
}

func resolveWSTicketUser(ctx context.Context, rdb *redis.Client, fetcher WSUserFetcher, subject string) *entity.User {
	if fetcher == nil {
		return &entity.User{ID: subject}
	}
	cacheKey := wsUserCachePrefix + subject
	if rdb != nil {
		if cached, err := rdb.Get(ctx, cacheKey).Bytes(); err == nil {
			var u entity.User
			if json.Unmarshal(cached, &u) == nil && u.ID != "" {
				return &u
			}
		}
	}
	mapped, err := fetcher(ctx, subject)
	if err != nil || mapped == nil {
		if err != nil {
			logger.Default().Debugf("Auth: failed to fetch user profile: %v", err)
		}
		return &entity.User{ID: subject}
	}
	if rdb != nil {
		if raw, err := json.Marshal(mapped); err == nil {
			_ = rdb.Set(ctx, cacheKey, raw, wsUserCacheTTL).Err()
		}
	}
	return mapped
}

func authenticateDevUser(c fiber.Ctx) error {
	// One fixed identity (DEV_USER_ID) from the server's environment, never from the client.
	devUserId := os.Getenv("DEV_USER_ID")
	if devUserId == "" {
		devUserId = "dev-user-id"
	}
	logger.Default().Debugf("Auth: DevMode active, using UserID: %s", devUserId)

	devUser := &entity.User{
		ID:    devUserId,
		Email: "dev@example.com",
	}
	return attachAuthenticatedUser(c, devUser)
}
