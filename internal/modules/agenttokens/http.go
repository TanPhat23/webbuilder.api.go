package agenttokens

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// AgentTokenManager is the service contract consumed by agent token HTTP handlers.
type AgentTokenManager interface {
	Create(ctx context.Context, userID, name string) (string, models.AgentToken, error)
	List(ctx context.Context, userID string) ([]models.AgentToken, error)
	Revoke(ctx context.Context, userID, id string) error
}

// Handler serves personal agent token management routes.
type Handler struct {
	tokens AgentTokenManager
	// mcpBaseURL is the public address of the MCP service; the editor prints
	// mcpBaseURL + "/mcp" for the user to paste into their CLI.
	mcpBaseURL string
}

// NewHandler constructs an agent tokens Handler.
func NewHandler(tokens AgentTokenManager, mcpBaseURL string) *Handler {
	return &Handler{tokens: tokens, mcpBaseURL: strings.TrimRight(mcpBaseURL, "/")}
}

// PublicMCPURL is read at startup from PUBLIC_MCP_URL (for example
// https://mcp.example.com). The default suits local development.
func PublicMCPURL() string {
	if v := os.Getenv("PUBLIC_MCP_URL"); v != "" {
		return v
	}
	return "http://localhost:8090"
}

// RegisterRoutes mounts the agent token endpoints onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodPost, "/agent-tokens", h.Create)
	r.Private(fiber.MethodGet, "/agent-tokens", h.List)
	r.Private(fiber.MethodDelete, "/agent-tokens/:id", h.Revoke)
}

func requireInteractiveUser(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if id, ok := auth.FromFiber(c); ok && id.AuthMethod == "agent_token" {
		return "", false, c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "agent tokens cannot manage agent tokens; interactive session required",
		})
	}
	return userID, true, nil
}

func (h *Handler) Create(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if h.tokens == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "agent tokens service is not configured"})
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
	}
	secret, tok, err := h.tokens.Create(c.Context(), userID, body.Name)
	switch {
	case errors.Is(err, ErrBadName):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, ErrTooManyTokens):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not create token"})
	}
	// The secret appears in this response only.
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"id": tok.Id, "name": tok.Name, "prefix": tok.Prefix, "createdAt": tok.CreatedAt,
		"token": secret, "mcpUrl": h.mcpBaseURL + "/mcp",
	})
}

func (h *Handler) List(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if h.tokens == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "agent tokens service is not configured"})
	}
	tokens, err := h.tokens.List(c.Context(), userID)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not list tokens"})
	}
	return c.JSON(tokens)
}

func (h *Handler) Revoke(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if h.tokens == nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "agent tokens service is not configured"})
	}
	err = h.tokens.Revoke(c.Context(), userID, c.Params("id"))
	if errors.Is(err, ErrTokenNotFound) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "token not found"})
	}
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not revoke token"})
	}
	return c.SendStatus(fiber.StatusNoContent)
}
