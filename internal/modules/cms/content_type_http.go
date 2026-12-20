package cms

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

// ContentTypeHandler serves CMS content type HTTP endpoints.
type ContentTypeHandler struct {
	contentTypeService ContentTypeServiceInterface
}

// NewContentTypeHandler constructs a ContentTypeHandler; contentTypeService may be nil to answer 503.
func NewContentTypeHandler(contentTypeService ContentTypeServiceInterface) *ContentTypeHandler {
	return &ContentTypeHandler{
		contentTypeService: contentTypeService,
	}
}

func (h *ContentTypeHandler) ready(c fiber.Ctx) (bool, error) {
	if h.contentTypeService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "CMS service is not configured"})
	}
	return true, nil
}

func (h *ContentTypeHandler) List(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	projectID := c.Params("projectid")
	if projectID == "" {
		projectID = c.Query("projectId")
	}

	contentTypes, err := h.contentTypeService.ListForUser(c.RequestCtx(), userID, projectID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve content types")
	}

	return utils.SendJSON(c, fiber.StatusOK, contentTypes)
}

func (h *ContentTypeHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	contentType, err := h.contentTypeService.GetByIDForUser(c.RequestCtx(), id, userID)
	if err != nil {
		return utils.RespondError(c, err, "Content type not found", "Failed to retrieve content type")
	}

	return utils.SendJSON(c, fiber.StatusOK, contentType)
}

func (h *ContentTypeHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	req := new(CreateContentTypeRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	projectID := req.ProjectID
	if paramProjectID := c.Params("projectid"); paramProjectID != "" {
		projectID = &paramProjectID
	} else if queryProjectID := c.Query("projectId"); queryProjectID != "" && (projectID == nil || *projectID == "") {
		projectID = &queryProjectID
	}

	readRoles, err := models.NormalizeAllowedRoles(req.AllowedReadRoles)
	if err != nil {
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
	}
	createRoles, err := models.NormalizeAllowedRoles(req.AllowedCreateRoles)
	if err != nil {
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
	}

	authRead := req.AuthRead != nil && *req.AuthRead
	ownerScoped := req.OwnerScoped != nil && *req.OwnerScoped
	publicRead := !authRead && !ownerScoped && len(readRoles) == 0
	if req.PublicRead != nil {
		publicRead = *req.PublicRead
	}
	publicCreate := false
	if req.PublicCreate != nil {
		publicCreate = *req.PublicCreate
	}
	defaultPublished := false
	if req.DefaultPublished != nil {
		defaultPublished = *req.DefaultPublished
	}
	rateLimit := 30
	if req.RateLimitPerMin != nil && *req.RateLimitPerMin > 0 {
		rateLimit = *req.RateLimitPerMin
	}
	slug := ""
	if req.Slug != nil {
		slug = *req.Slug
	}

	kind, _ := models.NormalizeCollectionKind("")
	if req.Kind != nil {
		var err error
		kind, err = models.NormalizeCollectionKind(*req.Kind)
		if err != nil {
			return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
		}
	}

	contentType := &models.ContentType{
		ProjectId:          projectID,
		Name:               req.Name,
		Slug:               slug,
		Description:        req.Description,
		Kind:               kind,
		SlugField:          req.SlugField,
		AccessPolicy:       req.AccessPolicy,
		PublicRead:         publicRead,
		PublicCreate:       publicCreate,
		DefaultPublished:   defaultPublished,
		RateLimitPerMin:    rateLimit,
		AuthRead:           authRead,
		AuthCreate:         req.AuthCreate != nil && *req.AuthCreate,
		OwnerScoped:        ownerScoped,
		AllowedReadRoles:   readRoles,
		AllowedCreateRoles: createRoles,
	}
	if contentType.AccessPolicy != nil {
		contentType.SyncLegacyFlagsFromPolicy()
	}

	created, err := h.contentTypeService.CreateForUser(c.RequestCtx(), contentType, userID)
	if errors.Is(err, ErrContentTypeDuplicate) {
		return utils.SendError(c, fiber.StatusConflict, err.Error(), err, userID)
	}
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to create content type")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *ContentTypeHandler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	req := new(UpdateContentTypeRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if req.Name == nil && req.Slug == nil && req.Description == nil && req.Kind == nil && req.SlugField == nil && req.AccessPolicy == nil && req.PublicRead == nil && req.PublicCreate == nil && req.DefaultPublished == nil && req.RateLimitPerMin == nil && req.AuthRead == nil && req.AuthCreate == nil && req.OwnerScoped == nil && req.AllowedReadRoles == nil && req.AllowedCreateRoles == nil {
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": "At least one field must be updated"})
	}

	updates := map[string]any{}
	if req.Name != nil {
		updates["name"] = *req.Name
	}
	if req.Slug != nil {
		updates["slug"] = models.SlugifyCollectionName(*req.Slug, id)
	}
	if req.Description != nil {
		updates["description"] = req.Description
	}
	if req.Kind != nil {
		kind, kindErr := models.NormalizeCollectionKind(*req.Kind)
		if kindErr != nil {
			return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": kindErr.Error()})
		}
		updates["kind"] = kind
	}
	if req.SlugField != nil {
		updates["slugField"] = req.SlugField
	}
	if req.AccessPolicy != nil {
		tmp := &models.ContentType{AccessPolicy: req.AccessPolicy}
		tmp.SyncLegacyFlagsFromPolicy()
		updates["accessPolicy"] = *req.AccessPolicy
		updates["publicRead"] = tmp.PublicRead
		updates["authRead"] = tmp.AuthRead
		updates["allowedReadRoles"] = tmp.AllowedReadRoles
		updates["publicCreate"] = tmp.PublicCreate
		updates["authCreate"] = tmp.AuthCreate
		updates["allowedCreateRoles"] = tmp.AllowedCreateRoles
		updates["ownerScoped"] = tmp.OwnerScoped
	}
	if req.PublicRead != nil {
		updates["publicRead"] = *req.PublicRead
	}
	if req.PublicCreate != nil {
		updates["publicCreate"] = *req.PublicCreate
	}
	if req.DefaultPublished != nil {
		updates["defaultPublished"] = *req.DefaultPublished
	}
	if req.RateLimitPerMin != nil {
		updates["rateLimitPerMin"] = *req.RateLimitPerMin
	}
	if req.AuthRead != nil {
		updates["authRead"] = *req.AuthRead
	}
	if req.AuthCreate != nil {
		updates["authCreate"] = *req.AuthCreate
	}
	if req.OwnerScoped != nil {
		updates["ownerScoped"] = *req.OwnerScoped
	}
	if req.AllowedReadRoles != nil {
		readRoles, roleErr := models.NormalizeAllowedRoles(req.AllowedReadRoles)
		if roleErr != nil {
			return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": roleErr.Error()})
		}
		updates["allowedReadRoles"] = readRoles
	}
	if req.AllowedCreateRoles != nil {
		createRoles, roleErr := models.NormalizeAllowedRoles(req.AllowedCreateRoles)
		if roleErr != nil {
			return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": roleErr.Error()})
		}
		updates["allowedCreateRoles"] = createRoles
	}

	updated, err := h.contentTypeService.PatchForUser(c.RequestCtx(), id, userID, updates)
	if errors.Is(err, ErrContentTypeDuplicate) {
		return utils.SendError(c, fiber.StatusConflict, err.Error(), err, userID)
	}
	if err != nil {
		return utils.RespondError(c, err, "Content type not found", "Failed to update content type")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *ContentTypeHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	if err := h.contentTypeService.DeleteForUser(c.RequestCtx(), id, userID); err != nil {
		return utils.RespondError(c, err, "Content type not found", "Failed to delete content type")
	}

	return utils.SendNoContent(c)
}
