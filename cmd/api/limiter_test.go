package main

import (
	"net"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/pkg/configs"
)

func TestAPIRateLimiterSkipsHealthWebSocketAndInternalSecret(t *testing.T) {
	t.Setenv("PREVIEW_INTERNAL_SECRET", "test-internal-secret")
	t.Setenv("API_RATE_LIMIT_MAX", "2")

	app := fiber.New(configs.Fiber())
	app.Use(newAPIRateLimiter())
	app.Get("/health", func(c fiber.Ctx) error { return c.SendString("OK") })
	app.Get("/ws/room", func(c fiber.Ctx) error { return c.SendString("WS") })
	app.Get("/api/v1/public/ping", func(c fiber.Ctx) error { return c.SendString("pong") })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = app.Shutdown() }()
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	base := "http://" + ln.Addr().String()

	// /health and /ws bypass the limiter even past Max=2
	for i := 0; i < 5; i++ {
		res, err := http.Get(base + "/health")
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("/health iter %d: status=%v err=%v", i, res, err)
		}
		_ = res.Body.Close()

		resWS, err := http.Get(base + "/ws/room")
		if err != nil || resWS.StatusCode != 200 {
			t.Fatalf("/ws iter %d: status=%v err=%v", i, resWS, err)
		}
		_ = resWS.Body.Close()
	}

	// Internal SSR callers presenting PREVIEW_INTERNAL_SECRET bypass the limiter
	for i := 0; i < 5; i++ {
		req, _ := http.NewRequest("GET", base+"/api/v1/public/ping", nil)
		req.Header.Set("X-Site-Internal-Secret", "test-internal-secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("internal secret iter %d: status=%v err=%v", i, res, err)
		}
		_ = res.Body.Close()
	}

	// Distinct X-Forwarded-For client IPs behind trusted proxy get independent buckets
	for _, clientIP := range []string{"203.0.113.10", "203.0.113.11"} {
		for i := 0; i < 2; i++ {
			req, _ := http.NewRequest("GET", base+"/api/v1/public/ping", nil)
			req.Header.Set("X-Forwarded-For", clientIP)
			res, err := http.DefaultClient.Do(req)
			if err != nil || res.StatusCode != 200 {
				t.Fatalf("ip %s iter %d expected 200, got %v err=%v", clientIP, i, res, err)
			}
			_ = res.Body.Close()
		}
		overReq, _ := http.NewRequest("GET", base+"/api/v1/public/ping", nil)
		overReq.Header.Set("X-Forwarded-For", clientIP)
		overRes, err := http.DefaultClient.Do(overReq)
		if err != nil || overRes.StatusCode != 429 {
			t.Fatalf("ip %s 3rd request expected 429, got %v err=%v", clientIP, overRes, err)
		}
		_ = overRes.Body.Close()
	}
}
