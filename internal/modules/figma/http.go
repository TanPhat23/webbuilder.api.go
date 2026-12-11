package figma

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

// FigmaManager is the service contract consumed by Figma HTTP handlers.
type FigmaManager interface {
	Status(ctx context.Context, userID string) (Status, error)
	Connect(ctx context.Context, userID, token string) (Status, error)
	Disconnect(ctx context.Context, userID string) error
	Import(ctx context.Context, userID, fileKey, nodeID string) (*ImportResult, error)
}

// Handler serves Figma integration status, credentials, and design import routes.
type Handler struct {
	manager FigmaManager
}

// NewHandler constructs a Figma Handler; manager may be nil to answer 503.
func NewHandler(manager FigmaManager) *Handler {
	return &Handler{manager: manager}
}

// RegisterRoutes mounts the Figma integration and import endpoints onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/integrations/figma", h.Status)
	r.Private(fiber.MethodPut, "/integrations/figma", h.Connect)
	r.Private(fiber.MethodDelete, "/integrations/figma", h.Disconnect)
	r.Project(fiber.MethodPost, "/projects/:projectid/figma/import", "projectid", authz.PermElementCreate, h.Import)
}

type figmaConnectRequest struct {
	Token string `json:"token"`
}

type figmaImportRequest struct {
	FileKey string `json:"fileKey"`
	NodeID  string `json:"nodeId"`
}

func (h *Handler) ready(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if h.manager == nil {
		return "", false, utils.SendError(c, ErrUnavailable.Status, ErrUnavailable.Code, nil)
	}
	return userID, true, nil
}

func sendFigmaError(c fiber.Ctx, err error) error {
	var coded *CodedError
	if errors.As(err, &coded) {
		return utils.SendError(c, coded.Status, coded.Code, nil)
	}
	return utils.SendError(c, fiber.StatusInternalServerError, "figma_failed", err)
}

func (h *Handler) Status(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := h.manager.Status(ctx, userID)
	if err != nil {
		return sendFigmaError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, st)
}

func (h *Handler) Connect(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	req := new(figmaConnectRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := h.manager.Connect(ctx, userID, req.Token)
	if err != nil {
		return sendFigmaError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, st)
}

func (h *Handler) Disconnect(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.manager.Disconnect(ctx, userID); err != nil {
		return sendFigmaError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *Handler) Import(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	req := new(figmaImportRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	res, err := h.manager.Import(ctx, userID, req.FileKey, req.NodeID)
	if err != nil {
		return sendFigmaError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, res)
}
