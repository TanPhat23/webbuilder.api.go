package collab

import (
	"errors"
	"strconv"
	"strings"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
)

// CommentHandler serves comment thread and reply HTTP endpoints.
type CommentHandler struct {
	svc CommentService
}

// NewCommentHandler constructs a CommentHandler; svc may be nil to answer 503.
func NewCommentHandler(svc CommentService) *CommentHandler {
	return &CommentHandler{svc: svc}
}

// RegisterRoutes mounts comment thread and message endpoints onto r.
func (h *CommentHandler) RegisterRoutes(r *httpx.Router) {
	r.Project(fiber.MethodGet, "/projects/:projectId/comments", "projectId", authz.PermCommentView, h.ListByProject)
	r.Project(fiber.MethodPost, "/projects/:projectId/comments", "projectId", authz.PermCommentCreate, h.CreateThread)
	r.Private(fiber.MethodGet, "/comment-threads/:threadId", h.GetThread)
	r.Private(fiber.MethodPatch, "/comment-threads/:threadId", h.UpdateThread)
	r.Private(fiber.MethodDelete, "/comment-threads/:threadId", h.DeleteThread)
	r.Private(fiber.MethodPost, "/comment-threads/:threadId/messages", h.AddMessage)
	r.Private(fiber.MethodPatch, "/comment-messages/:messageId", h.UpdateMessage)
	r.Private(fiber.MethodDelete, "/comment-messages/:messageId", h.DeleteMessage)
}

func (h *CommentHandler) ready(c fiber.Ctx) (bool, error) {
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Comments service is not configured"})
	}
	return true, nil
}

func respondCommentError(c fiber.Ctx, err error, notFoundMsg, internalMsg string) error {
	if errors.Is(err, ErrCommentValidation) {
		return utils.SendError(c, fiber.StatusBadRequest, err.Error(), err)
	}
	return utils.RespondError(c, err, notFoundMsg, internalMsg)
}

// ListByProject handles GET /projects/:projectId/comments.
func (h *CommentHandler) ListByProject(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// CreateThread handles POST /projects/:projectId/comments.
func (h *CommentHandler) CreateThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "projectId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// GetThread handles GET /comment-threads/:threadId.
func (h *CommentHandler) GetThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	thread, err := h.svc.GetThreadByID(c.RequestCtx(), ids[0], userID)
	if err != nil {
		return respondCommentError(c, err, "Comment thread not found", "Failed to retrieve comment thread")
	}

	return utils.SendJSON(c, fiber.StatusOK, thread)
}

// UpdateThread handles PATCH /comment-threads/:threadId.
func (h *CommentHandler) UpdateThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// DeleteThread handles DELETE /comment-threads/:threadId.
func (h *CommentHandler) DeleteThread(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// AddMessage handles POST /comment-threads/:threadId/messages.
func (h *CommentHandler) AddMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "threadId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// UpdateMessage handles PATCH /comment-messages/:messageId.
func (h *CommentHandler) UpdateMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "messageId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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

// DeleteMessage handles DELETE /comment-messages/:messageId.
func (h *CommentHandler) DeleteMessage(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "messageId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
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
