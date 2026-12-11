package editor

import (
	"context"
	"encoding/json"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// PageLookup resolves a page by ID for element-workflow authorization checks.
type PageLookup interface {
	GetByID(ctx context.Context, pageID string) (*models.Page, error)
}

// ElementGetter loads an element (including its preloaded Page) for authorization checks.
type ElementGetter interface {
	GetByID(ctx context.Context, elementID string) (*models.Element, error)
}

// EventWorkflowHandler serves event workflow HTTP endpoints.
type EventWorkflowHandler struct {
	eventWorkflowService        EventWorkflowService
	elementEventWorkflowService ElementEventWorkflowService
	authorizer                  *authz.Authorizer
}

// NewEventWorkflowHandler constructs an EventWorkflowHandler; services may be nil to answer 503.
func NewEventWorkflowHandler(
	eventWorkflowService EventWorkflowService,
	elementEventWorkflowService ElementEventWorkflowService,
) *EventWorkflowHandler {
	return &EventWorkflowHandler{
		eventWorkflowService:        eventWorkflowService,
		elementEventWorkflowService: elementEventWorkflowService,
	}
}

// WithAuthorizer enables project-scoped RBAC checks on workflow lookup routes.
func (h *EventWorkflowHandler) WithAuthorizer(a *authz.Authorizer) *EventWorkflowHandler {
	h.authorizer = a
	return h
}

// ElementEventWorkflowHandler serves element event workflow HTTP endpoints.
type ElementEventWorkflowHandler struct {
	elementEventWorkflowService ElementEventWorkflowService
	projects                    ProjectAccessChecker
	pageService                 PageLookup
	authorizer                  *authz.Authorizer
	eventWorkflowService        EventWorkflowService
	elementRepo                 ElementGetter
}

// NewElementEventWorkflowHandler constructs an ElementEventWorkflowHandler; dependencies may be nil to answer 503.
func NewElementEventWorkflowHandler(
	elementEventWorkflowService ElementEventWorkflowService,
	projects ProjectAccessChecker,
	pageService PageLookup,
) *ElementEventWorkflowHandler {
	return &ElementEventWorkflowHandler{
		elementEventWorkflowService: elementEventWorkflowService,
		projects:                    projects,
		pageService:                 pageService,
	}
}

// WithWorkflowAuth enables project-scoped RBAC checks on ID and query-based lookups.
func (h *ElementEventWorkflowHandler) WithWorkflowAuth(
	a *authz.Authorizer,
	ews EventWorkflowService,
	elements ElementGetter,
) *ElementEventWorkflowHandler {
	h.authorizer = a
	h.eventWorkflowService = ews
	h.elementRepo = elements
	return h
}

// registerWorkflowRoutes mounts the compatibility read-only workflow endpoints onto r.
func registerWorkflowRoutes(r *httpx.Router, ew *EventWorkflowHandler, eew *ElementEventWorkflowHandler) {
	r.Project(fiber.MethodGet, "/projects/:projectid/event-workflows", "projectid", authz.PermProjectView, ew.ListByProject)
	r.Private(fiber.MethodGet, "/event-workflows/:id", ew.GetByID)
	r.Private(fiber.MethodGet, "/event-workflows/:id/elements", ew.ListElements)

	// Registered before /:id so "page" is not read as a workflow id.
	r.Private(fiber.MethodGet, "/element-event-workflows/page/:pageId", eew.ListByPage)
	r.Private(fiber.MethodGet, "/element-event-workflows/:id", eew.GetByID)
	r.Private(fiber.MethodGet, "/element-event-workflows", eew.List)
}

func (h *EventWorkflowHandler) ready(c fiber.Ctx, needLinks bool) (bool, error) {
	if h.eventWorkflowService == nil || (needLinks && h.elementEventWorkflowService == nil) {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Workflows service is not configured"})
	}
	return true, nil
}

func (h *EventWorkflowHandler) Create(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	req := new(CreateEventWorkflowRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	workflow, err := h.eventWorkflowService.Create(c.RequestCtx(), &models.EventWorkflow{
		ProjectId:   req.ProjectID,
		Name:        req.Name,
		Description: req.Description,
		CanvasData:  req.CanvasData,
		Handlers:    req.Handlers,
		Enabled:     req.Enabled != nil && *req.Enabled,
	}, userID)
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to create event workflow")
	}

	if workflow.CanvasData == nil {
		workflow.CanvasData = json.RawMessage("{}")
	}
	if workflow.Handlers == nil {
		workflow.Handlers = json.RawMessage("[]")
	}

	return utils.SendJSON(c, fiber.StatusCreated, workflow)
}

func (h *EventWorkflowHandler) GetByID(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	workflowID := ids[0]

	workflow, err := h.eventWorkflowService.GetByID(c.RequestCtx(), workflowID)
	if err != nil {
		return utils.RespondError(c, err, "Event workflow not found", "Failed to retrieve event workflow")
	}
	if workflow == nil {
		return fiber.NewError(fiber.StatusNotFound, "Event workflow not found")
	}
	if h.authorizer != nil {
		userID, err := utils.RequireUserID(c)
		if err != nil {
			return err
		}
		if _, err := h.authorizer.Authorize(c.RequestCtx(), workflow.ProjectId, userID, authz.PermProjectView); err != nil {
			return utils.RespondError(c, err, "Event workflow not found", "Failed to verify workflow access")
		}
	}

	return utils.SendJSON(c, fiber.StatusOK, workflow)
}

func (h *EventWorkflowHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	projectID := ids[0]

	var enabledPtr *bool
	if enabled := c.Query("enabled"); enabled == "true" {
		v := true
		enabledPtr = &v
	} else if enabled == "false" {
		v := false
		enabledPtr = &v
	}

	workflows, err := h.eventWorkflowService.ListWithFilters(c.RequestCtx(), projectID, userID, enabledPtr, c.Query("search"))
	if err != nil {
		return utils.RespondError(c, err, "Project not found", "Failed to retrieve event workflows")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"data": workflows, "count": len(workflows)})
}

func buildUpdatedWorkflow(existing *models.EventWorkflow, req *UpdateEventWorkflowRequest) *models.EventWorkflow {
	name := existing.Name
	if req.Name != nil {
		name = *req.Name
	}
	enabled := existing.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	description := existing.Description
	if req.Description != nil {
		description = req.Description
	}
	return &models.EventWorkflow{
		Name:        name,
		Description: description,
		CanvasData:  req.CanvasData,
		Handlers:    req.Handlers,
		Enabled:     enabled,
	}
}

func (h *EventWorkflowHandler) Update(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	workflowID := ids[0]

	existing, err := h.eventWorkflowService.GetByID(c.RequestCtx(), workflowID)
	if err != nil {
		return utils.RespondError(c, err, "Event workflow not found", "Failed to retrieve event workflow")
	}
	if existing == nil {
		return fiber.NewError(fiber.StatusNotFound, "Event workflow not found")
	}

	req := new(UpdateEventWorkflowRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	updated, err := h.eventWorkflowService.Update(c.RequestCtx(), workflowID, buildUpdatedWorkflow(existing, req))
	if err != nil {
		return utils.RespondError(c, err, "Event workflow not found", "Failed to update event workflow")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *EventWorkflowHandler) SetEnabled(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	workflowID := ids[0]

	req := new(UpdateEventWorkflowEnabledRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	if req.Enabled == nil {
		return utils.SendError(c, fiber.StatusBadRequest, "enabled is required", nil)
	}

	if err := h.eventWorkflowService.SetEnabled(c.RequestCtx(), workflowID, *req.Enabled); err != nil {
		return utils.RespondError(c, err, "Event workflow not found", "Failed to update event workflow status")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"enabled": *req.Enabled})
}

func (h *EventWorkflowHandler) Delete(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, false); !ok {
		return err
	}
	workflowID := ids[0]

	if err := h.eventWorkflowService.Delete(c.RequestCtx(), workflowID); err != nil {
		return utils.RespondError(c, err, "Event workflow not found", "Failed to delete event workflow")
	}

	return utils.SendNoContent(c)
}

func (h *EventWorkflowHandler) ListElements(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c, true); !ok {
		return err
	}
	workflowID := ids[0]

	if h.authorizer != nil {
		userID, err := utils.RequireUserID(c)
		if err != nil {
			return err
		}
		workflow, err := h.eventWorkflowService.GetByID(c.RequestCtx(), workflowID)
		if err != nil {
			return utils.RespondError(c, err, "Event workflow not found", "Failed to verify event workflow")
		}
		if workflow == nil {
			return fiber.NewError(fiber.StatusNotFound, "Event workflow not found")
		}
		if _, err := h.authorizer.Authorize(c.RequestCtx(), workflow.ProjectId, userID, authz.PermProjectView); err != nil {
			return utils.RespondError(c, err, "Event workflow not found", "Failed to verify workflow access")
		}
	}

	elements, err := h.elementEventWorkflowService.ListByWorkflow(c.RequestCtx(), workflowID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve elements")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"data": elements, "count": len(elements)})
}

func (h *ElementEventWorkflowHandler) ready(c fiber.Ctx) (bool, error) {
	if h.elementEventWorkflowService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Element workflows service is not configured"})
	}
	return true, nil
}

func (h *ElementEventWorkflowHandler) Create(c fiber.Ctx) error {
	if _, err := utils.RequireUserID(c); err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(CreateElementEventWorkflowRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	created, err := h.elementEventWorkflowService.Create(c.RequestCtx(), &models.ElementEventWorkflow{
		ElementId:  req.ElementID,
		WorkflowId: req.WorkflowID,
		EventName:  req.EventName,
	})
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to create element event workflow")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *ElementEventWorkflowHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	eewID := ids[0]

	eew, err := h.elementEventWorkflowService.GetByID(c.RequestCtx(), eewID)
	if err != nil {
		return utils.RespondError(c, err, "Element event workflow not found", "Failed to retrieve element event workflow")
	}
	if eew == nil {
		return fiber.NewError(fiber.StatusNotFound, "Element event workflow not found")
	}
	if h.authorizer != nil {
		if err := h.authorizeElementOrWorkflow(c, userID, eew.ElementId, eew.WorkflowId); err != nil {
			return err
		}
	}

	return utils.SendJSON(c, fiber.StatusOK, eew)
}

func (h *ElementEventWorkflowHandler) authorizeElementOrWorkflow(c fiber.Ctx, userID, elementID, workflowID string) error {
	if h.authorizer == nil {
		return nil
	}
	if elementID != "" && h.elementRepo != nil {
		el, err := h.elementRepo.GetByID(c.RequestCtx(), elementID)
		if err != nil {
			return utils.RespondError(c, err, "Element not found", "Failed to verify element access")
		}
		if el != nil && el.Page != nil && el.Page.ProjectId != "" {
			if _, err := h.authorizer.Authorize(c.RequestCtx(), el.Page.ProjectId, userID, authz.PermProjectView); err != nil {
				return utils.RespondError(c, err, "Project not found", "Failed to verify project access")
			}
			return nil
		}
	}
	if workflowID != "" && h.eventWorkflowService != nil {
		wf, err := h.eventWorkflowService.GetByID(c.RequestCtx(), workflowID)
		if err != nil {
			return utils.RespondError(c, err, "Event workflow not found", "Failed to verify workflow access")
		}
		if wf != nil && wf.ProjectId != "" {
			if _, err := h.authorizer.Authorize(c.RequestCtx(), wf.ProjectId, userID, authz.PermProjectView); err != nil {
				return utils.RespondError(c, err, "Project not found", "Failed to verify project access")
			}
			return nil
		}
	}
	return fiber.NewError(fiber.StatusForbidden, "Access denied")
}

func (h *ElementEventWorkflowHandler) ListByPage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "pageId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	if h.pageService == nil || h.projects == nil {
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Workflows service is not configured"})
	}
	pageID := ids[0]

	page, err := h.pageService.GetByID(c.RequestCtx(), pageID)
	if err != nil {
		return utils.RespondError(c, err, "Page not found", "Failed to retrieve page")
	}

	proj, err := h.projects.GetWithAccess(c.RequestCtx(), page.ProjectId, userID)
	if err != nil {
		return respondProjectError(c, err, "Failed to verify project access")
	}
	if proj == nil {
		return respondProjectError(c, ErrProjectNotFound, "Failed to verify project access")
	}

	eews, err := h.elementEventWorkflowService.ListByPage(c.RequestCtx(), pageID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve element event workflows")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"data": eews, "count": len(eews)})
}

func (h *ElementEventWorkflowHandler) List(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	elementID := c.Query("elementId")
	workflowID := c.Query("workflowId")
	eventName := c.Query("eventName")

	if h.authorizer != nil {
		if elementID == "" && workflowID == "" {
			return fiber.NewError(fiber.StatusBadRequest, "elementId or workflowId query parameter is required")
		}
		if err := h.authorizeElementOrWorkflow(c, userID, elementID, workflowID); err != nil {
			return err
		}
	}

	var (
		eews     []models.ElementEventWorkflow
		fetchErr error
	)

	switch {
	case elementID != "" && workflowID == "" && eventName == "":
		eews, fetchErr = h.elementEventWorkflowService.ListByElement(c.RequestCtx(), elementID)

	case workflowID != "" && elementID == "" && eventName == "":
		eews, fetchErr = h.elementEventWorkflowService.ListByWorkflow(c.RequestCtx(), workflowID)

	default:
		if elementID != "" || workflowID != "" || eventName != "" {
			eews, fetchErr = h.elementEventWorkflowService.ListByFilters(c.RequestCtx(), elementID, workflowID, eventName)
		} else {
			eews, fetchErr = h.elementEventWorkflowService.ListAll(c.RequestCtx())
		}
		if fetchErr != nil {
			return utils.RespondError(c, fetchErr, "", "Failed to retrieve element event workflows")
		}
	}

	if fetchErr != nil {
		return utils.RespondError(c, fetchErr, "", "Failed to retrieve element event workflows")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"data": eews, "count": len(eews)})
}

func (h *ElementEventWorkflowHandler) Update(c fiber.Ctx) error {
	_, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	eewID := ids[0]

	existing, err := h.elementEventWorkflowService.GetByID(c.RequestCtx(), eewID)
	if err != nil {
		return utils.RespondError(c, err, "Element event workflow not found", "Failed to retrieve element event workflow")
	}
	if existing == nil {
		return fiber.NewError(fiber.StatusNotFound, "Element event workflow not found")
	}

	req := new(UpdateElementEventWorkflowRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	existing.EventName = req.EventName

	updated, err := h.elementEventWorkflowService.Update(c.RequestCtx(), eewID, existing)
	if err != nil {
		return utils.RespondError(c, err, "Element event workflow not found", "Failed to update element event workflow")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *ElementEventWorkflowHandler) Delete(c fiber.Ctx) error {
	_, ids, err := utils.RequireUserAndParams(c, "id")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	eewID := ids[0]

	eew, err := h.elementEventWorkflowService.GetByID(c.RequestCtx(), eewID)
	if err != nil {
		return utils.RespondError(c, err, "Element event workflow not found", "Failed to retrieve element event workflow")
	}
	if eew == nil {
		return fiber.NewError(fiber.StatusNotFound, "Element event workflow not found")
	}

	if err := h.elementEventWorkflowService.Delete(c.RequestCtx(), eewID); err != nil {
		return utils.RespondError(c, err, "Element event workflow not found", "Failed to delete element event workflow")
	}

	return utils.SendNoContent(c)
}

func (h *ElementEventWorkflowHandler) DeleteByElement(c fiber.Ctx) error {
	_, ids, err := utils.RequireUserAndParams(c, "elementId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	elementID := ids[0]

	if err := h.elementEventWorkflowService.DeleteByElement(c.RequestCtx(), elementID); err != nil {
		return utils.RespondError(c, err, "", "Failed to delete element event workflows")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Element event workflows deleted successfully")
}

func (h *ElementEventWorkflowHandler) DeleteByWorkflow(c fiber.Ctx) error {
	_, ids, err := utils.RequireUserAndParams(c, "workflowId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	workflowID := ids[0]

	if err := h.elementEventWorkflowService.DeleteByWorkflow(c.RequestCtx(), workflowID); err != nil {
		return utils.RespondError(c, err, "", "Failed to delete element event workflows")
	}

	return utils.SendSuccess(c, fiber.StatusOK, "Element event workflows deleted successfully")
}
