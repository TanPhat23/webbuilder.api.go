package handlers

import (
	"context"
	"errors"
	"log"
	"my-go-app/internal/appdata"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
)

// AppDataService is what the handler needs from the app data layer.
type AppDataService interface {
	Stored(ctx context.Context, projectID string) (appdata.Stored, error)
	Plan(ctx context.Context, projectID string, desired appdata.Schema) (appdata.Plan, error)
	Apply(ctx context.Context, projectID string, desired appdata.Schema, opts appdata.ApplyOptions) (appdata.Result, error)
	Query(ctx context.Context, projectID string, sess appdata.Session, q appdata.Query) (appdata.QueryResult, error)
	Insert(ctx context.Context, projectID string, sess appdata.Session, table string, values map[string]any) (appdata.Row, error)
	Update(ctx context.Context, projectID string, sess appdata.Session, table, id string, values map[string]any) (appdata.Row, error)
	Delete(ctx context.Context, projectID string, sess appdata.Session, table, id string) error
	PlaceOrder(ctx context.Context, projectID string, sess appdata.Session, input appdata.PlaceOrderInput) (appdata.PlaceOrderResult, error)
	GetPayOSStatus(ctx context.Context, projectID string) (appdata.PayOSStatus, error)
	SavePayOSConfig(ctx context.Context, projectID string, cfg appdata.PayOSConfig) (appdata.PayOSStatus, error)
	DeletePayOSConfig(ctx context.Context, projectID string) error
	HandlePayOSWebhook(ctx context.Context, projectID string, rawPayload []byte) (appdata.WebhookResult, error)
}

// AppDataHandler serves the builder's view of an app's database: the schema, and the rows as the
// builder sees them. Authorization to reach a project is checked by the route middleware.
type AppDataHandler struct {
	svc AppDataService // nil when no app database is configured
}

func NewAppDataHandler(svc AppDataService) *AppDataHandler { return &AppDataHandler{svc: svc} }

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

func viewPlan(p appdata.Plan) planView {
	out := planView{FromVersion: p.FromVersion, Highest: p.Highest.String(), Steps: make([]stepView, len(p.Steps))}
	for i, s := range p.Steps {
		out.Steps[i] = stepView{Class: s.Class.String(), Kind: s.Kind, Description: s.Description, AffectedRows: s.AffectedRows}
	}
	return out
}

type applySchemaRequest struct {
	Schema             appdata.Schema `json:"schema"`
	ExpectedVersion    int            `json:"expectedVersion"`
	ConfirmDestructive bool           `json:"confirmDestructive"`
}

func (h *AppDataHandler) ready(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if h.svc == nil {
		return "", false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	return userID, true, nil
}

func builderSession(userID string) appdata.Session {
	return appdata.Session{UserID: userID, IsBuilder: true}
}

func (h *AppDataHandler) GetSchema(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	st, err := h.svc.Stored(c.RequestCtx(), c.Params("projectid"))
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"version": st.Version, "schema": st.Schema})
}

func (h *AppDataHandler) PlanSchema(c fiber.Ctx) error {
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
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, viewPlan(plan))
}

func (h *AppDataHandler) ApplySchema(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req applySchemaRequest
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	res, err := h.svc.Apply(c.RequestCtx(), c.Params("projectid"), req.Schema,
		appdata.ApplyOptions{ExpectedVersion: req.ExpectedVersion, ConfirmDestructive: req.ConfirmDestructive})
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"version": res.Version, "noChange": res.NoChange, "plan": viewPlan(res.Plan)})
}

func (h *AppDataHandler) Query(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var q appdata.Query
	if err := c.Bind().Body(&q); err != nil {
		return err
	}
	res, err := h.svc.Query(c.RequestCtx(), c.Params("projectid"), builderSession(userID), q)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"rows": res.Rows, "total": res.Total})
}

func (h *AppDataHandler) InsertRow(c fiber.Ctx) error {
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
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, row)
}

func (h *AppDataHandler) UpdateRow(c fiber.Ctx) error {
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
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, row)
}

func (h *AppDataHandler) DeleteRow(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	if err := h.svc.Delete(c.RequestCtx(), c.Params("projectid"), builderSession(userID), c.Params("table"), c.Params("id")); err != nil {
		return appDataError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *AppDataHandler) GetPayOSConfig(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	status, err := h.svc.GetPayOSStatus(c.RequestCtx(), c.Params("projectid"))
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, status)
}

func (h *AppDataHandler) SavePayOSConfig(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var cfg appdata.PayOSConfig
	if err := c.Bind().Body(&cfg); err != nil {
		return err
	}
	status, err := h.svc.SavePayOSConfig(c.RequestCtx(), c.Params("projectid"), cfg)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, status)
}

func (h *AppDataHandler) DeletePayOSConfig(c fiber.Ctx) error {
	_, ok, err := h.ready(c)
	if !ok {
		return err
	}
	if err := h.svc.DeletePayOSConfig(c.RequestCtx(), c.Params("projectid")); err != nil {
		return appDataError(c, err)
	}
	return utils.SendNoContent(c)
}

// appDataError maps the layer's errors to responses. Messages from the layer name only schema
// objects and the caller's own input; anything unrecognized is logged and not shown.
func appDataError(c fiber.Ctx, err error) error {
	var confirm *appdata.ConfirmationError
	var precheck *appdata.PrecheckError
	var stockErr *appdata.StockError
	switch {
	case errors.As(err, &confirm):
		return utils.SendJSON(c, fiber.StatusConflict, fiber.Map{"code": "needs_confirmation", "error": err.Error(), "plan": viewPlan(confirm.Plan)})
	case errors.As(err, &precheck):
		return utils.SendJSON(c, fiber.StatusUnprocessableEntity, fiber.Map{
			"code": "data_conflict", "error": precheck.Message, "step": precheck.Step.Description, "rows": precheck.Count})
	case errors.As(err, &stockErr):
		return utils.SendJSON(c, fiber.StatusConflict, fiber.Map{
			"code": "insufficient_stock", "error": stockErr.Error(), "productId": stockErr.ProductID, "available": stockErr.Available, "requested": stockErr.Requested})
	case errors.Is(err, appdata.ErrVersionConflict):
		return utils.SendJSON(c, fiber.StatusConflict, fiber.Map{"code": "version_conflict", "error": err.Error()})
	case errors.Is(err, appdata.ErrInvalidQuery), errors.Is(err, appdata.ErrInvalidSchema),
		errors.Is(err, appdata.ErrUnsupportedChange), errors.Is(err, appdata.ErrConstraint),
		errors.Is(err, appdata.ErrInvalidAction), errors.Is(err, appdata.ErrPaymentNotConfigured),
		errors.Is(err, appdata.ErrInvalidWebhook):
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
	case errors.Is(err, appdata.ErrEncryptionUnavailable):
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": err.Error()})
	case errors.Is(err, appdata.ErrPaymentProvider):
		return utils.SendJSON(c, fiber.StatusBadGateway, fiber.Map{"error": err.Error()})
	case errors.Is(err, appdata.ErrNotPermitted):
		return utils.SendJSON(c, fiber.StatusForbidden, fiber.Map{"error": "You are not allowed to do that"})
	case errors.Is(err, appdata.ErrNotFound), errors.Is(err, appdata.ErrProductNotFound):
		return utils.SendJSON(c, fiber.StatusNotFound, fiber.Map{"error": err.Error()})
	}
	log.Printf("appdata: request %s failed: %v", utils.RequestID(c), err)
	return utils.SendJSON(c, fiber.StatusInternalServerError, fiber.Map{"error": "Something went wrong with the app database"})
}
