package users

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// Handler serves private user lookup, search, and self-profile endpoints.
type Handler struct {
	svc UserService
}

// NewHandler constructs a users Handler; svc may be nil to answer 503.
func NewHandler(svc UserService) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts the user endpoints on r.
// /users/me is registered before /users/:userid so it is never shadowed.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/users/me", h.GetMe)
	r.Private(fiber.MethodPatch, "/users/me", h.UpdateMe)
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

// GetMe returns the authenticated user's profile.
func (h *Handler) GetMe(c fiber.Ctx) error {
	if !h.ready(c) {
		return nil
	}
	id, ok := auth.FromFiber(c)
	if !ok {
		return utils.SendError(c, fiber.StatusUnauthorized, "Unauthorized", nil)
	}

	user, err := h.svc.GetByID(c.RequestCtx(), id.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) || strings.Contains(err.Error(), "does not exist") {
			return utils.SendError(c, fiber.StatusNotFound, "User not found", err)
		}
		return utils.RespondError(c, err, "User not found", "Failed to retrieve user profile")
	}

	return utils.SendJSON(c, fiber.StatusOK, ToProfileResponse(user))
}

type patchProfileRequest struct {
	FirstName OptionalString `json:"firstName"`
	LastName  OptionalString `json:"lastName"`
	Username  OptionalString `json:"username"`
	Bio       OptionalString `json:"bio"`
	Address   OptionalString `json:"address"`
	ImageUrl  OptionalString `json:"imageUrl"`
}

func (o *OptionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return errors.New("field must be a string or null")
	}
	o.Value = &s
	return nil
}

// UpdateMe updates editable fields on the authenticated user's profile.
// Agent tokens are explicitly forbidden from mutating profile fields.
func (h *Handler) UpdateMe(c fiber.Ctx) error {
	if !h.ready(c) {
		return nil
	}
	id, ok := auth.FromFiber(c)
	if !ok {
		return utils.SendError(c, fiber.StatusUnauthorized, "Unauthorized", nil)
	}
	if id.AuthMethod == "agent_token" {
		return utils.SendError(c, fiber.StatusForbidden, "Agent tokens cannot modify user profiles", nil)
	}

	var req patchProfileRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, "Invalid JSON payload", err)
	}

	updated, err := h.svc.UpdateProfile(c.RequestCtx(), id.UserID, ProfileUpdate{
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Username:  req.Username,
		Bio:       req.Bio,
		Address:   req.Address,
		ImageUrl:  req.ImageUrl,
	})
	if err != nil {
		var inputErr *InputError
		if errors.As(err, &inputErr) {
			return utils.SendError(c, fiber.StatusBadRequest, inputErr.Message, nil)
		}
		if errors.Is(err, ErrUsernameTaken) {
			return utils.SendError(c, fiber.StatusConflict, "Username is already taken", nil)
		}
		if errors.Is(err, ErrUserNotFound) || strings.Contains(err.Error(), "does not exist") {
			return utils.SendError(c, fiber.StatusNotFound, "User not found", err)
		}
		return utils.RespondError(c, err, "User not found", "Failed to update user profile")
	}

	return utils.SendJSON(c, fiber.StatusOK, ToProfileResponse(updated))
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
