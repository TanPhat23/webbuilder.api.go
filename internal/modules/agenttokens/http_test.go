package agenttokens

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"
)

type tokenManagerStub struct {
	created []string
	revoked string
	err     error
}

func (s *tokenManagerStub) Create(_ context.Context, userID, name string) (string, models.AgentToken, error) {
	if s.err != nil {
		return "", models.AgentToken{}, s.err
	}
	s.created = append(s.created, userID+":"+name)
	return "wbk_secretvalue", models.AgentToken{Id: "t1", UserId: userID, Name: name, Prefix: "wbk_secr"}, nil
}
func (s *tokenManagerStub) List(context.Context, string) ([]models.AgentToken, error) {
	return []models.AgentToken{{Id: "t1", Name: "cli", Prefix: "wbk_secr", TokenHash: "must-never-be-serialised"}}, nil
}
func (s *tokenManagerStub) Revoke(_ context.Context, _, id string) error {
	if id == "missing" {
		return ErrTokenNotFound
	}
	s.revoked = id
	return nil
}

type tokenListFailStub struct {
	tokenManagerStub
	listErr, revokeErr error
}

func (s *tokenListFailStub) List(context.Context, string) ([]models.AgentToken, error) {
	return nil, s.listErr
}
func (s *tokenListFailStub) Revoke(context.Context, string, string) error { return s.revokeErr }

func tokenApp(stub AgentTokenManager) *fiber.App {
	app := fiber.New(configs.Fiber())
	h := NewHandler(stub, "https://mcp.example.test/")
	app.Use(func(c fiber.Ctx) error { c.Locals("userId", "user-1"); return c.Next() })
	app.Post("/agent-tokens", h.Create)
	app.Get("/agent-tokens", h.List)
	app.Delete("/agent-tokens/:id", h.Revoke)
	return app
}

func tokenAppWithUser(userID string, stub AgentTokenManager) *fiber.App {
	app := fiber.New(configs.Fiber())
	h := NewHandler(stub, "https://mcp.example.test")
	app.Use(func(c fiber.Ctx) error {
		if userID != "" {
			c.Locals("userId", userID)
		}
		return c.Next()
	})
	app.Post("/agent-tokens", h.Create)
	app.Get("/agent-tokens", h.List)
	app.Delete("/agent-tokens/:id", h.Revoke)
	return app
}

func sendJSON(t *testing.T, app *fiber.App, method, target, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestCreateReturnsTheSecretAndMcpUrlOnce(t *testing.T) {
	stub := &tokenManagerStub{}
	req := httptest.NewRequest("POST", "/agent-tokens", strings.NewReader(`{"name":"laptop"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := tokenApp(stub).Test(req)
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("status=%v err=%v", resp, err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body["token"] != "wbk_secretvalue" || body["mcpUrl"] != "https://mcp.example.test/mcp" || body["id"] != "t1" {
		t.Fatalf("body=%v", body)
	}
	if len(stub.created) != 1 || stub.created[0] != "user-1:laptop" {
		t.Fatalf("created=%v", stub.created)
	}
}

func TestListNeverReturnsSecretMaterial(t *testing.T) {
	resp, _ := tokenApp(&tokenManagerStub{}).Test(httptest.NewRequest("GET", "/agent-tokens", nil))
	raw, _ := io.ReadAll(resp.Body)
	for _, leak := range []string{"must-never-be-serialised", `"token"`, "tokenHash", "TokenHash"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("list leaked %q: %s", leak, string(raw))
		}
	}
}

func TestCreateMapsServiceErrors(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{{ErrBadName, 400}, {ErrTooManyTokens, 409}}
	for _, c := range cases {
		req := httptest.NewRequest("POST", "/agent-tokens", strings.NewReader(`{"name":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, _ := tokenApp(&tokenManagerStub{err: c.err}).Test(req)
		if resp.StatusCode != c.want {
			t.Fatalf("%v: status %d want %d", c.err, resp.StatusCode, c.want)
		}
	}
}

func TestRevokeStatuses(t *testing.T) {
	stub := &tokenManagerStub{}
	app := tokenApp(stub)
	if resp, _ := app.Test(httptest.NewRequest("DELETE", "/agent-tokens/t1", nil)); resp.StatusCode != 204 || stub.revoked != "t1" {
		t.Fatalf("status=%d revoked=%q", resp.StatusCode, stub.revoked)
	}
	if resp, _ := app.Test(httptest.NewRequest("DELETE", "/agent-tokens/missing", nil)); resp.StatusCode != 404 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestPublicMCPURL(t *testing.T) {
	t.Setenv("PUBLIC_MCP_URL", "")
	if got := PublicMCPURL(); got != "http://localhost:8090" {
		t.Fatalf("default = %q", got)
	}
	t.Setenv("PUBLIC_MCP_URL", "https://mcp.example.com")
	if got := PublicMCPURL(); got != "https://mcp.example.com" {
		t.Fatalf("configured = %q", got)
	}
}

func TestHandlerRejectsUnauthenticated(t *testing.T) {
	app := tokenAppWithUser("", &tokenManagerStub{})
	for _, c := range [][2]string{{"POST", "/agent-tokens"}, {"GET", "/agent-tokens"}, {"DELETE", "/agent-tokens/t1"}} {
		body := ""
		if c[0] == "POST" {
			body = `{"name":"x"}`
		}
		status, raw := sendJSON(t, app, c[0], c[1], body)
		if status != 401 || !strings.Contains(raw, "Unauthorized") {
			t.Fatalf("%s %s: status=%d body=%s", c[0], c[1], status, raw)
		}
	}
}

func TestCreateRejectsMalformedBody(t *testing.T) {
	stub := &tokenManagerStub{}
	status, raw := sendJSON(t, tokenAppWithUser("u1", stub), "POST", "/agent-tokens", `{`)
	if status != 400 || !strings.Contains(raw, "invalid body") {
		t.Fatalf("status=%d body=%s", status, raw)
	}
	if len(stub.created) != 0 {
		t.Fatalf("service must not be called, created=%v", stub.created)
	}
}

func TestInternalErrorsAreGeneric(t *testing.T) {
	errInternal := errors.New(`pq: connection to 10.0.0.5 refused for user "admin"`)
	status, raw := sendJSON(t, tokenAppWithUser("u1", &tokenManagerStub{err: errInternal}), "POST", "/agent-tokens", `{"name":"x"}`)
	if status != 500 || !strings.Contains(raw, "could not create token") || strings.Contains(raw, "10.0.0.5") {
		t.Fatalf("create: status=%d body=%s", status, raw)
	}

	fail := &tokenListFailStub{listErr: errInternal, revokeErr: errors.New("db down 10.0.0.5")}
	status, raw = sendJSON(t, tokenAppWithUser("u1", fail), "GET", "/agent-tokens", "")
	if status != 500 || !strings.Contains(raw, "could not list tokens") || strings.Contains(raw, "10.0.0.5") {
		t.Fatalf("list: status=%d body=%s", status, raw)
	}
	status, raw = sendJSON(t, tokenAppWithUser("u1", fail), "DELETE", "/agent-tokens/t1", "")
	if status != 500 || !strings.Contains(raw, "could not revoke token") || strings.Contains(raw, "10.0.0.5") {
		t.Fatalf("revoke: status=%d body=%s", status, raw)
	}
}

func TestHandlerRejectsAgentTokenSession(t *testing.T) {
	stub := &tokenManagerStub{}
	h := NewHandler(stub, "https://mcp.example.test")
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		auth.SetFiber(c, auth.Identity{UserID: "u1", AuthMethod: "agent_token"})
		return c.Next()
	})
	app.Post("/agent-tokens", h.Create)
	app.Get("/agent-tokens", h.List)
	app.Delete("/agent-tokens/:id", h.Revoke)

	for _, tc := range [][2]string{{"POST", "/agent-tokens"}, {"GET", "/agent-tokens"}, {"DELETE", "/agent-tokens/t1"}} {
		body := ""
		if tc[0] == "POST" {
			body = `{"name":"nested"}`
		}
		status, raw := sendJSON(t, app, tc[0], tc[1], body)
		if status != 403 || !strings.Contains(raw, "interactive session required") {
			t.Fatalf("%s %s: status=%d body=%s", tc[0], tc[1], status, raw)
		}
	}
	if len(stub.created) != 0 || stub.revoked != "" {
		t.Fatalf("service must not be invoked with agent_token auth: created=%v revoked=%q", stub.created, stub.revoked)
	}
}

func TestModuleRegisterRoutesEnforcesPrivateAuth(t *testing.T) {
	mod := New(Deps{Store: &memStore{}, MCPBaseURL: "https://mcp.example.test"})
	app := fiber.New()
	authMW := func(c fiber.Ctx) error {
		if c.Get("X-User") == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		c.Locals("userId", c.Get("X-User"))
		return c.Next()
	}
	router := httpx.NewRouter(app.Group("/api/v1"), authMW, nil)
	mod.RegisterRoutes(router)

	// Unauthenticated request fails with 401.
	status, _ := sendJSON(t, app, "GET", "/api/v1/agent-tokens", "")
	if status != 401 {
		t.Fatalf("unauthenticated GET status = %d, want 401", status)
	}

	// Authenticated create, list, revoke roundtrip.
	req := httptest.NewRequest("POST", "/api/v1/agent-tokens", strings.NewReader(`{"name":"laptop"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", "u1")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("create status=%v err=%v", resp, err)
	}
	var created struct {
		ID     string `json:"id"`
		Token  string `json:"token"`
		MCPURL string `json:"mcpUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || !strings.HasPrefix(created.Token, TokenPrefix) || created.MCPURL != "https://mcp.example.test/mcp" {
		t.Fatalf("unexpected create response: %+v", created)
	}

	req = httptest.NewRequest("GET", "/api/v1/agent-tokens", nil)
	req.Header.Set("X-User", "u1")
	resp, err = app.Test(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("list status=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), created.ID) || strings.Contains(string(raw), created.Token) {
		t.Fatalf("list body = %s", string(raw))
	}

	req = httptest.NewRequest("DELETE", "/api/v1/agent-tokens/"+created.ID, nil)
	req.Header.Set("X-User", "u1")
	resp, err = app.Test(req)
	if err != nil || resp.StatusCode != 204 {
		t.Fatalf("revoke status=%v err=%v", resp, err)
	}
}
