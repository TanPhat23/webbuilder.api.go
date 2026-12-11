package projects

import (
	"github.com/gofiber/fiber/v3"

	"my-go-app/pkg/utils"
)

func (h *ProjectHandler) GetPublicByDomain(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "domain")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	project, err := h.svc.GetPublicByDomain(c.RequestCtx(), ids[0])
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve project")
	}
	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) Publish(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	var req PublishProjectRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&req); err != nil {
			return err
		}
	}
	snap, project, err := h.svc.Publish(c.RequestCtx(), ids[0], userID, req.Note)
	if err != nil {
		return respondProjectError(c, err, "Failed to publish project")
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"snapshot": snap,
		"project":  project,
	})
}

func (h *ProjectHandler) Unpublish(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	project, err := h.svc.Unpublish(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to unpublish project")
	}
	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) ListPublishSnapshots(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	snaps, err := h.svc.ListPublishSnapshots(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to list publish snapshots")
	}
	return utils.SendJSON(c, fiber.StatusOK, snaps)
}

func (h *ProjectHandler) RollbackPublishSnapshot(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "snapshotId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	project, err := h.svc.RollbackPublishSnapshot(c.RequestCtx(), ids[0], userID, ids[1])
	if err != nil {
		return respondProjectError(c, err, "Failed to rollback publish snapshot")
	}
	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) UpdateDomain(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	var req UpdateDomainRequest
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	project, err := h.svc.UpdateDomain(c.RequestCtx(), ids[0], userID, req.CustomDomain)
	if err != nil {
		return respondProjectError(c, err, "Failed to update custom domain")
	}
	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) VerifyDomain(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	project, err := h.svc.VerifyDomain(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to verify custom domain")
	}
	return utils.SendJSON(c, fiber.StatusOK, project)
}
