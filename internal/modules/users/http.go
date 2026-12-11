package users

import (
	"log"
	"strings"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// Handler serves private user lookup and search endpoints.
type Handler struct {
	svc UserService
}

// NewHandler constructs a users Handler; svc may be nil to answer 503.
func NewHandler(svc UserService) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts the user endpoints on r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/users/search", h.Search)
	r.Private(fiber.MethodGet, "/users/email/:email", h.GetByEmail)
	r.Private(fiber.MethodGet, "/users/username/:username", h.GetByUsername)
	r.Private(fiber.MethodGet, "/users/:userid", h.Search)
}

func (h *Handler) ready(c fiber.Ctx) bool {
	if h.svc != nil {
		return true
	}
	_ = utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Users service is not enabled on this server"})
	return false
}

func (h *Handler) Search(c fiber.Ctx) error {
	if !h.ready(c) {
		return nil
	}
	query := strings.TrimSpace(c.Query("q"))
	if query == "" {
		return fiber.NewError(fiber.StatusBadRequest, "Query parameter 'q' is required")
	}
	if len([]rune(query)) < 2 {
		return fiber.NewError(fiber.StatusBadRequest, "Query parameter 'q' must be at least 2 characters")
	}

	users, err := h.svc.Search(c.RequestCtx(), query)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to search users")
	}

	log.Printf("Found %d users matching query '%s'\n", len(users), query)
	return utils.SendJSON(c, fiber.StatusOK, users)
}

func (h *Handler) GetByEmail(c fiber.Ctx) error {
	if !h.ready(c) {
		return nil
	}
	email, err := utils.RequireParam(c, "email")
	if err != nil {
		return err
	}

	user, err := h.svc.GetByEmail(c.RequestCtx(), email)
	if err != nil {
		return utils.RespondError(c, err, "User not found", "Failed to retrieve user")
	}

	return utils.SendJSON(c, fiber.StatusOK, user)
}

func (h *Handler) GetByUsername(c fiber.Ctx) error {
	if !h.ready(c) {
		return nil
	}
	username, err := utils.RequireParam(c, "username")
	if err != nil {
		return err
	}

	user, err := h.svc.GetByUsername(c.RequestCtx(), username)
	if err != nil {
		return utils.RespondError(c, err, "User not found", "Failed to retrieve user")
	}

	return utils.SendJSON(c, fiber.StatusOK, user)
}
