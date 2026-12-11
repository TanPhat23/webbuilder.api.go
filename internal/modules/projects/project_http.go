package projects

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

var projectAllowedCols = map[string]string{
	"name":        "Name",
	"description": "Description",
	"published":   "Published",
	"subdomain":   "Subdomain",
	"styles":      "Styles",
	"header":      "Header",
	"authConfig":  "AuthConfig",
}

// ProjectHandler serves project CRUD, public lookup, ownership transfer, and access endpoints.
type ProjectHandler struct {
	svc ProjectServiceContract
}

// NewProjectHandler constructs a ProjectHandler; svc may be nil to answer 503.
func NewProjectHandler(svc ProjectServiceContract) *ProjectHandler {
	return &ProjectHandler{svc: svc}
}

// RegisterRoutes mounts public, private, and project-scoped endpoints onto r.
func (h *ProjectHandler) RegisterRoutes(r *httpx.Router) {
	r.Public(fiber.MethodGet, "/projects/public/by-subdomain/:subdomain", h.GetPublicBySubdomain)
	r.Public(fiber.MethodGet, "/projects/public/by-domain/:domain", h.GetPublicByDomain)
	r.Public(fiber.MethodGet, "/projects/public/:projectid", h.GetPublicByID)

	r.Private(fiber.MethodPost, "/projects", h.Create)
	r.Private(fiber.MethodGet, "/projects/:projectid/access", h.GetAccess)
	r.Private(fiber.MethodGet, "/projects/user", h.ListByUser)
	r.Project(fiber.MethodGet, "/projects/:projectid", "projectid", authz.PermProjectView, h.GetByID)
	r.Project(fiber.MethodGet, "/projects/:projectid/pages", "projectid", authz.PermPageView, h.ListPages)
	r.Project(fiber.MethodPost, "/projects/:projectid/publish", "projectid", authz.PermProjectPublish, h.Publish)
	r.Project(fiber.MethodPost, "/projects/:projectid/unpublish", "projectid", authz.PermProjectPublish, h.Unpublish)
	r.Project(fiber.MethodGet, "/projects/:projectid/publish-snapshots", "projectid", authz.PermProjectView, h.ListPublishSnapshots)
	r.Project(fiber.MethodPost, "/projects/:projectid/publish-snapshots/:snapshotId/rollback", "projectid", authz.PermProjectPublish, h.RollbackPublishSnapshot)
	r.Project(fiber.MethodPatch, "/projects/:projectid/domain", "projectid", authz.PermProjectSettings, h.UpdateDomain)
	r.Project(fiber.MethodPost, "/projects/:projectid/domain/verify", "projectid", authz.PermProjectSettings, h.VerifyDomain)
	r.Project(fiber.MethodPost, "/projects/:projectid/transfer-ownership", "projectid", authz.PermProjectTransfer, h.TransferOwnership)
	r.Project(fiber.MethodDelete, "/projects/:projectid", "projectid", authz.PermProjectDelete, h.Delete)
	r.Project(fiber.MethodPatch, "/projects/:projectid", "projectid", authz.PermProjectView, h.Update)
}

func (h *ProjectHandler) ready(c fiber.Ctx) (bool, error) {
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Project service is not configured"})
	}
	return true, nil
}

// projectAccessFailure translates project access and validation errors into an HTTP status and safe client message.
func projectAccessFailure(err error) (status int, message string, ok bool) {
	switch {
	case errors.Is(err, authz.ErrUnauthorized):
		return http.StatusUnauthorized, "Unauthorized", true
	case errors.Is(err, ErrProjectUnauthorized), errors.Is(err, authz.ErrForbidden):
		return http.StatusForbidden, "You do not have access to this project", true
	case errors.Is(err, ErrProjectNotFound), errors.Is(err, authz.ErrNotFound):
		return http.StatusNotFound, "Project not found", true
	case errors.Is(err, ErrSubdomainTaken):
		return http.StatusConflict, "This subdomain is already taken", true
	case errors.Is(err, ErrInvalidSubdomain):
		return http.StatusBadRequest, err.Error(), true
	case errors.Is(err, ErrCustomDomainTaken):
		return http.StatusConflict, "This custom domain is already in use", true
	case errors.Is(err, ErrInvalidCustomDomain), errors.Is(err, ErrDomainNotConfigured), errors.Is(err, ErrDomainVerificationFailed):
		return http.StatusBadRequest, err.Error(), true
	case errors.Is(err, ErrSnapshotNotFound):
		return http.StatusNotFound, "Publish snapshot not found", true
	default:
		return 0, "", false
	}
}

func respondProjectError(c fiber.Ctx, err error, internalMsg string) error {
	if status, message, ok := projectAccessFailure(err); ok {
		return utils.SendError(c, status, message, err)
	}
	return utils.RespondError(c, err, "Project not found", internalMsg)
}

func projectAccessFiberError(err error, internalMsg string) error {
	if status, message, ok := projectAccessFailure(err); ok {
		return fiber.NewError(status, message)
	}
	return fiber.NewError(http.StatusInternalServerError, internalMsg)
}

func (h *ProjectHandler) ListByUser(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	projects, err := h.svc.ListByUser(c.RequestCtx(), userID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve projects")
	}

	return utils.SendJSON(c, fiber.StatusOK, projects)
}

func (h *ProjectHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	project, err := h.svc.GetWithAccess(c.RequestCtx(), projectID, userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to retrieve project")
	}

	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) GetPublicByID(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	project, err := h.svc.GetPublicByID(c.RequestCtx(), projectID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve project")
	}

	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) GetPublicBySubdomain(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "subdomain")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	project, err := h.svc.GetPublicBySubdomain(c.RequestCtx(), ids[0])
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve project")
	}

	return utils.SendJSON(c, fiber.StatusOK, project)
}

func (h *ProjectHandler) ListPages(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	// The service verifies access, so a separate check here would repeat the query.
	pages, err := h.svc.ListPages(c.RequestCtx(), projectID, userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to retrieve project pages")
	}

	return utils.SendJSON(c, fiber.StatusOK, pages)
}

func (h *ProjectHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	if err := h.svc.Delete(c.RequestCtx(), projectID, userID); err != nil {
		return respondProjectError(c, err, "Failed to delete project")
	}

	return utils.SendNoContent(c)
}

func (h *ProjectHandler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	req := new(UpdateProjectRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	columnUpdates, err := buildProjectColumnUpdates(req, c.Body())
	if err != nil {
		return err
	}

	updatedProject, err := h.svc.UpdateFieldsForUser(c.RequestCtx(), projectID, userID, columnUpdates)
	if err != nil {
		return respondProjectError(c, err, "Failed to update project")
	}

	return utils.SendJSON(c, fiber.StatusOK, updatedProject)
}

func (h *ProjectHandler) TransferOwnership(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := ids[0]

	req := new(TransferOwnershipRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if err := h.svc.TransferOwnership(c.RequestCtx(), projectID, userID, req.NewOwnerID); err != nil {
		return respondProjectError(c, err, "Failed to transfer project ownership")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Project ownership transferred successfully")
}

func hasExplicitNullField(raw []byte, field string) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	val, exists := m[field]
	return exists && string(val) == "null"
}

func buildProjectColumnUpdates(req *UpdateProjectRequest, body []byte) (map[string]any, error) {
	rawBody := map[string]any{}
	utils.SetIfNotNil(rawBody, "name", req.Name)
	utils.SetIfNotNil(rawBody, "description", req.Description)
	utils.SetIfNotNil(rawBody, "published", req.Published)
	if req.Subdomain != nil {
		normalized, ok, err := models.NormalizeSubdomain(*req.Subdomain)
		if err != nil {
			return nil, fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
		if ok {
			rawBody["subdomain"] = normalized
		} else {
			rawBody["subdomain"] = nil
		}
	} else if hasExplicitNullField(body, "subdomain") {
		rawBody["subdomain"] = nil
	}
	if req.Styles != nil {
		rawBody["styles"] = req.Styles
	}
	if req.Header != nil {
		rawBody["header"] = req.Header
	}
	if len(req.AuthConfig) > 0 {
		validated, err := models.ValidateProjectAuthConfig(req.AuthConfig)
		if err != nil {
			return nil, fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
		if validated == nil {
			rawBody["authConfig"] = nil
		} else {
			rawBody["authConfig"] = *validated
		}
	} else if hasExplicitNullField(body, "authConfig") {
		rawBody["authConfig"] = nil
	}

	columnUpdates, err := utils.BuildColumnUpdates(rawBody, projectAllowedCols)
	if err != nil {
		return nil, err
	}
	if err := utils.RequireUpdates(columnUpdates); err != nil {
		return nil, err
	}
	return columnUpdates, nil
}

func projectFromColumnUpdates(columnUpdates map[string]any) *models.Project {
	project := &models.Project{}
	assignStringUpdate(columnUpdates, "Name", &project.Name)
	assignStringPtrUpdate(columnUpdates, "Description", &project.Description)
	assignStringPtrUpdate(columnUpdates, "Subdomain", &project.Subdomain)
	if published, ok := columnUpdates["Published"].(bool); ok {
		project.Published = published
	}
	assignRawJSONUpdate(columnUpdates, "Styles", &project.Styles)
	assignRawJSONUpdate(columnUpdates, "Header", &project.Header)
	assignRawJSONUpdate(columnUpdates, "AuthConfig", &project.AuthConfig)
	return project
}

func assignStringUpdate(updates map[string]any, key string, dst *string) {
	if v, ok := updates[key].(string); ok {
		*dst = v
	}
}

func assignStringPtrUpdate(updates map[string]any, key string, dst **string) {
	if v, ok := updates[key].(string); ok {
		*dst = &v
	}
}

func assignRawJSONUpdate(updates map[string]any, key string, dst **json.RawMessage) {
	if raw, ok := updates[key]; ok {
		if msg, err := utils.MarshalRawJSON(raw); err == nil {
			*dst = msg
		}
	}
}

// Create creates a project owned by the caller, with its first page.
func (h *ProjectHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	req := new(CreateProjectRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	styles := json.RawMessage(`{}`)
	if req.Styles != nil {
		msg, err := utils.MarshalRawJSON(req.Styles)
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "Invalid styles")
		}
		styles = *msg
	}
	var normalizedSub *string
	if req.Subdomain != nil {
		sub, ok, err := models.NormalizeSubdomain(*req.Subdomain)
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, err.Error())
		}
		if ok {
			normalizedSub = &sub
		}
	}

	project := &models.Project{
		ID:          req.Id,
		Name:        req.Name,
		OwnerId:     userID,
		Description: req.Description,
		Subdomain:   normalizedSub,
		Published:   req.Published,
		Styles:      &styles,
	}
	if req.Header != nil {
		msg, err := utils.MarshalRawJSON(req.Header)
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "Invalid header")
		}
		project.Header = msg
	}

	created, err := h.svc.CreateWithPage(c.RequestCtx(), project)
	if err != nil {
		return respondProjectError(c, err, "Failed to create project")
	}
	return utils.SendJSON(c, fiber.StatusCreated, created)
}

// GetAccess returns the caller's role on a project. 404 means no
// access (deleted, missing, or not shared), so ids cannot be probed.
func (h *ProjectHandler) GetAccess(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	access, err := h.svc.GetAccess(c.RequestCtx(), ids[0], userID)
	if errors.Is(err, ErrProjectNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
		return utils.SendError(c, fiber.StatusNotFound, "Project not found", err, userID)
	}
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to check project access", err, userID)
	}
	return utils.SendJSON(c, fiber.StatusOK, access)
}
