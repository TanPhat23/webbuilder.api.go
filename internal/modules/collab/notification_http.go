package collab

import (
	"errors"
	"strconv"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
)

// NotificationHandler serves notification HTTP endpoints.
type NotificationHandler struct {
	repo NotificationRepository
}

// NewNotificationHandler constructs a NotificationHandler; repo may be nil to answer 503.
func NewNotificationHandler(repo NotificationRepository) *NotificationHandler {
	return &NotificationHandler{repo: repo}
}

// RegisterRoutes mounts notification endpoints onto r.
func (h *NotificationHandler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/notifications", h.List)
	r.Private(fiber.MethodPost, "/notifications/read-all", h.MarkAllRead)
	r.Private(fiber.MethodPost, "/notifications/profile-update", h.CreateProfileUpdate)
	r.Private(fiber.MethodPatch, "/notifications/:id", h.SetRead)
}

func (h *NotificationHandler) ready(c fiber.Ctx) (bool, error) {
	if h.repo == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Notifications service is not configured"})
	}
	return true, nil
}

// List lists the caller's latest notifications with stats.
// Query: filter (all|unread|<type>), search, limit (max 50).
func (h *NotificationHandler) List(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	list, err := h.repo.ListForUser(c.RequestCtx(), userID, models.NotificationFilter{
		Filter: c.Query("filter", "all"),
		Search: c.Query("search"),
		Limit:  limit,
	})
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to fetch notifications", err, userID)
	}
	return utils.SendJSON(c, fiber.StatusOK, list)
}

type setNotificationReadRequest struct {
	Read *bool `json:"read"`
}

// SetRead marks one of the caller's notifications read (default)
// or unread.
func (h *NotificationHandler) SetRead(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	var req setNotificationReadRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&req); err != nil {
			return err
		}
	}
	read := true
	if req.Read != nil {
		read = *req.Read
	}
	n, err := h.repo.SetRead(c.RequestCtx(), userID, ids[0], read)
	if errors.Is(err, ErrNotificationNotFound) {
		return utils.SendError(c, fiber.StatusNotFound, "Notification not found", err, userID)
	}
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to update notification", err, userID)
	}
	return utils.SendJSON(c, fiber.StatusOK, n)
}

// MarkAllRead marks every unread notification of the caller as read.
func (h *NotificationHandler) MarkAllRead(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	if err := h.repo.MarkAllRead(c.RequestCtx(), userID); err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to mark notifications as read", err, userID)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"success": true})
}

type profileUpdateRequest struct {
	Description string `json:"description" validate:"max=2000"`
}

// CreateProfileUpdate records a "Profile Updated" notification for the caller.
func (h *NotificationHandler) CreateProfileUpdate(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	var req profileUpdateRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&req); err != nil {
			return err
		}
	}
	if req.Description == "" {
		req.Description = "You updated your profile information."
	}
	n := &models.Notification{
		UserId:      userID,
		Type:        "settings",
		Title:       "Profile Updated",
		Description: req.Description,
	}
	if err := h.repo.Create(c.RequestCtx(), n); err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to create notification", err, userID)
	}
	return utils.SendJSON(c, fiber.StatusCreated, fiber.Map{"success": true})
}
