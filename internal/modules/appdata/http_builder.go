package appdata

import (
	"context"
	"errors"
	"log"
	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
)

// DataService is the core relational engine contract used by HTTP handlers.
type DataService interface {
	Stored(ctx context.Context, projectID string) (Stored, error)
	Plan(ctx context.Context, projectID string, desired Schema) (Plan, error)
	Apply(ctx context.Context, projectID string, desired Schema, opts ApplyOptions) (Result, error)
	Query(ctx context.Context, projectID string, sess Session, q Query) (QueryResult, error)
	Insert(ctx context.Context, projectID string, sess Session, table string, values map[string]any) (Row, error)
	Update(ctx context.Context, projectID string, sess Session, table, id string, values map[string]any) (Row, error)
	Delete(ctx context.Context, projectID string, sess Session, table, id string) error
}

// BuilderHandler serves the builder's view of an app's database: the schema, and the rows as the
// builder sees them. Authorization to reach a project is checked by route-level RBAC middleware.
type BuilderHandler struct {
	svc DataService // nil when no app database is configured
}

// NewBuilderHandler constructs a BuilderHandler; svc may be nil to answer 503.
func NewBuilderHandler(svc DataService) *BuilderHandler {
	return &BuilderHandler{svc: svc}
}

// RegisterRoutes mounts the builder app-data routes onto r.
func (h *BuilderHandler) RegisterRoutes(r *httpx.Router) {
	base := "/projects/:projectid/app-data"
	r.Project(fiber.MethodGet, base+"/schema", "projectid", authz.PermCMSView, h.GetSchema)
	r.Project(fiber.MethodPost, base+"/schema/plan", "projectid", authz.PermCMSEdit, h.PlanSchema)
	r.Project(fiber.MethodPut, base+"/schema", "projectid", authz.PermCMSEdit, h.ApplySchema)
	r.Project(fiber.MethodPost, base+"/query", "projectid", authz.PermCMSView, h.Query)
	r.Project(fiber.MethodPost, base+"/tables/:table/rows", "projectid", authz.PermCMSEdit, h.InsertRow)
	r.Project(fiber.MethodPatch, base+"/tables/:table/rows/:id", "projectid", authz.PermCMSEdit, h.UpdateRow)
	r.Project(fiber.MethodDelete, base+"/tables/:table/rows/:id", "projectid", authz.PermCMSEdit, h.DeleteRow)
}

type stepView struct {
	Class        string `json:"class"`
	Kind         string `json:"kind"`
	Description  string `json:"description"`
	AffectedRows *int64 `json:"affectedRows,omitempty"`
}

type planView struct {
	FromVersion int        `json:"fromVersion"`
	Highest     string     `json:"highest"`
	Steps       []stepView `json:"steps"`
}

func viewPlan(p Plan) planView {
	out := planView{FromVersion: p.FromVersion, Highest: p.Highest.String(), Steps: make([]stepView, len(p.Steps))}
	for i, s := range p.Steps {
		out.Steps[i] = stepView{Class: s.Class.String(), Kind: s.Kind, Description: s.Description, AffectedRows: s.AffectedRows}
	}
	return out
}

type applySchemaRequest struct {
	Schema             Schema `json:"schema"`
	ExpectedVersion    int    `json:"expectedVersion"`
	ConfirmDestructive bool   `json:"confirmDestructive"`
}

func (h *BuilderHandler) ready(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if h.svc == nil {
		return "", false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	return userID, true, nil
}

func builderSession(userID string) Session {
	return Session{UserID: userID, IsBuilder: true}
}

func (h *BuilderHandler) GetSchema(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	st, err := h.svc.Stored(c.RequestCtx(), c.Params("projectid"))
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"version": st.Version, "schema": st.Schema})
}

func (h *BuilderHandler) PlanSchema(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req applySchemaRequest
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	plan, err := h.svc.Plan(c.RequestCtx(), c.Params("projectid"), req.Schema)
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, viewPlan(plan))
}

func (h *BuilderHandler) ApplySchema(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req applySchemaRequest
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	res, err := h.svc.Apply(c.RequestCtx(), c.Params("projectid"), req.Schema,
		ApplyOptions{ExpectedVersion: req.ExpectedVersion, ConfirmDestructive: req.ConfirmDestructive})
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"version": res.Version, "noChange": res.NoChange, "plan": viewPlan(res.Plan)})
}

func (h *BuilderHandler) Query(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var q Query
	if err := c.Bind().Body(&q); err != nil {
		return err
	}
	res, err := h.svc.Query(c.RequestCtx(), c.Params("projectid"), builderSession(userID), q)
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"rows": res.Rows, "total": res.Total})
}

func (h *BuilderHandler) InsertRow(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var values map[string]any
	if err := c.Bind().Body(&values); err != nil {
		return err
	}
	row, err := h.svc.Insert(c.RequestCtx(), c.Params("projectid"), builderSession(userID), c.Params("table"), values)
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, row)
}

func (h *BuilderHandler) UpdateRow(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var values map[string]any
	if err := c.Bind().Body(&values); err != nil {
		return err
	}
	row, err := h.svc.Update(c.RequestCtx(), c.Params("projectid"), builderSession(userID), c.Params("table"), c.Params("id"), values)
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, row)
}

func (h *BuilderHandler) DeleteRow(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	if err := h.svc.Delete(c.RequestCtx(), c.Params("projectid"), builderSession(userID), c.Params("table"), c.Params("id")); err != nil {
		return WriteError(c, err)
	}
	return utils.SendNoContent(c)
}

// MapError maps core appdata errors to HTTP status codes and safe response payloads.
func MapError(err error) (int, fiber.Map, bool) {
	var confirm *ConfirmationError
	var precheck *PrecheckError
	switch {
	case errors.As(err, &confirm):
		return fiber.StatusConflict, fiber.Map{"code": "needs_confirmation", "error": err.Error(), "plan": viewPlan(confirm.Plan)}, true
	case errors.As(err, &precheck):
		return fiber.StatusUnprocessableEntity, fiber.Map{
			"code": "data_conflict", "error": precheck.Message, "step": precheck.Step.Description, "rows": precheck.Count}, true
	case errors.Is(err, ErrVersionConflict):
		return fiber.StatusConflict, fiber.Map{"code": "version_conflict", "error": err.Error()}, true
	case errors.Is(err, ErrInvalidQuery), errors.Is(err, ErrInvalidSchema),
		errors.Is(err, ErrUnsupportedChange), errors.Is(err, ErrConstraint):
		return fiber.StatusBadRequest, fiber.Map{"error": err.Error()}, true
	case errors.Is(err, ErrNotPermitted):
		return fiber.StatusForbidden, fiber.Map{"error": "You are not allowed to do that"}, true
	case errors.Is(err, ErrNotFound):
		return fiber.StatusNotFound, fiber.Map{"error": err.Error()}, true
	default:
		return 0, nil, false
	}
}

// WriteError writes a safe HTTP response for an appdata error, logging unrecognized failures.
func WriteError(c fiber.Ctx, err error) error {
	if status, body, ok := MapError(err); ok {
		return utils.SendJSON(c, status, body)
	}
	log.Printf("appdata: request %s failed: %v", utils.RequestID(c), err)
	return utils.SendJSON(c, fiber.StatusInternalServerError, fiber.Map{"error": "Something went wrong with the app database"})
}
