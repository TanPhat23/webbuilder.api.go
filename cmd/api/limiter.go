package main

import (
	"crypto/subtle"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"

	"my-go-app/internal/siteauth"
)

const (
	defaultRateLimitMax     = 300
	headerSiteInternal      = "X-Site-Internal-Secret"
	headerPreviewInternal   = "X-Preview-Internal-Secret"
)

func resolveRateLimitMax() int {
	raw := strings.TrimSpace(os.Getenv("API_RATE_LIMIT_MAX"))
	if raw == "" {
		return defaultRateLimitMax
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultRateLimitMax
	}
	return n
}

func hasValidInternalSecretHeader(c fiber.Ctx) bool {
	secret := siteauth.ResolveInternalSecret()
	if secret == "" {
		return false
	}
	for _, h := range []string{headerSiteInternal, headerPreviewInternal} {
		provided := strings.TrimSpace(c.Get(h))
		if provided != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) == 1 {
			return true
		}
	}
	return false
}

func shouldSkipRateLimit(c fiber.Ctx) bool {
	p := c.Path()
	if p == "/health" || strings.HasPrefix(p, "/ws") {
		return true
	}
	return hasValidInternalSecretHeader(c)
}

func newAPIRateLimiter() fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        resolveRateLimitMax(),
		Expiration: time.Minute,
		Next:       shouldSkipRateLimit,
	})
}
