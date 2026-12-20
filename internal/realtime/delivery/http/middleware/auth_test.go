package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"my-go-app/internal/realtime/config"
	"my-go-app/internal/realtime/domain/entity"
)

func TestRealtimeAuthMiddlewareDevModeAndErrors(t *testing.T) {
	t.Setenv("ENV", "")
	t.Setenv("DEV_USER_ID", "dev-42")
	devApp := fiber.New()
	devApp.Use(Auth(&config.Config{DevMode: true}))
	devApp.Get("/ws", func(c fiber.Ctx) error {
		return c.SendString(c.Locals("userId").(string))
	})
	res, err := devApp.Test(httptest.NewRequest("GET", "/ws", nil))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("dev mode status=%d err=%v", res.StatusCode, err)
	}

	// DevMode must not bypass auth in production, prod, or staging.
	for _, env := range []string{"production", "prod", "staging"} {
		t.Setenv("ENV", env)
		prodDevApp := fiber.New()
		prodDevApp.Use(Auth(&config.Config{DevMode: true}))
		prodDevApp.Get("/ws", func(c fiber.Ctx) error { return c.SendStatus(200) })
		prodDevRes, err := prodDevApp.Test(httptest.NewRequest("GET", "/ws", nil))
		if err != nil || prodDevRes.StatusCode != 401 {
			t.Fatalf("dev mode in ENV=%q must fail auth, got status=%d err=%v", env, prodDevRes.StatusCode, err)
		}
	}
	t.Setenv("ENV", "")

	unconfigured := fiber.New()
	unconfigured.Use(Auth(&config.Config{DevMode: false}))
	unconfigured.Get("/ws", func(c fiber.Ctx) error { return c.SendStatus(200) })

	noTokRes, err := unconfigured.Test(httptest.NewRequest("GET", "/ws", nil))
	if err != nil || noTokRes.StatusCode != 401 {
		t.Fatalf("missing token status=%d err=%v", noTokRes.StatusCode, err)
	}

	reqWithHeader := httptest.NewRequest("GET", "/ws", nil)
	reqWithHeader.Header.Set("Authorization", "Bearer abc")
	bearerRes, err := unconfigured.Test(reqWithHeader)
	if err != nil || bearerRes.StatusCode != 401 {
		t.Fatalf("bearer header must be rejected on /ws, status=%d err=%v", bearerRes.StatusCode, err)
	}

	misconfRes, err := unconfigured.Test(httptest.NewRequest("GET", "/ws?ticket=abc", nil))
	if err != nil || misconfRes.StatusCode != 500 {
		t.Fatalf("missing ticket store status=%d err=%v", misconfRes.StatusCode, err)
	}

	configured := fiber.New()
	configured.Use(Auth(&config.Config{DevMode: false}))
	configured.Get("/ws", func(c fiber.Ctx) error { return c.SendStatus(200) })

	// Cookies and ?token= query parameters must be rejected in non-dev mode.
	reqCookie := httptest.NewRequest("GET", "/ws", nil)
	reqCookie.AddCookie(&http.Cookie{Name: "__session", Value: "bad-jwt"})
	cookieRes, err := configured.Test(reqCookie)
	if err != nil || cookieRes.StatusCode != 401 {
		t.Fatalf("cookie token status=%d err=%v", cookieRes.StatusCode, err)
	}

	queryRes, err := configured.Test(httptest.NewRequest("GET", "/ws?token=bad-jwt", nil))
	if err != nil || queryRes.StatusCode != 401 {
		t.Fatalf("query token status=%d err=%v", queryRes.StatusCode, err)
	}
}

func TestRealtimeAuthMiddlewareSingleUseTicketAndReplayRejection(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	rawTicket := "opaque-single-use-ticket-value"
	sum := sha256.Sum256([]byte(rawTicket))
	key := wsTicketRedisPrefix + hex.EncodeToString(sum[:])
	payload, _ := json.Marshal(wsTicketRecord{UserID: "user-99", ProjectID: "proj-42"})
	if err := rdb.Set(context.Background(), key, payload, 30*time.Second).Err(); err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	app.Use(AuthWithRedis(&config.Config{DevMode: false}, rdb))
	app.Get("/ws/:project", func(c fiber.Ctx) error {
		u, _ := c.Locals("user").(*entity.User)
		tp, _ := c.Locals("ticketProjectId").(string)
		return c.SendString(u.ID + ":" + tp)
	})

	// First use succeeds and atomically consumes the ticket.
	firstRes, err := app.Test(httptest.NewRequest("GET", "/ws/proj-42?ticket="+rawTicket, nil))
	if err != nil || firstRes.StatusCode != 200 {
		t.Fatalf("first ticket status=%d err=%v", firstRes.StatusCode, err)
	}
	body, _ := io.ReadAll(firstRes.Body)
	if string(body) != "user-99:proj-42" {
		t.Fatalf("body = %q, want user-99:proj-42", body)
	}

	// Replay with the same ticket must be rejected.
	replayRes, err := app.Test(httptest.NewRequest("GET", "/ws/proj-42?ticket="+rawTicket, nil))
	if err != nil || replayRes.StatusCode != 401 {
		t.Fatalf("replay ticket status=%d err=%v", replayRes.StatusCode, err)
	}

	// Unknown ticket must be rejected.
	unknownRes, err := app.Test(httptest.NewRequest("GET", "/ws/proj-42?ticket=unknown", nil))
	if err != nil || unknownRes.StatusCode != 401 {
		t.Fatalf("unknown ticket status=%d err=%v", unknownRes.StatusCode, err)
	}
}

func TestRealtimeAuthCachesMappedUserInRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	calls := 0
	fetcher := func(_ context.Context, subject string) (*entity.User, error) {
		calls++
		return &entity.User{ID: subject, Email: "cached@example.com"}, nil
	}

	app := fiber.New()
	app.Use(authWithRedisAndFetcher(&config.Config{DevMode: false}, rdb, fetcher))
	app.Get("/ws/:project", func(c fiber.Ctx) error {
		u, _ := c.Locals("user").(*entity.User)
		return c.SendString(u.ID + ":" + u.Email)
	})

	for _, rawTicket := range []string{"ticket-one", "ticket-two"} {
		sum := sha256.Sum256([]byte(rawTicket))
		key := wsTicketRedisPrefix + hex.EncodeToString(sum[:])
		payload, _ := json.Marshal(wsTicketRecord{UserID: "user-cache-1", ProjectID: "proj-42"})
		if err := rdb.Set(context.Background(), key, payload, 30*time.Second).Err(); err != nil {
			t.Fatal(err)
		}
		res, err := app.Test(httptest.NewRequest("GET", "/ws/proj-42?ticket="+rawTicket, nil))
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("ticket %s status=%d err=%v", rawTicket, res.StatusCode, err)
		}
		body, _ := io.ReadAll(res.Body)
		if string(body) != "user-cache-1:cached@example.com" {
			t.Fatalf("body = %q, want user-cache-1:cached@example.com", body)
		}
	}

	if calls != 1 {
		t.Fatalf("fetcher called %d times, want 1 (Redis user cache should prevent repeat DB lookups)", calls)
	}
}

func TestRealtimeAuthFallsBackOnUserFetcherError(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	rawTicket := "fallback-ticket"
	sum := sha256.Sum256([]byte(rawTicket))
	key := wsTicketRedisPrefix + hex.EncodeToString(sum[:])
	payload, _ := json.Marshal(wsTicketRecord{UserID: "user-fallback", ProjectID: "proj-1"})
	if err := rdb.Set(context.Background(), key, payload, 30*time.Second).Err(); err != nil {
		t.Fatal(err)
	}

	fetcher := func(_ context.Context, _ string) (*entity.User, error) {
		return nil, context.DeadlineExceeded
	}
	app := fiber.New()
	app.Use(AuthWithRedis(&config.Config{DevMode: false}, rdb, fetcher))
	app.Get("/ws/:project", func(c fiber.Ctx) error {
		u, _ := c.Locals("user").(*entity.User)
		return c.SendString(u.ID)
	})

	res, err := app.Test(httptest.NewRequest("GET", "/ws/proj-1?ticket="+rawTicket, nil))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("status=%d err=%v", res.StatusCode, err)
	}
	body, _ := io.ReadAll(res.Body)
	if string(body) != "user-fallback" {
		t.Fatalf("body=%q, want user-fallback", body)
	}
}
