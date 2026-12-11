package editor

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/middleware"
	"my-go-app/pkg/utils"
)

// CustomElementHandler serves custom element CRUD endpoints.
type CustomElementHandler struct {
	customElementService CustomElementService
}

// NewCustomElementHandler constructs a CustomElementHandler; service may be nil to answer 503.
func NewCustomElementHandler(customElementService CustomElementService) *CustomElementHandler {
	return &CustomElementHandler{customElementService: customElementService}
}

// CustomElementTypeHandler serves custom element type CRUD endpoints.
type CustomElementTypeHandler struct {
	customElementTypeService CustomElementTypeService
}

// NewCustomElementTypeHandler constructs a CustomElementTypeHandler; service may be nil to answer 503.
func NewCustomElementTypeHandler(customElementTypeService CustomElementTypeService) *CustomElementTypeHandler {
	return &CustomElementTypeHandler{customElementTypeService: customElementTypeService}
}

func registerCustomElementRoutes(r *httpx.Router, ce *CustomElementHandler, cet *CustomElementTypeHandler) {
	adminOnly := middleware.RequireAdmin()

	r.Private(fiber.MethodPost, "/custom-elements", ce.Create)
	r.Private(fiber.MethodGet, "/custom-elements", ce.List)
	r.Private(fiber.MethodGet, "/custom-elements/:id", ce.GetByID)
	r.Private(fiber.MethodPatch, "/custom-elements/:id", ce.Update)
	r.Private(fiber.MethodDelete, "/custom-elements/:id", ce.Delete)

	r.Private(fiber.MethodPost, "/custom-element-types", adminOnly, cet.Create)
	r.Private(fiber.MethodGet, "/custom-element-types", cet.List)
	r.Private(fiber.MethodGet, "/custom-element-types/:id", cet.GetByID)
	r.Private(fiber.MethodPatch, "/custom-element-types/:id", adminOnly, cet.Update)
	r.Private(fiber.MethodDelete, "/custom-element-types/:id", adminOnly, cet.Delete)
}

func (h *CustomElementHandler) ready(c fiber.Ctx) (bool, error) {
	if h.customElementService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Custom elements service is not configured"})
	}
	return true, nil
}

func (h *CustomElementHandler) List(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	var isPublicPtr *bool
	if isPublicStr := c.Query("isPublic"); isPublicStr != "" {
		if isPublic, err := strconv.ParseBool(isPublicStr); err == nil {
			isPublicPtr = &isPublic
		}
	}

	customElements, err := h.customElementService.List(c.RequestCtx(), userID, isPublicPtr)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve custom elements")
	}

	return utils.SendJSON(c, fiber.StatusOK, customElements)
}

func (h *CustomElementHandler) ListPublic(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	limit, offset := utils.ParsePagination(c, 20)

	var categoryPtr *string
	if category := c.Query("category"); category != "" {
		categoryPtr = &category
	}

	customElements, err := h.customElementService.ListPublic(c.RequestCtx(), categoryPtr, limit, offset)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve public custom elements")
	}

	return utils.SendJSON(c, fiber.StatusOK, customElements)
}

func (h *CustomElementHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	customElement, err := h.customElementService.GetByID(c.RequestCtx(), id, userID)
	if err != nil {
		return respondCustomElementError(c, err, "Failed to retrieve custom element", "")
	}

	return utils.SendJSON(c, fiber.StatusOK, customElement)
}

func (h *CustomElementHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(CreateCustomElementRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	if req.Version == "" {
		req.Version = "1.0.0"
	}

	customElement := &models.CustomElement{
		Id:           uuid.NewString(),
		Name:         req.Name,
		TypeId:       req.TypeId,
		Description:  req.Description,
		Category:     req.Category,
		Icon:         req.Icon,
		Thumbnail:    req.Thumbnail,
		Structure:    req.Structure,
		DefaultProps: req.DefaultProps,
		Tags:         req.Tags,
		UserId:       userID,
		IsPublic:     req.IsPublic,
		Version:      req.Version,
	}

	created, err := h.customElementService.Create(c.RequestCtx(), customElement)
	if err != nil {
		return respondCustomElementError(c, err, "Failed to create custom element", "")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *CustomElementHandler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	req := new(UpdateCustomElementRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	updates := buildCustomElementUpdates(req)
	if err := utils.RequireUpdates(updates); err != nil {
		return err
	}

	updated, err := h.customElementService.Update(c.RequestCtx(), id, userID, updates)
	if err != nil {
		return respondCustomElementError(c, err, "Failed to update custom element", "Unauthorized to update this custom element")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func buildCustomElementUpdates(req *UpdateCustomElementRequest) map[string]any {
	updates := map[string]any{}
	utils.SetIfNotNil(updates, "name", req.Name)
	utils.SetIfNotNil(updates, "typeId", req.TypeId)
	utils.SetIfNotNil(updates, "description", req.Description)
	utils.SetIfNotNil(updates, "category", req.Category)
	utils.SetIfNotNil(updates, "icon", req.Icon)
	utils.SetIfNotNil(updates, "thumbnail", req.Thumbnail)
	utils.SetIfNotNil(updates, "tags", req.Tags)
	utils.SetIfNotNil(updates, "isPublic", req.IsPublic)
	utils.SetIfNotNil(updates, "version", req.Version)
	if req.Structure != nil {
		updates["structure"] = req.Structure
	}
	if req.DefaultProps != nil {
		updates["defaultProps"] = req.DefaultProps
	}
	return updates
}

func respondCustomElementError(c fiber.Ctx, err error, internalMsg, forbiddenMsg string) error {
	if errors.Is(err, ErrCustomElementAlreadyExists) {
		return fiber.NewError(fiber.StatusConflict, "Custom element with this name already exists")
	}
	if forbiddenMsg != "" && strings.Contains(err.Error(), "unauthorized") {
		return fiber.NewError(fiber.StatusForbidden, forbiddenMsg)
	}
	return utils.RespondError(c, err, "Custom element not found", internalMsg)
}

func (h *CustomElementHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	if err := h.customElementService.Delete(c.RequestCtx(), id, userID); err != nil {
		return respondCustomElementError(c, err, "Failed to delete custom element", "Unauthorized to delete this custom element")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Custom element deleted successfully")
}

func (h *CustomElementHandler) Duplicate(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	req := new(DuplicateCustomElementRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	duplicate, err := h.customElementService.Duplicate(c.RequestCtx(), id, userID, req.NewName)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return fiber.NewError(fiber.StatusNotFound, "Custom element not found")
		}
		return utils.RespondError(c, err, "", "Failed to duplicate custom element")
	}

	return utils.SendJSON(c, fiber.StatusCreated, duplicate)
}

func (h *CustomElementTypeHandler) ready(c fiber.Ctx) (bool, error) {
	if h.customElementTypeService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Custom element types service is not configured"})
	}
	return true, nil
}

func (h *CustomElementTypeHandler) List(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	customElementTypes, err := h.customElementTypeService.List(c.RequestCtx())
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve custom element types")
	}

	return utils.SendJSON(c, fiber.StatusOK, customElementTypes)
}

func (h *CustomElementTypeHandler) GetByID(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	customElementType, err := h.customElementTypeService.GetByID(c.RequestCtx(), id)
	if err != nil {
		return utils.RespondError(c, err, "Custom element type not found", "Failed to retrieve custom element type")
	}

	return utils.SendJSON(c, fiber.StatusOK, customElementType)
}

func (h *CustomElementTypeHandler) Create(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	req := new(CreateCustomElementTypeRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	customElementType := &models.CustomElementType{
		Id:          uuid.NewString(),
		Name:        req.Name,
		Description: req.Description,
		Category:    req.Category,
		Icon:        req.Icon,
	}

	created, err := h.customElementTypeService.Create(c.RequestCtx(), customElementType)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to create custom element type")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *CustomElementTypeHandler) Update(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	req := new(UpdateCustomElementTypeRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	updates := map[string]any{}
	if req.Name != nil {
		updates["name"] = *req.Name
	}
	if req.Description != nil {
		updates["description"] = *req.Description
	}
	if req.Category != nil {
		updates["category"] = *req.Category
	}
	if req.Icon != nil {
		updates["icon"] = *req.Icon
	}

	if err := utils.RequireUpdates(updates); err != nil {
		return err
	}

	updated, err := h.customElementTypeService.Update(c.RequestCtx(), id, updates)
	if err != nil {
		return utils.RespondError(c, err, "Custom element type not found", "Failed to update custom element type")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *CustomElementTypeHandler) Delete(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	id := ids[0]

	if err := h.customElementTypeService.Delete(c.RequestCtx(), id); err != nil {
		return utils.RespondError(c, err, "Custom element type not found", "Failed to delete custom element type")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Custom element type deleted successfully")
}
