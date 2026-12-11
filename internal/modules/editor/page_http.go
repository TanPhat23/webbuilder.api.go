package editor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf16"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"
)

const (
	maxCodePreambleBytes      = 250_000
	maxCodePreamblePartLength = 50_000
	maxCompiledJsLength       = 150_000
	maxCodeProgramBytes       = 100_000
)

var codePreambleRequiredKeys = []string{"imports", "top", "body"}

var pageAllowedCols = map[string]string{
	"name":          "Name",
	"slug":          "Slug",
	"type":          "Type",
	"styles":        "Styles",
	"contentTypeId": "ContentTypeId",
	"requireAuth":   "RequireAuth",
	"allowedRoles":  "AllowedRoles",
	"codePreamble":  "CodePreamble",
}

// PublishSnapshotLoader is optionally implemented by the projects repository
// to serve published pages and elements from the active PublishSnapshot.
type PublishSnapshotLoader interface {
	GetActivePublishSnapshot(ctx context.Context, projectID string) (*models.PublishSnapshot, error)
}

// PageHandler serves page CRUD and public page endpoints.
type PageHandler struct {
	pageService PageService
	snapshots   PublishSnapshotLoader
}

// NewPageHandler constructs a PageHandler; pageService may be nil to answer 503.
func NewPageHandler(pageService PageService) *PageHandler {
	return &PageHandler{pageService: pageService}
}

// RegisterRoutes mounts page HTTP endpoints onto r.
func (h *PageHandler) RegisterRoutes(r *httpx.Router, redisClient *redis.Client, projects httpx.PublicProjectGetter) {
	if loader, ok := projects.(PublishSnapshotLoader); ok {
		h.snapshots = loader
	}
	r.Public(fiber.MethodGet, "/pages/public/:projectid", cachePublicPreview(redisClient, projects, "route-pages"), h.ListPublic)
	r.Public(fiber.MethodGet, "/pages/public/:projectid/:pageid", h.GetPublicByID)

	r.Private(fiber.MethodGet, "/pages/:projectid", h.ListByProject)
	r.Project(fiber.MethodGet, "/pages/:projectid/:pageid", "projectid", authz.PermPageView, h.GetByID)
	r.Project(fiber.MethodPost, "/pages/:projectid", "projectid", authz.PermPageCreate, h.Create)
	r.Project(fiber.MethodPatch, "/pages/:projectid/:pageid", "projectid", authz.PermPageEdit, h.Update)
	r.Project(fiber.MethodDelete, "/pages/:projectid/:pageid", "projectid", authz.PermPageDelete, h.Delete)
}

func (h *PageHandler) ready(c fiber.Ctx) (bool, error) {
	if h.pageService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Pages service is not configured"})
	}
	return true, nil
}

func redactProtectedPageSecrets(page *models.Page) {
	if page != nil && (page.RequireAuth || len(page.AllowedRoles) > 0) {
		page.CodePreamble = nil
		page.Logic = nil
	}
}

func (h *PageHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "pageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID, pageID := ids[0], ids[1]

	if err := h.pageService.DeleteForUser(c.RequestCtx(), pageID, projectID, userID); err != nil {
		return utils.RespondError(c, err, "Page not found or not owned by user", "Failed to delete page")
	}

	return utils.SendNoContent(c)
}

func (h *PageHandler) ListByProject(c fiber.Ctx) error {
	userID, _ := c.Locals("userId").(string)
	return h.listByProject(c, userID, true)
}

func (h *PageHandler) ListPublic(c fiber.Ctx) error {
	return h.listByProject(c, "", siteauth.HasValidInternalSecret(c.Get(siteauth.HeaderSiteInternalSecret)))
}

func (h *PageHandler) listByProject(c fiber.Ctx, userID string, includeProtectedSecrets bool) error {
	ids, err := utils.RequireParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if userID == "" && h.snapshots != nil {
		if snap, snapErr := h.snapshots.GetActivePublishSnapshot(c.RequestCtx(), projectID); snapErr == nil && snap != nil {
			var pages []models.Page
			if uErr := json.Unmarshal(snap.Pages, &pages); uErr == nil {
				if !includeProtectedSecrets {
					for i := range pages {
						redactProtectedPageSecrets(&pages[i])
					}
				}
				return utils.SendJSON(c, fiber.StatusOK, pages)
			}
		}
	}

	pages, err := h.pageService.ListByProject(c.RequestCtx(), projectID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve pages")
	}
	if !includeProtectedSecrets {
		for i := range pages {
			redactProtectedPageSecrets(&pages[i])
		}
	}

	return utils.SendJSON(c, fiber.StatusOK, pages)
}

func (h *PageHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "pageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID, pageID := ids[0], ids[1]

	page, err := h.pageService.GetByIDForUser(c.RequestCtx(), projectID, pageID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Page not found", "Failed to retrieve page")
	}

	return utils.SendJSON(c, fiber.StatusOK, page)
}

// GetPublicByID serves a page of a published project; anything else is not found.
func (h *PageHandler) GetPublicByID(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "projectid", "pageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	if h.snapshots != nil {
		if snap, snapErr := h.snapshots.GetActivePublishSnapshot(c.RequestCtx(), ids[0]); snapErr == nil && snap != nil {
			var pages []models.Page
			if uErr := json.Unmarshal(snap.Pages, &pages); uErr == nil {
				for i := range pages {
					if pages[i].Id == ids[1] {
						p := pages[i]
						if !siteauth.HasValidInternalSecret(c.Get(siteauth.HeaderSiteInternalSecret)) {
							redactProtectedPageSecrets(&p)
						}
						return utils.SendJSON(c, fiber.StatusOK, &p)
					}
				}
				return utils.SendError(c, fiber.StatusNotFound, "Page not found", nil)
			}
		}
	}
	page, err := h.pageService.GetPublicByID(c.RequestCtx(), ids[0], ids[1])
	if err != nil {
		return utils.RespondError(c, err, "Page not found", "Failed to retrieve page")
	}
	if !siteauth.HasValidInternalSecret(c.Get(siteauth.HeaderSiteInternalSecret)) {
		redactProtectedPageSecrets(page)
	}
	return utils.SendJSON(c, fiber.StatusOK, page)
}

func (h *PageHandler) Create(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	req := new(CreatePageRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	if err := validateCodePreamble(req.CodePreamble); err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
	}
	var codePreamble json.RawMessage
	if !isJSONNull(req.CodePreamble) {
		codePreamble = req.CodePreamble
	}

	now := time.Now()
	pageID := req.Id
	if pageID == "" {
		pageID = uuid.New().String()
	}
	pageSlug := ""
	if req.Type != models.PageTypeComponent {
		if req.Slug != nil {
			normalized, err := models.NormalizeExplicitSlugForType(*req.Slug, req.Type)
			if err != nil {
				return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
			}
			pageSlug = normalized
		} else {
			pageSlug = models.SlugifyPageName(req.Name)
		}
	}

	var contentTypeID *string
	if req.ContentTypeId != nil && *req.ContentTypeId != "" {
		v := *req.ContentTypeId
		contentTypeID = &v
	}
	var allowedRoles models.StringSlice
	if req.AllowedRoles != nil && req.Type != models.PageTypeComponent {
		normalizedRoles, roleErr := models.NormalizeAllowedRoles(req.AllowedRoles)
		if roleErr != nil {
			return utils.SendError(c, fiber.StatusBadRequest, roleErr.Error(), roleErr, userID)
		}
		allowedRoles = normalizedRoles
	}
	requireAuth := ((req.RequireAuth != nil && *req.RequireAuth) || len(allowedRoles) > 0) && req.Type != models.PageTypeComponent

	page := &models.Page{
		Id:            pageID,
		Name:          req.Name,
		Slug:          pageSlug,
		Type:          req.Type,
		ContentTypeId: contentTypeID,
		RequireAuth:   requireAuth,
		AllowedRoles:  allowedRoles,
		Styles:        req.Styles,
		CodePreamble:  codePreamble,
		ProjectId:     projectID,
		AuditFields: models.AuditFields{
			CreatedAt: now,
			UpdatedAt: now,
		},
	}

	createdPage, err := h.pageService.CreateForUser(c.RequestCtx(), page, userID)
	if isProjectUnauthorized(err) {
		return utils.SendError(c, fiber.StatusForbidden, "You cannot add pages to this project", err, userID)
	}
	if errors.Is(err, ErrPageNameTaken) {
		return utils.SendError(c, fiber.StatusConflict, "A page with this name already exists in the project", err, userID)
	}
	if errors.Is(err, ErrInvalidPageSlug) {
		return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
	}
	if errors.Is(err, ErrPageSlugTaken) {
		return utils.SendError(c, fiber.StatusConflict, "A page with this URL path already exists in the project", err, userID)
	}
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to create page")
	}

	return utils.SendJSON(c, fiber.StatusCreated, createdPage)
}

func (h *PageHandler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid", "pageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID, pageID := ids[0], ids[1]

	req := new(UpdatePageRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	if err := validateCodePreamble(req.CodePreamble); err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
	}

	rawBody := map[string]any{}
	utils.SetIfNotNil(rawBody, "name", req.Name)
	if req.Slug != nil {
		slugType := models.PageTypeDynamic
		if req.Type != nil {
			slugType = *req.Type
		}
		normalized, err := models.NormalizeExplicitSlugForType(*req.Slug, slugType)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
		}
		rawBody["slug"] = normalized
	}
	utils.SetIfNotNil(rawBody, "type", req.Type)
	if req.ContentTypeId != nil {
		if *req.ContentTypeId == "" {
			rawBody["contentTypeId"] = nil
		} else {
			rawBody["contentTypeId"] = *req.ContentTypeId
		}
	}
	if req.Styles != nil {
		rawBody["styles"] = req.Styles
	}
	utils.SetIfNotNil(rawBody, "requireAuth", req.RequireAuth)
	if req.RequireAuth != nil && !*req.RequireAuth && req.AllowedRoles == nil {
		rawBody["allowedRoles"] = models.StringSlice{}
	}
	if req.AllowedRoles != nil {
		normalizedRoles, roleErr := models.NormalizeAllowedRoles(req.AllowedRoles)
		if roleErr != nil {
			return utils.SendError(c, fiber.StatusBadRequest, roleErr.Error(), roleErr, userID)
		}
		rawBody["allowedRoles"] = normalizedRoles
		if len(normalizedRoles) > 0 {
			rawBody["requireAuth"] = true
		}
	}
	if len(req.CodePreamble) > 0 {
		if isJSONNull(req.CodePreamble) {
			rawBody["codePreamble"] = nil
		} else {
			rawBody["codePreamble"] = req.CodePreamble
		}
	}

	updates, err := utils.BuildColumnUpdates(rawBody, pageAllowedCols)
	if err != nil {
		return err
	}
	if err := utils.RequireUpdates(updates); err != nil {
		return err
	}

	if err := h.pageService.UpdateFieldsForUser(c.RequestCtx(), projectID, pageID, userID, updates); err != nil {
		if errors.Is(err, ErrInvalidPageSlug) {
			return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err, userID)
		}
		if errors.Is(err, ErrPageNameTaken) {
			return utils.SendError(c, fiber.StatusConflict, "A page with this name already exists in the project", err, userID)
		}
		if errors.Is(err, ErrPageSlugTaken) {
			return utils.SendError(c, fiber.StatusConflict, "A page with this URL path already exists in the project", err, userID)
		}
		return utils.RespondError(c, err, "Page not found", "Failed to update page")
	}

	updated, err := h.pageService.GetByIDForUser(c.RequestCtx(), projectID, pageID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Page not found", "Failed to fetch updated page")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func validateCodePreamble(raw json.RawMessage) error {
	if isJSONNull(raw) {
		return nil
	}
	if len(raw) > maxCodePreambleBytes {
		return fmt.Errorf("codePreamble must be %d bytes or fewer", maxCodePreambleBytes)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("codePreamble must be a JSON object")
	}
	for key, value := range fields {
		switch key {
		case "version":
			var version float64
			if isJSONNull(value) || json.Unmarshal(value, &version) != nil {
				return errors.New("codePreamble.version must be a number")
			}
		case "imports", "top", "body":
			if err := checkCodePreambleString(key, value, maxCodePreamblePartLength); err != nil {
				return err
			}
		case "compiledJs":
			if err := checkCodePreambleString(key, value, maxCompiledJsLength); err != nil {
				return err
			}
		case "program":
			if isJSONNull(value) {
				continue
			}
			var program map[string]json.RawMessage
			if json.Unmarshal(value, &program) != nil || program == nil {
				return errors.New("codePreamble.program must be an object")
			}
			if len(value) > maxCodeProgramBytes {
				return fmt.Errorf("codePreamble.program must be %d bytes or fewer", maxCodeProgramBytes)
			}
		default:
			return fmt.Errorf("codePreamble has unknown key %q", key)
		}
	}
	for _, key := range codePreambleRequiredKeys {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("codePreamble.%s is required", key)
		}
	}
	return nil
}

func checkCodePreambleString(key string, value json.RawMessage, limit int) error {
	var text string
	if isJSONNull(value) || json.Unmarshal(value, &text) != nil {
		return fmt.Errorf("codePreamble.%s must be a string", key)
	}
	if len(utf16.Encode([]rune(text))) > limit {
		return fmt.Errorf("codePreamble.%s must be %d characters or fewer", key, limit)
	}
	return nil
}
