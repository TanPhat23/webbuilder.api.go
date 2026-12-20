package aiprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/security"
)

type memStore struct {
	rows map[string]*models.UserIntegration
}

func newMemStore() *memStore {
	return &memStore{rows: make(map[string]*models.UserIntegration)}
}

func (m *memStore) key(u, p string) string { return u + ":" + p }

func (m *memStore) Get(_ context.Context, userID, provider string) (*models.UserIntegration, error) {
	return m.rows[m.key(userID, provider)], nil
}

func (m *memStore) ListByPrefix(_ context.Context, userID, prefix string) ([]models.UserIntegration, error) {
	var out []models.UserIntegration
	for _, r := range m.rows {
		if r.UserId == userID && strings.HasPrefix(r.Provider, prefix) {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (m *memStore) Upsert(_ context.Context, in *models.UserIntegration) error {
	cp := *in
	m.rows[m.key(in.UserId, in.Provider)] = &cp
	return nil
}

func (m *memStore) Delete(_ context.Context, userID, provider string) error {
	delete(m.rows, m.key(userID, provider))
	return nil
}

func newTestApp(userID, method string, store Store, sealer security.Sealer, client *http.Client) *fiber.App {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("userId", userID)
		auth.SetFiber(c, auth.Identity{UserID: userID, AuthMethod: method})
		return c.Next()
	})
	h := NewHandler(store, sealer, client)
	app.Get("/ai/providers", h.List)
	app.Put("/ai/providers/:provider", h.Save)
	app.Delete("/ai/providers/:provider", h.Delete)
	app.Post("/ai/providers/:provider/test", h.Test)
	app.Post("/ai/chat/stream", h.ChatStream)
	return app
}

func TestValidateBaseURLRejectsUnsafe(t *testing.T) {
	for _, bad := range []string{
		"",
		"http://api.example.com/v1",
		"https://localhost/v1",
		"https://127.0.0.1/v1",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/v1",
		"https://user:pass@api.example.com/v1",
		"https://api.example.com/v1?foo=bar",
	} {
		if _, err := ValidateBaseURL(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	got, err := ValidateBaseURL("https://api.example.com/v1/")
	if err != nil || got != "https://api.example.com/v1" {
		t.Fatalf("unexpected valid base URL: %q err=%v", got, err)
	}
}

func TestSaveListDeleteRoundTripAndSecretIsolation(t *testing.T) {
	box, err := security.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	store := newMemStore()
	app := newTestApp("user-1", "zitadel", store, box, nil)

	// Save key.
	req := httptest.NewRequest("PUT", "/ai/providers/openai", strings.NewReader(`{"apiKey":"sk-test-12345678","defaultModel":"gpt-4o-mini"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT failed: %v %v", resp, err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(bodyBytes), "sk-test-12345678") {
		t.Fatal("API key leaked in PUT response")
	}

	// List never returns secret.
	resp, err = app.Test(httptest.NewRequest("GET", "/ai/providers", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET failed: %v %v", resp, err)
	}
	listRaw, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(listRaw), "sk-test-12345678") {
		t.Fatal("API key leaked in GET response")
	}
	var list struct {
		Providers []struct {
			Provider   string `json:"provider"`
			Configured bool   `json:"configured"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(listRaw, &list); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	found := false
	for _, p := range list.Providers {
		if p.Provider == "openai" && p.Configured {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected openai configured, got %s", string(listRaw))
	}

	// Agent tokens are forbidden.
	agentApp := newTestApp("user-1", "agent_token", store, box, nil)
	resp, err = agentApp.Test(httptest.NewRequest("GET", "/ai/providers", nil))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for agent_token, got %v %v", resp, err)
	}

	// Delete removes entry.
	resp, err = app.Test(httptest.NewRequest("DELETE", "/ai/providers/openai", nil))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE failed: %v %v", resp, err)
	}
	if row, _ := store.Get(context.Background(), "user-1", "ai:openai"); row != nil {
		t.Fatal("expected deleted row to be nil")
	}
}

func TestStreamOpenAICompatAndAnthropic(t *testing.T) {
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi \"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"there\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer openAISrv.Close()

	var out strings.Builder
	err := streamOpenAICompat(
		context.Background(),
		openAISrv.Client(),
		openAISrv.URL,
		"sk-test",
		"gpt-4o-mini",
		"system",
		"hello",
		func(ev string, payload any) error {
			if ev == "text_delta" {
				if m, ok := payload.(map[string]string); ok {
					out.WriteString(m["text"])
				}
			}
			return nil
		},
	)
	if err != nil || out.String() != "Hi there" {
		t.Fatalf("openai stream got %q err=%v", out.String(), err)
	}

	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Claude \"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n")
	}))
	defer anthSrv.Close()

	out.Reset()
	err = streamAnthropic(
		context.Background(),
		anthSrv.Client(),
		anthSrv.URL,
		"sk-ant",
		"claude-sonnet-4-5",
		"system",
		"hello",
		func(ev string, payload any) error {
			if ev == "text_delta" {
				if m, ok := payload.(map[string]string); ok {
					out.WriteString(m["text"])
				}
			}
			return nil
		},
	)
	if err != nil || out.String() != "Claude OK" {
		t.Fatalf("anthropic stream got %q err=%v", out.String(), err)
	}
}
