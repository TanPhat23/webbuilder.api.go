package editor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"
)

const maxPageIDsPerRequest = 100

// PublishedProjectVerifiedKey is set in fiber locals by middleware that already
// confirmed the project is published, so the handler does not look it up again.
const PublishedProjectVerifiedKey = "publishedProjectVerified"

// PageAccessLister resolves project pages to omit protected-page elements on unauthenticated public reads.
type PageAccessLister interface {
	ListByProject(ctx context.Context, projectID string) ([]models.Page, error)
}

// ElementHandler serves public and private element read endpoints.
type ElementHandler struct {
	elementService ElementQueryService
	projects       ElementProjectAccess
	pages          PageAccessLister
}

// NewElementHandler constructs an ElementHandler; elementService or projects may be nil to answer 503.
func NewElementHandler(elementService ElementQueryService, projects ElementProjectAccess, pages PageAccessLister) *ElementHandler {
	return &ElementHandler{
		elementService: elementService,
		projects:       projects,
		pages:          pages,
	}
}

// RegisterRoutes mounts public and private element endpoints onto r.
func (h *ElementHandler) RegisterRoutes(r *httpx.Router, redisClient *redis.Client, projects httpx.PublicProjectGetter) {
	// Literal paths first: otherwise :projectid matches "by-pages" and the handler never runs.
	r.Public(fiber.MethodGet, "/elements/public/by-pages", h.ListPublicByPageIDs)
	r.Public(fiber.MethodGet, "/elements/public/:projectid", cachePublicPreview(redisClient, projects, "elements"), h.ListPublic)

	r.Private(fiber.MethodGet, "/elements/by-pages", h.ListByPageIDs)
	r.Private(fiber.MethodGet, "/elements/:projectid", h.List)
}

func (h *ElementHandler) ready(c fiber.Ctx) (bool, error) {
	if h.elementService == nil || h.projects == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Elements service is not configured"})
	}
	return true, nil
}

func (h *ElementHandler) protectedPageIDSet(c fiber.Ctx, projectID string) (map[string]bool, error) {
	if siteauth.HasValidInternalSecret(c.Get(siteauth.HeaderSiteInternalSecret)) {
		return nil, nil
	}
	if h.pages == nil {
		return nil, errors.New("page repository is required to verify page visibility")
	}
	pages, err := h.pages.ListByProject(c.RequestCtx(), projectID)
	if err != nil {
		return nil, err
	}
	protected := make(map[string]bool)
	for _, p := range pages {
		if p.RequireAuth || len(p.AllowedRoles) > 0 {
			protected[p.Id] = true
		}
	}
	return protected, nil
}

func (h *ElementHandler) List(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if err := h.requireAccess(c, projectID, userID); err != nil {
		return err
	}

	elements, err := h.elementService.List(c.RequestCtx(), projectID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve elements")
	}

	return utils.SendJSON(c, fiber.StatusOK, elements)
}

func (h *ElementHandler) ListPublic(c fiber.Ctx) error {
	projectID, err := utils.RequireParam(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	if err := h.requirePublished(c, projectID); err != nil {
		return err
	}
	protectedPages, err := h.protectedPageIDSet(c, projectID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to verify page visibility")
	}

	if loader, ok := h.projects.(PublishSnapshotLoader); ok {
		if snap, snapErr := loader.GetActivePublishSnapshot(c.RequestCtx(), projectID); snapErr == nil && snap != nil {
			var snapElements []models.Element
			if uErr := json.Unmarshal(snap.Elements, &snapElements); uErr == nil {
				editorElements := make([]models.EditorElement, 0, len(snapElements))
				for i := range snapElements {
					el := snapElements[i]
					if el.PageId != nil && protectedPages[*el.PageId] {
						continue
					}
					editorElements = append(editorElements, &el)
				}
				return utils.SendJSON(c, fiber.StatusOK, utils.BuildElementTree(editorElements))
			}
		}
	}

	elements, err := h.elementService.List(c.RequestCtx(), projectID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve elements")
	}
	if len(protectedPages) > 0 {
		filtered := make([]models.EditorElement, 0, len(elements))
		for _, elem := range elements {
			el := elem.GetElement()
			if el != nil && el.PageId != nil && protectedPages[*el.PageId] {
				continue
			}
			filtered = append(filtered, elem)
		}
		elements = filtered
	}

	return utils.SendJSON(c, fiber.StatusOK, elements)
}

func (h *ElementHandler) ListByPageIDs(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID, pageIDs, err := pageIDsFromQuery(c)
	if err != nil {
		return err
	}
	if err := h.requireAccess(c, projectID, userID); err != nil {
		return err
	}

	return h.sendPageElements(c, projectID, pageIDs)
}

func (h *ElementHandler) ListPublicByPageIDs(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID, pageIDs, err := pageIDsFromQuery(c)
	if err != nil {
		return err
	}
	if err := h.requirePublished(c, projectID); err != nil {
		return err
	}
	protectedPages, err := h.protectedPageIDSet(c, projectID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to verify page visibility")
	}
	if len(protectedPages) > 0 {
		publicPageIDs := make([]string, 0, len(pageIDs))
		for _, pid := range pageIDs {
			if !protectedPages[pid] {
				publicPageIDs = append(publicPageIDs, pid)
			}
		}
		pageIDs = publicPageIDs
		if len(pageIDs) == 0 {
			return utils.SendJSON(c, fiber.StatusOK, []models.EditorElement{})
		}
	}

	if loader, ok := h.projects.(PublishSnapshotLoader); ok {
		if snap, snapErr := loader.GetActivePublishSnapshot(c.RequestCtx(), projectID); snapErr == nil && snap != nil {
			var snapElements []models.Element
			if uErr := json.Unmarshal(snap.Elements, &snapElements); uErr == nil {
				wanted := make(map[string]bool, len(pageIDs))
				for _, pid := range pageIDs {
					wanted[pid] = true
				}
				editorElements := make([]models.EditorElement, 0, len(snapElements))
				for i := range snapElements {
					el := snapElements[i]
					if el.PageId != nil && wanted[*el.PageId] {
						editorElements = append(editorElements, &el)
					}
				}
				return utils.SendJSON(c, fiber.StatusOK, utils.BuildElementTree(editorElements))
			}
		}
	}

	return h.sendPageElements(c, projectID, pageIDs)
}

func (h *ElementHandler) sendPageElements(c fiber.Ctx, projectID string, pageIDs []string) error {
	elements, err := h.elementService.ListByPageIDs(c.RequestCtx(), projectID, pageIDs)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve elements")
	}

	return utils.SendJSON(c, fiber.StatusOK, elements)
}

func (h *ElementHandler) requireAccess(c fiber.Ctx, projectID, userID string) error {
	_, err := h.projects.GetWithAccess(c.RequestCtx(), projectID, userID)
	if err == nil {
		return nil
	}
	return projectAccessFiberError(err, "Failed to verify project access")
}

func (h *ElementHandler) requirePublished(c fiber.Ctx, projectID string) error {
	if verified, _ := c.Locals(PublishedProjectVerifiedKey).(bool); verified {
		return nil
	}
	project, err := h.projects.GetPublicByID(c.RequestCtx(), projectID)
	switch {
	case isProjectNotFound(err):
		return fiber.NewError(fiber.StatusNotFound, "Project not found")
	case err != nil:
		return fiber.NewError(fiber.StatusInternalServerError, "Failed to verify publication")
	case project == nil || !project.Published:
		return fiber.NewError(fiber.StatusNotFound, "Project not found")
	}
	return nil
}

func pageIDsFromQuery(c fiber.Ctx) (string, []string, error) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	if projectID == "" {
		return "", nil, fiber.NewError(fiber.StatusBadRequest, "projectId query parameter is required")
	}

	pageIDsParam := c.Query("pageIds")
	if pageIDsParam == "" {
		return "", nil, fiber.NewError(fiber.StatusBadRequest, "pageIds query parameter is required")
	}

	var pageIDs []string
	for _, id := range strings.Split(pageIDsParam, ",") {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			pageIDs = append(pageIDs, trimmed)
		}
	}

	if len(pageIDs) == 0 {
		return "", nil, fiber.NewError(fiber.StatusBadRequest, "At least one valid pageId is required")
	}
	if len(pageIDs) > maxPageIDsPerRequest {
		return "", nil, fiber.NewError(fiber.StatusBadRequest, "Too many pageIds")
	}

	return projectID, pageIDs, nil
}
