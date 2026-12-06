package services

import (
	"context"
	"errors"
	"fmt"
	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/repositories"
	"strings"
	"time"
)

var ErrCommentValidation = errors.New("invalid comment request")

type CommentEventType string

const (
	CommentEventThreadCreated  CommentEventType = "comment:thread:created"
	CommentEventThreadUpdated  CommentEventType = "comment:thread:updated"
	CommentEventThreadDeleted  CommentEventType = "comment:thread:deleted"
	CommentEventMessageCreated CommentEventType = "comment:message:created"
	CommentEventMessageUpdated CommentEventType = "comment:message:updated"
	CommentEventMessageDeleted CommentEventType = "comment:message:deleted"
)

type CommentBroadcastEvent struct {
	Type           CommentEventType       `json:"type"`
	ProjectID      string                 `json:"projectId"`
	PageID         string                 `json:"pageId"`
	ThreadID       string                 `json:"threadId,omitempty"`
	MessageID      string                 `json:"messageId,omitempty"`
	Thread         *models.CommentThread  `json:"thread,omitempty"`
	Message        *models.CommentMessage `json:"message,omitempty"`
	LastActivityAt *time.Time             `json:"lastActivityAt,omitempty"`
	ThreadDeleted  bool                   `json:"threadDeleted,omitempty"`
}

type CommentBroadcaster interface {
	PublishProjectComment(ctx context.Context, projectID string, event CommentBroadcastEvent)
}

type CommentThreadServiceInterface interface {
	CreateThread(ctx context.Context, projectID, userID string, req *models.CreateCommentThreadRequest) (*models.CommentThread, error)
	ListByProject(ctx context.Context, userID string, filter *models.CommentThreadFilter) ([]models.CommentThread, error)
	GetThreadByID(ctx context.Context, threadID, userID string) (*models.CommentThread, error)
	UpdateThread(ctx context.Context, threadID, userID string, req *models.UpdateCommentThreadRequest) (*models.CommentThread, error)
	DeleteThread(ctx context.Context, threadID, userID string) error
	AddMessage(ctx context.Context, threadID, userID string, content string) (*models.CommentMessage, error)
	UpdateMessage(ctx context.Context, messageID, userID string, content string) (*models.CommentMessage, error)
	DeleteMessage(ctx context.Context, messageID, userID string) (bool, error)
}

type CommentThreadService struct {
	repo        repositories.CommentThreadRepositoryInterface
	pageRepo    repositories.PageRepositoryInterface
	projectRepo repositories.ProjectRepositoryInterface
	broadcaster CommentBroadcaster
}

func NewCommentThreadService(
	repo repositories.CommentThreadRepositoryInterface,
	pageRepo repositories.PageRepositoryInterface,
	projectRepo repositories.ProjectRepositoryInterface,
	broadcaster CommentBroadcaster,
) *CommentThreadService {
	return &CommentThreadService{
		repo:        repo,
		pageRepo:    pageRepo,
		projectRepo: projectRepo,
		broadcaster: broadcaster,
	}
}

func (s *CommentThreadService) publish(ctx context.Context, projectID string, event CommentBroadcastEvent) {
	if s.broadcaster != nil {
		s.broadcaster.PublishProjectComment(ctx, projectID, event)
	}
}

func (s *CommentThreadService) mapThreadNotFound(err error) error {
	if errors.Is(err, repositories.ErrCommentThreadNotFound) {
		return fmt.Errorf("%w: comment thread not found", authz.ErrNotFound)
	}
	return err
}

func (s *CommentThreadService) mapMessageNotFound(err error) error {
	if errors.Is(err, repositories.ErrCommentMessageNotFound) {
		return fmt.Errorf("%w: comment message not found", authz.ErrNotFound)
	}
	return err
}

func (s *CommentThreadService) authorize(ctx context.Context, projectID, userID string, perm authz.Permission) error {
	if s.projectRepo == nil {
		return nil
	}
	_, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, perm)
	return err
}

func normalizeContent(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: content cannot be empty", ErrCommentValidation)
	}
	if len([]rune(trimmed)) > 5000 {
		return "", fmt.Errorf("%w: content exceeds 5000 characters", ErrCommentValidation)
	}
	return trimmed, nil
}

func (s *CommentThreadService) CreateThread(
	ctx context.Context,
	projectID, userID string,
	req *models.CreateCommentThreadRequest,
) (*models.CommentThread, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if strings.TrimSpace(projectID) == "" {
		return nil, fmt.Errorf("%w: projectId is required", ErrCommentValidation)
	}
	if req == nil {
		return nil, fmt.Errorf("%w: request body is required", ErrCommentValidation)
	}
	content, err := normalizeContent(req.Content)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.PageId) == "" {
		return nil, fmt.Errorf("%w: pageId is required", ErrCommentValidation)
	}

	anchor := models.CommentAnchorInput{
		AnchorType:   req.AnchorType,
		ElementID:    req.ElementId,
		ElementLabel: req.ElementLabel,
		X:            req.X,
		Y:            req.Y,
		OffsetX:      req.OffsetX,
		OffsetY:      req.OffsetY,
		AnchorWidth:  req.AnchorWidth,
	}
	if err := models.ValidateCommentAnchor(anchor); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCommentValidation, err)
	}

	if err := s.authorize(ctx, projectID, userID, authz.PermCommentCreate); err != nil {
		return nil, err
	}
	if s.pageRepo != nil {
		page, err := s.pageRepo.GetByID(ctx, req.PageId, projectID)
		if err != nil || page == nil {
			return nil, fmt.Errorf("%w: page not found in project", authz.ErrNotFound)
		}
	}

	thread := &models.CommentThread{
		ProjectId:    projectID,
		PageId:       req.PageId,
		AuthorId:     userID,
		AnchorType:   req.AnchorType,
		X:            req.X,
		Y:            req.Y,
		AnchorWidth:  req.AnchorWidth,
		ElementLabel: req.ElementLabel,
	}
	if req.AnchorType == models.AnchorTypeElement {
		el := strings.TrimSpace(*req.ElementId)
		thread.ElementId = &el
		thread.OffsetX = req.OffsetX
		thread.OffsetY = req.OffsetY
	}
	rootMsg := &models.CommentMessage{
		AuthorId: userID,
		Content:  content,
	}

	created, err := s.repo.CreateThread(ctx, thread, rootMsg)
	if err != nil {
		return nil, err
	}

	s.publish(ctx, projectID, CommentBroadcastEvent{
		Type:      CommentEventThreadCreated,
		ProjectID: projectID,
		PageID:    created.PageId,
		ThreadID:  created.Id,
		Thread:    created,
	})
	return created, nil
}

func (s *CommentThreadService) ListByProject(
	ctx context.Context,
	userID string,
	filter *models.CommentThreadFilter,
) ([]models.CommentThread, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if filter == nil || strings.TrimSpace(filter.ProjectId) == "" {
		return nil, fmt.Errorf("%w: projectId is required", ErrCommentValidation)
	}
	if err := s.authorize(ctx, filter.ProjectId, userID, authz.PermCommentView); err != nil {
		return nil, err
	}
	return s.repo.ListByProject(ctx, filter)
}

func (s *CommentThreadService) GetThreadByID(ctx context.Context, threadID, userID string) (*models.CommentThread, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if strings.TrimSpace(threadID) == "" {
		return nil, fmt.Errorf("%w: threadId is required", ErrCommentValidation)
	}
	thread, err := s.repo.GetThreadByID(ctx, threadID)
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}
	if err := s.authorize(ctx, thread.ProjectId, userID, authz.PermCommentView); err != nil {
		return nil, err
	}
	return thread, nil
}

func (s *CommentThreadService) UpdateThread(
	ctx context.Context,
	threadID, userID string,
	req *models.UpdateCommentThreadRequest,
) (*models.CommentThread, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if strings.TrimSpace(threadID) == "" {
		return nil, fmt.Errorf("%w: threadId is required", ErrCommentValidation)
	}
	if req == nil {
		return nil, fmt.Errorf("%w: request body is required", ErrCommentValidation)
	}

	thread, err := s.repo.GetThreadByID(ctx, threadID)
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}

	updates := make(map[string]any)
	now := time.Now().UTC()

	if req.Resolved != nil {
		if err := s.authorize(ctx, thread.ProjectId, userID, authz.PermCommentResolve); err != nil {
			return nil, err
		}
		updates["Resolved"] = *req.Resolved
		if *req.Resolved {
			updates["ResolvedBy"] = userID
			updates["ResolvedAt"] = now
		} else {
			updates["ResolvedBy"] = nil
			updates["ResolvedAt"] = nil
		}
	}

	wantsAnchorMove := req.AnchorType != nil || req.ElementId != nil || req.ElementLabel != nil ||
		req.X != nil || req.Y != nil || req.OffsetX != nil || req.OffsetY != nil || req.AnchorWidth != nil
	if wantsAnchorMove {
		perm := authz.PermCommentEditAll
		if thread.AuthorId == userID {
			perm = authz.PermCommentEditOwn
		}
		if err := s.authorize(ctx, thread.ProjectId, userID, perm); err != nil {
			return nil, err
		}

		next := models.CommentAnchorInput{
			AnchorType:   thread.AnchorType,
			ElementID:    thread.ElementId,
			ElementLabel: thread.ElementLabel,
			X:            thread.X,
			Y:            thread.Y,
			OffsetX:      thread.OffsetX,
			OffsetY:      thread.OffsetY,
			AnchorWidth:  thread.AnchorWidth,
		}
		if req.AnchorType != nil {
			next.AnchorType = *req.AnchorType
		}
		if req.ElementId != nil {
			trimmed := strings.TrimSpace(*req.ElementId)
			if trimmed == "" {
				next.ElementID = nil
			} else {
				next.ElementID = &trimmed
			}
		}
		if req.ElementLabel != nil {
			next.ElementLabel = req.ElementLabel
		}
		if req.X != nil {
			next.X = *req.X
		}
		if req.Y != nil {
			next.Y = *req.Y
		}
		if req.OffsetX != nil {
			next.OffsetX = req.OffsetX
		}
		if req.OffsetY != nil {
			next.OffsetY = req.OffsetY
		}
		if req.AnchorWidth != nil {
			next.AnchorWidth = req.AnchorWidth
		}
		if err := models.ValidateCommentAnchor(next); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCommentValidation, err)
		}

		updates["AnchorType"] = next.AnchorType
		updates["X"] = next.X
		updates["Y"] = next.Y
		updates["AnchorWidth"] = next.AnchorWidth
		updates["ElementLabel"] = next.ElementLabel
		if next.AnchorType == models.AnchorTypePage {
			updates["ElementId"] = nil
			updates["OffsetX"] = nil
			updates["OffsetY"] = nil
		} else {
			updates["ElementId"] = next.ElementID
			updates["OffsetX"] = next.OffsetX
			updates["OffsetY"] = next.OffsetY
		}
	}

	if len(updates) == 0 {
		return nil, fmt.Errorf("%w: no updatable fields supplied", ErrCommentValidation)
	}
	updates["UpdatedAt"] = now

	updated, err := s.repo.UpdateThread(ctx, threadID, updates)
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}

	s.publish(ctx, updated.ProjectId, CommentBroadcastEvent{
		Type:      CommentEventThreadUpdated,
		ProjectID: updated.ProjectId,
		PageID:    updated.PageId,
		ThreadID:  updated.Id,
		Thread:    updated,
	})
	return updated, nil
}

func (s *CommentThreadService) DeleteThread(ctx context.Context, threadID, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return authz.ErrUnauthorized
	}
	if strings.TrimSpace(threadID) == "" {
		return fmt.Errorf("%w: threadId is required", ErrCommentValidation)
	}
	thread, err := s.repo.GetThreadByID(ctx, threadID)
	if err != nil {
		return s.mapThreadNotFound(err)
	}
	perm := authz.PermCommentDeleteAll
	if thread.AuthorId == userID {
		perm = authz.PermCommentDeleteOwn
	}
	if err := s.authorize(ctx, thread.ProjectId, userID, perm); err != nil {
		return err
	}
	if err := s.repo.SoftDeleteThread(ctx, threadID); err != nil {
		return s.mapThreadNotFound(err)
	}
	s.publish(ctx, thread.ProjectId, CommentBroadcastEvent{
		Type:      CommentEventThreadDeleted,
		ProjectID: thread.ProjectId,
		PageID:    thread.PageId,
		ThreadID:  thread.Id,
	})
	return nil
}

func (s *CommentThreadService) AddMessage(ctx context.Context, threadID, userID, rawContent string) (*models.CommentMessage, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if strings.TrimSpace(threadID) == "" {
		return nil, fmt.Errorf("%w: threadId is required", ErrCommentValidation)
	}
	content, err := normalizeContent(rawContent)
	if err != nil {
		return nil, err
	}

	thread, err := s.repo.GetThreadByID(ctx, threadID)
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}
	if err := s.authorize(ctx, thread.ProjectId, userID, authz.PermCommentCreate); err != nil {
		return nil, err
	}

	created, err := s.repo.AddMessage(ctx, &models.CommentMessage{
		ThreadId: threadID,
		AuthorId: userID,
		Content:  content,
	})
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}
	lastAct := created.CreatedAt
	s.publish(ctx, thread.ProjectId, CommentBroadcastEvent{
		Type:           CommentEventMessageCreated,
		ProjectID:      thread.ProjectId,
		PageID:         thread.PageId,
		ThreadID:       thread.Id,
		MessageID:      created.Id,
		Message:        created,
		LastActivityAt: &lastAct,
	})
	return created, nil
}

func (s *CommentThreadService) UpdateMessage(ctx context.Context, messageID, userID, rawContent string) (*models.CommentMessage, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, authz.ErrUnauthorized
	}
	if strings.TrimSpace(messageID) == "" {
		return nil, fmt.Errorf("%w: messageId is required", ErrCommentValidation)
	}
	content, err := normalizeContent(rawContent)
	if err != nil {
		return nil, err
	}

	msg, err := s.repo.GetMessageByID(ctx, messageID)
	if err != nil {
		return nil, s.mapMessageNotFound(err)
	}
	thread, err := s.repo.GetThreadByID(ctx, msg.ThreadId)
	if err != nil {
		return nil, s.mapThreadNotFound(err)
	}
	perm := authz.PermCommentEditAll
	if msg.AuthorId == userID {
		perm = authz.PermCommentEditOwn
	}
	if err := s.authorize(ctx, thread.ProjectId, userID, perm); err != nil {
		return nil, err
	}

	updated, err := s.repo.UpdateMessage(ctx, messageID, content, time.Now().UTC())
	if err != nil {
		return nil, s.mapMessageNotFound(err)
	}
	s.publish(ctx, thread.ProjectId, CommentBroadcastEvent{
		Type:      CommentEventMessageUpdated,
		ProjectID: thread.ProjectId,
		PageID:    thread.PageId,
		ThreadID:  thread.Id,
		MessageID: updated.Id,
		Message:   updated,
	})
	return updated, nil
}

func (s *CommentThreadService) DeleteMessage(ctx context.Context, messageID, userID string) (bool, error) {
	if strings.TrimSpace(userID) == "" {
		return false, authz.ErrUnauthorized
	}
	if strings.TrimSpace(messageID) == "" {
		return false, fmt.Errorf("%w: messageId is required", ErrCommentValidation)
	}

	msg, err := s.repo.GetMessageByID(ctx, messageID)
	if err != nil {
		return false, s.mapMessageNotFound(err)
	}
	thread, err := s.repo.GetThreadByID(ctx, msg.ThreadId)
	if err != nil {
		return false, s.mapThreadNotFound(err)
	}
	perm := authz.PermCommentDeleteAll
	if msg.AuthorId == userID {
		perm = authz.PermCommentDeleteOwn
	}
	if err := s.authorize(ctx, thread.ProjectId, userID, perm); err != nil {
		return false, err
	}

	threadDeleted, err := s.repo.SoftDeleteMessage(ctx, messageID)
	if err != nil {
		return false, s.mapMessageNotFound(err)
	}
	s.publish(ctx, thread.ProjectId, CommentBroadcastEvent{
		Type:          CommentEventMessageDeleted,
		ProjectID:     thread.ProjectId,
		PageID:        thread.PageId,
		ThreadID:      thread.Id,
		MessageID:     messageID,
		ThreadDeleted: threadDeleted,
	})
	return threadDeleted, nil
}
