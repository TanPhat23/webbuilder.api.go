package middleware

import (
	"errors"
	"net/http/httptest"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

var serverTimingPattern = regexp.MustCompile(`^total;dur=(\d+(?:\.\d+)?)$`)

func serverTimingMillis(t *testing.T, header string) float64 {
	t.Helper()
	m := serverTimingPattern.FindStringSubmatch(header)
	if m == nil {
		t.Fatalf("Server-Timing = %q, want total;dur=<ms>", header)
	}
	ms, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestServerTimingReportsHandlerDuration(t *testing.T) {
	app := fiber.New()
	app.Use(ServerTiming())
	app.Get("/slow", func(c fiber.Ctx) error {
		time.Sleep(25 * time.Millisecond)
		return c.SendString("ok")
	})

	res, err := app.Test(httptest.NewRequest("GET", "/slow", nil))
	if err != nil {
		t.Fatal(err)
	}
	if ms := serverTimingMillis(t, res.Header.Get("Server-Timing")); ms < 25 {
		t.Errorf("dur = %vms, want at least the 25ms the handler slept", ms)
	}
}

func TestServerTimingIsSetOnErrorsAndMissingRoutes(t *testing.T) {
	app := fiber.New()
	app.Use(ServerTiming())
	app.Get("/boom", func(c fiber.Ctx) error { return errors.New("boom") })

	for path, status := range map[string]int{"/boom": 500, "/missing": 404} {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status {
			t.Fatalf("%s status = %d, want %d", path, res.StatusCode, status)
		}
		serverTimingMillis(t, res.Header.Get("Server-Timing"))
	}
}
