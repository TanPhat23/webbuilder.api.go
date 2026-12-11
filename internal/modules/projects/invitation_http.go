package projects

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// InvitationHandler serves project invitation HTTP endpoints.
type InvitationHandler struct {
	svc InvitationServiceContract
}

// NewInvitationHandler constructs an InvitationHandler; svc may be nil to answer 503.
func NewInvitationHandler(svc InvitationServiceContract) *InvitationHandler {
	return &InvitationHandler{svc: svc}
}

// RegisterRoutes mounts invitation HTTP endpoints onto r.
func (h *InvitationHandler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodPost, "/invitations", h.Create)
	r.Private(fiber.MethodPost, "/invitations/accept", h.Accept)
	r.Private(fiber.MethodPost, "/invitations/:token/accept", h.Accept)
	r.Private(fiber.MethodGet, "/invitations", h.ListByProject)
	r.Private(fiber.MethodGet, "/invitations/project/:projectid", h.ListByProject)
	r.Private(fiber.MethodGet, "/invitations/project/:projectid/pending", h.ListPendingByProject)
	r.Private(fiber.MethodPatch, "/invitations/:invitationid/cancel", h.Cancel)
	r.Private(fiber.MethodPatch, "/invitations/:invitationid/status", h.UpdateStatus)
	r.Private(fiber.MethodDelete, "/invitations/:invitationid", h.Delete)
}

func (h *InvitationHandler) ready(c fiber.Ctx) (bool, error) {
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Invitation service is not configured"})
	}
	return true, nil
}

func (h *InvitationHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(models.CreateInvitationRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if req.Role == "" {
		req.Role = models.RoleEditor
	}

	invitation, err := h.svc.Create(c.RequestCtx(), req.ProjectID, req.Email, req.Role, userID)
	if err != nil {
		if errors.Is(err, authz.ErrForbidden) {
			return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
		}
		return utils.SendError(c, fiber.StatusBadRequest, "Failed to create invitation", err, userID)
	}

	return utils.SendJSON(c, fiber.StatusCreated, invitation)
}

func (h *InvitationHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if err := h.svc.RequireProjectOwnership(c.RequestCtx(), projectID, userID); err != nil {
		return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
	}

	invitations, err := h.svc.ListByProject(c.RequestCtx(), projectID, userID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve invitations")
	}

	return utils.SendJSON(c, fiber.StatusOK, invitations)
}

func (h *InvitationHandler) ListPendingByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if err := h.svc.RequireProjectOwnership(c.RequestCtx(), projectID, userID); err != nil {
		return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
	}

	invitations, err := h.svc.ListPendingByProject(c.RequestCtx(), projectID, userID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve pending invitations")
	}

	return utils.SendJSON(c, fiber.StatusOK, invitations)
}

func (h *InvitationHandler) Accept(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(models.AcceptInvitationRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if err := h.svc.Accept(c.RequestCtx(), req.Token, userID); err != nil {
		if errors.Is(err, authz.ErrForbidden) {
			return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
		}
		return utils.SendError(c, fiber.StatusBadRequest, "Failed to accept invitation", err, userID)
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"message": "Invitation accepted successfully"})
}

func (h *InvitationHandler) Cancel(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "invitationid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	invitationID := ids[0]

	invitation, err := h.svc.GetByID(c.RequestCtx(), invitationID)
	if err != nil {
		return utils.RespondError(c, err, "Invitation not found", "Failed to retrieve invitation")
	}

	if err := h.svc.RequireProjectOwnership(c.RequestCtx(), invitation.ProjectId, userID); err != nil {
		return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
	}

	if err := h.svc.Cancel(c.RequestCtx(), invitationID); err != nil {
		return utils.RespondError(c, err, "", "Failed to cancel invitation")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"message": "Invitation cancelled successfully"})
}

func (h *InvitationHandler) UpdateStatus(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "invitationid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	invitationID := ids[0]

	req := new(UpdateInvitationStatusRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	invitation, err := h.svc.GetByID(c.RequestCtx(), invitationID)
	if err != nil {
		return utils.RespondError(c, err, "Invitation not found", "Failed to retrieve invitation")
	}

	if err := h.svc.RequireProjectOwnership(c.RequestCtx(), invitation.ProjectId, userID); err != nil {
		return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
	}

	if err := h.svc.UpdateStatus(c.RequestCtx(), invitationID, req.Status); err != nil {
		return utils.RespondError(c, err, "", "Failed to update invitation status")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"message": "Invitation status updated successfully"})
}

func (h *InvitationHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "invitationid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	invitationID := ids[0]

	invitation, err := h.svc.GetByID(c.RequestCtx(), invitationID)
	if err != nil {
		return utils.RespondError(c, err, "Invitation not found", "Failed to retrieve invitation")
	}

	if err := h.svc.RequireProjectOwnership(c.RequestCtx(), invitation.ProjectId, userID); err != nil {
		return utils.SendError(c, fiber.StatusForbidden, "Access denied", err, userID)
	}

	if err := h.svc.Delete(c.RequestCtx(), invitationID); err != nil {
		return utils.RespondError(c, err, "", "Failed to delete invitation")
	}

	return utils.SendNoContent(c)
}
