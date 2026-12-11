package editor

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// ElementReplacer replaces a project's persisted element tree during snapshot save.
type ElementReplacer interface {
	Replace(ctx context.Context, projectID string, elements []models.EditorElement) error
}

// SnapshotHandler serves project snapshot save/list/get/delete endpoints.
type SnapshotHandler struct {
	snapshotService SnapshotService
	elementRepo     ElementReplacer
}

// NewSnapshotHandler constructs a SnapshotHandler; dependencies may be nil to answer 503.
func NewSnapshotHandler(snapshotService SnapshotService, elementRepo ElementReplacer) *SnapshotHandler {
	return &SnapshotHandler{
		snapshotService: snapshotService,
		elementRepo:     elementRepo,
	}
}

// RegisterRoutes mounts snapshot endpoints onto r.
func (h *SnapshotHandler) RegisterRoutes(r *httpx.Router) {
	r.Project(fiber.MethodPost, "/snapshots/:projectid/save", "projectid", authz.PermSnapshotCreate, h.Save)
	r.Project(fiber.MethodGet, "/snapshots/:projectid", "projectid", authz.PermSnapshotView, h.ListByProject)
	r.Project(fiber.MethodGet, "/snapshots/:projectid/:snapshotid", "projectid", authz.PermSnapshotView, h.GetByID)
	r.Project(fiber.MethodDelete, "/snapshots/:projectid/:snapshotid", "projectid", authz.PermSnapshotDelete, h.Delete)
}

func (h *SnapshotHandler) ready(c fiber.Ctx, needElements bool) (bool, error) {
	if h.snapshotService == nil || (needElements && h.elementRepo == nil) {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Snapshots service is not configured"})
	}
	return true, nil
}

func (h *SnapshotHandler) Save(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, true); !ok {
		return err
	}
	projectID := ids[0]

	req := new(SaveSnapshotRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	if req.Id == "" {
		req.Id = uuid.NewString()
	}

	elements, err := h.decodeElements(req.Elements)
	if err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, "Invalid element structure", err)
	}

	snapshot, err := h.buildSnapshot(projectID, *req, elements)
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to build snapshot", err)
	}

	if err := h.saveSnapshot(c.RequestCtx(), projectID, userID, snapshot, elements); err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to save and sync snapshot")
	}

	return utils.SendSuccess(c, fiber.StatusCreated, "Snapshot saved successfully")
}

func (h *SnapshotHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	projectID := ids[0]

	snapshots, err := h.snapshotService.ListByProject(c.RequestCtx(), projectID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to get snapshots")
	}

	return utils.SendJSON(c, fiber.StatusOK, snapshots)
}

func (h *SnapshotHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "snapshotid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	projectID, snapshotID := ids[0], ids[1]

	snapshot, err := h.snapshotService.GetByIDForUser(c.RequestCtx(), projectID, snapshotID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Snapshot not found", "Failed to get snapshot")
	}

	return utils.SendJSON(c, fiber.StatusOK, snapshot)
}

func (h *SnapshotHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "snapshotid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	projectID, snapshotID := ids[0], ids[1]

	if err := h.snapshotService.DeleteForUser(c.RequestCtx(), snapshotID, projectID, userID); err != nil {
		return utils.RespondError(c, err, "Snapshot not found", "Failed to delete snapshot")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Snapshot deleted successfully")
}

func (h *SnapshotHandler) decodeElements(rawElements []any) ([]models.EditorElement, error) {
	elements := make([]models.EditorElement, len(rawElements))
	for i, e := range rawElements {
		ee, err := utils.ConvertToEditorElement(e)
		if err != nil {
			return nil, err
		}
		elements[i] = ee
	}
	return elements, nil
}

func (h *SnapshotHandler) buildSnapshot(projectID string, req SaveSnapshotRequest, elements []models.EditorElement) (models.Snapshot, error) {
	timestamp := time.Now()
	if req.Timestamp != 0 {
		timestamp = time.UnixMilli(req.Timestamp)
	}

	elementsJSON, err := json.Marshal(elements)
	if err != nil {
		return models.Snapshot{}, err
	}

	snapshotType := SnapshotTypeWorking
	if req.Type != "" {
		snapshotType = req.Type
	}

	return models.Snapshot{
		Id:        req.Id,
		ProjectId: projectID,
		Name:      req.Name,
		Type:      snapshotType,
		Elements:  elementsJSON,
		Timestamp: timestamp.UnixMilli(),
	}, nil
}

func (h *SnapshotHandler) saveSnapshot(ctx context.Context, projectID, userID string, snapshot models.Snapshot, elements []models.EditorElement) error {
	if err := h.snapshotService.SaveForUser(ctx, projectID, userID, &snapshot); err != nil {
		log.Printf("Error saving snapshot for project %s: %v", projectID, err)
		return err
	}

	log.Printf("Syncing %d elements for project %s", len(elements), projectID)
	if err := h.elementRepo.Replace(ctx, projectID, elements); err != nil {
		log.Printf("Error syncing elements for project %s: %v", projectID, err)
		return err
	}

	log.Printf("Successfully synced elements for project %s", projectID)
	return nil
}
