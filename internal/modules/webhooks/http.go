package webhooks

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// Handler serves project webhook CRUD, delivery history, and test endpoints.
type Handler struct {
	svc WebhookService
}

// NewHandler constructs a webhooks Handler; svc may be nil to answer 503.
func NewHandler(svc WebhookService) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts the webhook endpoints on r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Project(fiber.MethodGet, "/projects/:projectid/webhooks", "projectid", authz.PermCMSView, h.List)
	r.Project(fiber.MethodPost, "/projects/:projectid/webhooks", "projectid", authz.PermCMSEdit, h.Create)
	r.Project(fiber.MethodPatch, "/projects/:projectid/webhooks/:webhookId", "projectid", authz.PermCMSEdit, h.Update)
	r.Project(fiber.MethodDelete, "/projects/:projectid/webhooks/:webhookId", "projectid", authz.PermCMSEdit, h.Delete)
	r.Project(fiber.MethodGet, "/projects/:projectid/webhooks/:webhookId/deliveries", "projectid", authz.PermCMSView, h.ListDeliveries)
	r.Project(fiber.MethodPost, "/projects/:projectid/webhooks/:webhookId/test", "projectid", authz.PermCMSEdit, h.SendTest)
}

func (h *Handler) ready(c fiber.Ctx) bool {
	if h.svc != nil {
		return true
	}
	_ = utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Webhooks are not enabled on this server"})
	return false
}

func (h *Handler) List(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	webhooks, err := h.svc.ListByProjectForUser(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to list webhooks")
	}
	return utils.SendJSON(c, fiber.StatusOK, webhooks)
}

func (h *Handler) Create(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	req := new(CreateWebhookRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	created, err := h.svc.CreateForUser(c.RequestCtx(), ids[0], userID, req)
	if err != nil {
		if errors.Is(err, ErrBlockedWebhookURL) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return utils.RespondError(c, err, "Project or collection not found", "Failed to create webhook")
	}
	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *Handler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "webhookId")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	req := new(UpdateWebhookRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	updated, err := h.svc.UpdateForUser(c.RequestCtx(), ids[0], ids[1], userID, req)
	if err != nil {
		if errors.Is(err, ErrBlockedWebhookURL) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		if errors.Is(err, ErrWebhookNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Webhook not found"})
		}
		return utils.RespondError(c, err, "Webhook not found", "Failed to update webhook")
	}
	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *Handler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "webhookId")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	if err := h.svc.DeleteForUser(c.RequestCtx(), ids[0], ids[1], userID); err != nil {
		if errors.Is(err, ErrWebhookNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Webhook not found"})
		}
		return utils.RespondError(c, err, "Webhook not found", "Failed to delete webhook")
	}
	return utils.SendNoContent(c)
}

func (h *Handler) ListDeliveries(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "webhookId")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	limit := utils.ParsePositiveIntQuery(c, "limit", 25)
	deliveries, err := h.svc.ListDeliveriesForUser(c.RequestCtx(), ids[0], ids[1], userID, limit)
	if err != nil {
		if errors.Is(err, ErrWebhookNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Webhook not found"})
		}
		return utils.RespondError(c, err, "Webhook not found", "Failed to list webhook deliveries")
	}
	return utils.SendJSON(c, fiber.StatusOK, deliveries)
}

func (h *Handler) SendTest(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "webhookId")
	if err != nil {
		return err
	}
	if !h.ready(c) {
		return nil
	}
	delivery, err := h.svc.SendTestWebhookForUser(c.RequestCtx(), ids[0], ids[1], userID)
	if err != nil {
		if errors.Is(err, ErrWebhookNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Webhook not found"})
		}
		return utils.RespondError(c, err, "Webhook not found", "Failed to send test webhook")
	}
	return utils.SendJSON(c, fiber.StatusOK, delivery)
}
