package middleware

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

// ServerTiming reports how long the rest of the chain took in a Server-Timing
// header (total;dur=<ms>). The API logs no request durations, so this is how
// server time is told apart from network time when timing an endpoint. The
// header is set on error and not-found responses too.
func ServerTiming() fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		ms := float64(time.Since(start).Microseconds()) / 1000
		c.Set("Server-Timing", "total;dur="+strconv.FormatFloat(ms, 'f', 1, 64))
		return err
	}
}
