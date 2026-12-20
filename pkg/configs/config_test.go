package configs

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/pkg/utils"
)

func TestCorsConfigUsesEnvOverridesAndDefaults(t *testing.T) {
	t.Setenv("ENV", "development")
	t.Setenv("ALLOWED_ORIGINS", "")
	def := CORS()
	if !def.AllowCredentials || len(def.AllowOrigins) != 2 {
		t.Fatalf("unexpected default cors config: %+v", def)
	}

	t.Setenv("ALLOWED_ORIGINS", " https://a.example.com , https://b.example.com ")
	custom := CORS()
	if len(custom.AllowOrigins) != 2 || custom.AllowOrigins[0] != "https://a.example.com" || custom.AllowOrigins[1] != "https://b.example.com" {
		t.Fatalf("unexpected trimmed cors origins: %+v", custom.AllowOrigins)
	}

	for _, env := range []string{"production", "prod"} {
		t.Setenv("ENV", env)
		t.Setenv("ALLOWED_ORIGINS", "")
		if _, err := AllowedOrigins(); err == nil {
			t.Fatalf("expected AllowedOrigins error in %s with empty ALLOWED_ORIGINS", env)
		}
		t.Setenv("ALLOWED_ORIGINS", "https://app.example.com")
		origins, err := AllowedOrigins()
		if err != nil || len(origins) != 1 || origins[0] != "https://app.example.com" {
			t.Fatalf("unexpected AllowedOrigins in %s: origins=%v err=%v", env, origins, err)
		}
	}
}

func TestFiberConfigHardeningDefaults(t *testing.T) {
	cfg := Fiber()
	if cfg.ReadTimeout != 15*time.Second || cfg.WriteTimeout != 30*time.Second || cfg.IdleTimeout != 60*time.Second {
		t.Fatalf("unexpected timeouts: read=%v write=%v idle=%v", cfg.ReadTimeout, cfg.WriteTimeout, cfg.IdleTimeout)
	}
	if cfg.BodyLimit != 12*1024*1024 {
		t.Fatalf("unexpected body limit: %d", cfg.BodyLimit)
	}
	if cfg.ReadBufferSize < 32*1024 || cfg.WriteBufferSize < 16*1024 {
		t.Fatalf("unexpected buffer sizes: read=%d write=%d", cfg.ReadBufferSize, cfg.WriteBufferSize)
	}
	if !cfg.TrustProxy || cfg.ProxyHeader != "X-Forwarded-For" {
		t.Fatalf("expected TrustProxy with X-Forwarded-For, got TrustProxy=%v ProxyHeader=%q", cfg.TrustProxy, cfg.ProxyHeader)
	}
	if !cfg.TrustProxyConfig.Private || !cfg.TrustProxyConfig.Loopback || !cfg.TrustProxyConfig.LinkLocal {
		t.Fatalf("expected private/loopback/link-local proxies to be trusted: %+v", cfg.TrustProxyConfig)
	}
	if len(cfg.TrustProxyConfig.Proxies) == 0 || cfg.TrustProxyConfig.Proxies[0] != "100.64.0.0/10" {
		t.Fatalf("expected Railway CGNAT proxy range 100.64.0.0/10 in Proxies, got %v", cfg.TrustProxyConfig.Proxies)
	}
}

func TestFiberTrustProxyResolvesForwardedIPOverTCP(t *testing.T) {
	app := fiber.New(Fiber())
	app.Get("/ip", func(c fiber.Ctx) error {
		return c.SendString(c.IP())
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = app.Shutdown() }()
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()

	req, err := http.NewRequest("GET", "http://"+ln.Addr().String()+"/ip", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Forwarded-For", "203.0.113.42")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("do request err=%v status=%v", err, res)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != "203.0.113.42" {
		t.Fatalf("expected forwarded client IP 203.0.113.42 from trusted proxy, got %q", string(body))
	}

	// app.Test uses synthetic RemoteAddr 0.0.0.0 (untrusted) and must ignore X-Forwarded-For.
	untrusted := httptest.NewRequest("GET", "/ip", nil)
	untrusted.Header.Set("X-Forwarded-For", "1.2.3.4")
	res2, err := app.Test(untrusted)
	if err != nil || res2.StatusCode != 200 {
		t.Fatalf("status=%d err=%v", res2.StatusCode, err)
	}
	body2, _ := io.ReadAll(res2.Body)
	if string(body2) == "1.2.3.4" {
		t.Fatalf("untrusted remote IP must not be able to spoof X-Forwarded-For")
	}

	largeCookieReq, err := http.NewRequest("GET", "http://"+ln.Addr().String()+"/ip", nil)
	if err != nil {
		t.Fatalf("new large cookie request: %v", err)
	}
	largeCookieReq.Header.Set("Cookie", "wb_session.0="+strings.Repeat("a", 3800)+"; wb_session.1="+strings.Repeat("b", 3800)+"; wb_oauth="+strings.Repeat("c", 1000))
	res3, err := http.DefaultClient.Do(largeCookieReq)
	if err != nil {
		t.Fatalf("large cookie request err=%v", err)
	}
	defer res3.Body.Close()
	if res3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for >8KB Cookie header over TCP, got %d", res3.StatusCode)
	}
}

func TestLoggerConfigAndErrorHandlerShapes(t *testing.T) {
	if Logger().Format == "" {
		t.Fatal("expected non-empty logger format")
	}

	app := fiber.New(Fiber())
	app.Get("/val", func(c fiber.Ctx) error {
		return &utils.ValidationError{
			Fields: []utils.FieldError{{Field: "name", Tag: "required", Message: "name is required"}},
		}
	})
	app.Get("/fiber", func(c fiber.Ctx) error {
		return fiber.NewError(fiber.StatusNotFound, "Missing item")
	})
	app.Get("/boom", func(c fiber.Ctx) error {
		return errors.New("secret db failure")
	})

	valRes, err := app.Test(httptest.NewRequest("GET", "/val", nil))
	if err != nil || valRes.StatusCode != 422 {
		t.Fatalf("validation status = %d err = %v", valRes.StatusCode, err)
	}
	var valBody map[string]any
	if err := json.NewDecoder(valRes.Body).Decode(&valBody); err != nil || valBody["error"] != "Validation failed" {
		t.Fatalf("unexpected validation payload: %v err=%v", valBody, err)
	}

	fiberRes, err := app.Test(httptest.NewRequest("GET", "/fiber", nil))
	if err != nil || fiberRes.StatusCode != 404 {
		t.Fatalf("fiber status = %d err = %v", fiberRes.StatusCode, err)
	}

	boomRes, err := app.Test(httptest.NewRequest("GET", "/boom", nil))
	if err != nil || boomRes.StatusCode != 500 {
		t.Fatalf("boom status = %d err = %v", boomRes.StatusCode, err)
	}
	var boomBody map[string]any
	if err := json.NewDecoder(boomRes.Body).Decode(&boomBody); err != nil || boomBody["error"] != "Internal server error" {
		t.Fatalf("unexpected boom payload: %v err=%v", boomBody, err)
	}
}
