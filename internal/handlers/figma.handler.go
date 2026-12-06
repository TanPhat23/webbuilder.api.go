package handlers

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/figma"
	"my-go-app/pkg/utils"
)

type FigmaManager interface {
	Status(ctx context.Context, userID string) (figma.Status, error)
	Connect(ctx context.Context, userID, token string) (figma.Status, error)
	Disconnect(ctx context.Context, userID string) error
	Import(ctx context.Context, userID, fileKey, nodeID string) (*figma.ImportResult, error)
}

type FigmaHandler struct{ manager FigmaManager }

func NewFigmaHandler(manager FigmaManager) *FigmaHandler { return &FigmaHandler{manager: manager} }

type figmaConnectRequest struct {
	Token string `json:"token"`
}

type figmaImportRequest struct {
	FileKey string `json:"fileKey"`
	NodeID  string `json:"nodeId"`
}

func sendFigmaError(c fiber.Ctx, err error) error {
	var coded *figma.CodedError
	if errors.As(err, &coded) {
		return utils.SendError(c, coded.Status, coded.Code, nil)
	}
	return utils.SendError(c, fiber.StatusInternalServerError, "figma_failed", err)
}

func (h *FigmaHandler) Status(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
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

func (h *FigmaHandler) Connect(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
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

func (h *FigmaHandler) Disconnect(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.manager.Disconnect(ctx, userID); err != nil {
		return sendFigmaError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *FigmaHandler) Import(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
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
