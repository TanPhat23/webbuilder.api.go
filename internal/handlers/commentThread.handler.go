package handlers

import (
	"errors"
	"my-go-app/internal/models"
	"my-go-app/internal/services"
	"my-go-app/pkg/utils"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type CommentThreadHandler struct {
	svc services.CommentThreadServiceInterface
}

func NewCommentThreadHandler(svc services.CommentThreadServiceInterface) *CommentThreadHandler {
	return &CommentThreadHandler{svc: svc}
}

func respondCommentError(c fiber.Ctx, err error, notFoundMsg, internalMsg string) error {
	if errors.Is(err, services.ErrCommentValidation) {
		return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err)
	}
	return utils.RespondError(c, err, notFoundMsg, internalMsg)
}

// GET /projects/:projectId/comments
func (h *CommentThreadHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectId")
	if err != nil {
		return err
	}
	projectID := ids[0]

	limit, offset := utils.ParsePagination(c, 100)
	filter := models.CommentThreadFilter{
		ProjectId: projectID,
		PageId:    strings.TrimSpace(c.Query("pageId")),
		ElementId: strings.TrimSpace(c.Query("elementId")),
		SortBy:    strings.TrimSpace(c.Query("sort", "activity")),
		Limit:     limit,
		Offset:    offset,
	}
	if resolved := strings.TrimSpace(c.Query("resolved")); resolved != "" {
		if r, parseErr := strconv.ParseBool(resolved); parseErr == nil {
			filter.Resolved = &r
		} else {
			return utils.SendError(c, fiber.StatusBadRequest, "resolved must be true or false", parseErr)
		}
	}

	threads, err := h.svc.ListByProject(c.RequestCtx(), userID, &filter)
	if err != nil {
		return respondCommentError(c, err, "Project not found", "Failed to list comment threads")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"data":  threads,
		"total": len(threads),
	})
}

// POST /projects/:projectId/comments
func (h *CommentThreadHandler) CreateThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectId")
	if err != nil {
		return err
	}
	projectID := ids[0]

	req := new(models.CreateCommentThreadRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	created, err := h.svc.CreateThread(c.RequestCtx(), projectID, userID, req)
	if err != nil {
		return respondCommentError(c, err, "Project or page not found", "Failed to create comment thread")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

// GET /comment-threads/:threadId
func (h *CommentThreadHandler) GetThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}

	thread, err := h.svc.GetThreadByID(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondCommentError(c, err, "Comment thread not found", "Failed to retrieve comment thread")
	}

	return utils.SendJSON(c, fiber.StatusOK, thread)
}

// PATCH /comment-threads/:threadId
func (h *CommentThreadHandler) UpdateThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}

	req := new(models.UpdateCommentThreadRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	updated, err := h.svc.UpdateThread(c.RequestCtx(), ids[0], userID, req)
	if err != nil {
		return respondCommentError(c, err, "Comment thread not found", "Failed to update comment thread")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

// DELETE /comment-threads/:threadId
func (h *CommentThreadHandler) DeleteThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}

	if err := h.svc.DeleteThread(c.RequestCtx(), ids[0], userID); err != nil {
		return respondCommentError(c, err, "Comment thread not found", "Failed to delete comment thread")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"deleted":  true,
		"threadId": ids[0],
	})
}

// POST /comment-threads/:threadId/messages
func (h *CommentThreadHandler) AddMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}

	req := new(models.CreateCommentMessageRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	created, err := h.svc.AddMessage(c.RequestCtx(), ids[0], userID, req.Content)
	if err != nil {
		return respondCommentError(c, err, "Comment thread not found", "Failed to add reply")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

// PATCH /comment-messages/:messageId
func (h *CommentThreadHandler) UpdateMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "messageId")
	if err != nil {
		return err
	}

	req := new(models.UpdateCommentMessageRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	updated, err := h.svc.UpdateMessage(c.RequestCtx(), ids[0], userID, req.Content)
	if err != nil {
		return respondCommentError(c, err, "Comment message not found", "Failed to update comment message")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

// DELETE /comment-messages/:messageId
func (h *CommentThreadHandler) DeleteMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "messageId")
	if err != nil {
		return err
	}

	threadDeleted, err := h.svc.DeleteMessage(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondCommentError(c, err, "Comment message not found", "Failed to delete comment message")
	}

	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"deleted":       true,
		"messageId":     ids[0],
		"threadDeleted": threadDeleted,
	})
}
