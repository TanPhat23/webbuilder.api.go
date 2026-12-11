package projects

import (
	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// CollaboratorHandler serves project collaborator membership endpoints.
type CollaboratorHandler struct {
	svc CollaboratorServiceContract
}

// NewCollaboratorHandler constructs a CollaboratorHandler; svc may be nil to answer 503.
func NewCollaboratorHandler(svc CollaboratorServiceContract) *CollaboratorHandler {
	return &CollaboratorHandler{svc: svc}
}

// RegisterRoutes mounts collaborator HTTP endpoints onto r.
func (h *CollaboratorHandler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodPost, "/collaborators", h.Create)
	r.Project(fiber.MethodGet, "/collaborators/project/:projectid", "projectid", authz.PermCollaboratorView, h.ListByProject)
	r.Project(fiber.MethodPost, "/collaborators/project/:projectid/leave", "projectid", authz.PermProjectView, h.LeaveProject)
	r.Private(fiber.MethodGet, "/collaborators/:collaboratorid", h.GetByID)
	r.Private(fiber.MethodPatch, "/collaborators/:collaboratorid", h.UpdateRole)
	r.Private(fiber.MethodPatch, "/collaborators/:collaboratorid/role", h.UpdateRole)
	r.Private(fiber.MethodDelete, "/collaborators/:collaboratorid", h.Delete)
}

func (h *CollaboratorHandler) ready(c fiber.Ctx) (bool, error) {
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Collaborator service is not configured"})
	}
	return true, nil
}

func (h *CollaboratorHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	collaborators, err := h.svc.ListByProject(c.RequestCtx(), projectID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve collaborators")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"collaborators": collaborators})
}

func (h *CollaboratorHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "collaboratorid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	collaboratorID := ids[0]

	collaborator, err := h.svc.GetByID(c.RequestCtx(), collaboratorID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Collaborator not found", "Failed to retrieve collaborator")
	}

	return utils.SendJSON(c, fiber.StatusOK, collaborator)
}

func (h *CollaboratorHandler) UpdateRole(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "collaboratorid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	collaboratorID := ids[0]

	req := new(UpdateCollaboratorRoleRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if err := h.svc.UpdateRole(c.RequestCtx(), collaboratorID, userID, req.Role); err != nil {
		return utils.RespondError(c, err, "Collaborator not found", "Failed to update collaborator role")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"message": "Role updated successfully"})
}

func (h *CollaboratorHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "collaboratorid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	collaboratorID := ids[0]

	if err := h.svc.Delete(c.RequestCtx(), collaboratorID, userID); err != nil {
		return utils.RespondError(c, err, "Collaborator not found", "Failed to delete collaborator")
	}

	return utils.SendNoContent(c)
}

func (h *CollaboratorHandler) LeaveProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if err := h.svc.LeaveProject(c.RequestCtx(), projectID, userID); err != nil {
		return utils.RespondError(c, err, "Collaborator membership not found", "Failed to leave project")
	}

	return utils.SendNoContent(c)
}

func (h *CollaboratorHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(CreateCollaboratorRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	collaborator := &models.Collaborator{
		ProjectId: req.ProjectID,
		UserId:    req.UserID,
		Role:      req.Role,
	}

	created, err := h.svc.Create(c.RequestCtx(), userID, collaborator)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to create collaborator")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}
