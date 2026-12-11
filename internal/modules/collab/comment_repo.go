package collab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"my-go-app/internal/models"
	"my-go-app/pkg/ids"

	"gorm.io/gorm"
)

var (
	// ErrCommentThreadNotFound is returned when a comment thread does not exist or is soft-deleted.
	ErrCommentThreadNotFound = errors.New("comment thread not found")
	// ErrCommentMessageNotFound is returned when a comment message does not exist or is soft-deleted.
	ErrCommentMessageNotFound = errors.New("comment message not found")
)

// CommentThreadRepository defines persistence operations for comment threads and messages.
type CommentThreadRepository interface {
	CreateThread(ctx context.Context, thread *models.CommentThread, root *models.CommentMessage) (*models.CommentThread, error)
	GetThreadByID(ctx context.Context, id string) (*models.CommentThread, error)
	ListByProject(ctx context.Context, filter *models.CommentThreadFilter) ([]models.CommentThread, error)
	UpdateThread(ctx context.Context, id string, updates map[string]any) (*models.CommentThread, error)
	SoftDeleteThread(ctx context.Context, id string) error
	AddMessage(ctx context.Context, msg *models.CommentMessage) (*models.CommentMessage, error)
	GetMessageByID(ctx context.Context, id string) (*models.CommentMessage, error)
	UpdateMessage(ctx context.Context, id string, content string, editedAt time.Time) (*models.CommentMessage, error)
	SoftDeleteMessage(ctx context.Context, id string) (bool, error)
}

type gormCommentThreadRepository struct {
	db *gorm.DB
}

// NewCommentThreadRepository constructs a GORM-backed CommentThreadRepository.
func NewCommentThreadRepository(db *gorm.DB) CommentThreadRepository {
	return &gormCommentThreadRepository{db: db}
}

func resolveThreadOrderClause(sortBy string) string {
	switch sortBy {
	case "newest":
		return `"CreatedAt" DESC, "Id" DESC`
	case "oldest":
		return `"CreatedAt" ASC, "Id" ASC`
	default:
		return `"LastActivityAt" DESC, "CreatedAt" DESC, "Id" DESC`
	}
}

func (r *gormCommentThreadRepository) CreateThread(
	ctx context.Context,
	thread *models.CommentThread,
	root *models.CommentMessage,
) (*models.CommentThread, error) {
	if thread == nil {
		return nil, errors.New("comment thread cannot be nil")
	}
	if root == nil {
		return nil, errors.New("root comment message cannot be nil")
	}
	if strings.TrimSpace(thread.ProjectId) == "" {
		return nil, errors.New("projectId is required")
	}
	if strings.TrimSpace(thread.PageId) == "" {
		return nil, errors.New("pageId is required")
	}
	if strings.TrimSpace(thread.AuthorId) == "" {
		return nil, errors.New("authorId is required")
	}
	if strings.TrimSpace(root.Content) == "" {
		return nil, errors.New("comment content is required")
	}
	if thread.Id == "" {
		id, err := ids.NewV7()
		if err != nil {
			return nil, err
		}
		thread.Id = id
	}
	if root.Id == "" {
		id, err := ids.NewV7()
		if err != nil {
			return nil, err
		}
		root.Id = id
	}
	now := time.Now().UTC()
	if thread.CreatedAt.IsZero() {
		thread.CreatedAt = now
	}
	if thread.UpdatedAt.IsZero() {
		thread.UpdatedAt = now
	}
	if thread.LastActivityAt.IsZero() {
		thread.LastActivityAt = now
	}
	root.ThreadId = thread.Id
	if root.AuthorId == "" {
		root.AuthorId = thread.AuthorId
	}
	if root.CreatedAt.IsZero() {
		root.CreatedAt = now
	}
	if root.UpdatedAt.IsZero() {
		root.UpdatedAt = now
	}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := gorm.G[models.CommentThread](tx).Create(ctx, thread); err != nil {
			return fmt.Errorf("failed to create comment thread: %w", err)
		}
		if err := gorm.G[models.CommentMessage](tx).Create(ctx, root); err != nil {
			return fmt.Errorf("failed to create root comment message: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return r.GetThreadByID(ctx, thread.Id)
}

func (r *gormCommentThreadRepository) GetThreadByID(ctx context.Context, id string) (*models.CommentThread, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("thread id is required")
	}
	var thread models.CommentThread
	err := r.db.WithContext(ctx).
		Preload("Author").
		Preload("ResolvedByUser").
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
		First(&thread).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCommentThreadNotFound
		}
		return nil, fmt.Errorf("failed to get comment thread: %w", err)
	}

	threads := []models.CommentThread{thread}
	if err := r.hydrateThreads(ctx, threads); err != nil {
		return nil, err
	}
	return &threads[0], nil
}

func (r *gormCommentThreadRepository) ListByProject(ctx context.Context, filter *models.CommentThreadFilter) ([]models.CommentThread, error) {
	if filter == nil || strings.TrimSpace(filter.ProjectId) == "" {
		return nil, errors.New("projectId is required")
	}

	query := r.db.WithContext(ctx).
		Model(&models.CommentThread{}).
		Preload("Author").
		Preload("ResolvedByUser").
		Where(`"ProjectId" = ? AND "DeletedAt" IS NULL`, filter.ProjectId)

	if strings.TrimSpace(filter.PageId) != "" {
		query = query.Where(`"PageId" = ?`, filter.PageId)
	}
	if strings.TrimSpace(filter.ElementId) != "" {
		query = query.Where(`"ElementId" = ?`, filter.ElementId)
	}
	if filter.Resolved != nil {
		query = query.Where(`"Resolved" = ?`, *filter.Resolved)
	}

	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	query = query.Order(resolveThreadOrderClause(filter.SortBy)).Limit(limit)
	if filter.Offset > 0 {
		query = query.Offset(filter.Offset)
	}

	var threads []models.CommentThread
	if err := query.Find(&threads).Error; err != nil {
		return nil, fmt.Errorf("failed to list comment threads: %w", err)
	}
	if len(threads) == 0 {
		return []models.CommentThread{}, nil
	}

	if err := r.hydrateThreads(ctx, threads); err != nil {
		return nil, err
	}
	return threads, nil
}

func (r *gormCommentThreadRepository) UpdateThread(ctx context.Context, id string, updates map[string]any) (*models.CommentThread, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("thread id is required")
	}
	if len(updates) == 0 {
		return nil, errors.New("no updates provided")
	}
	if _, exists := updates["UpdatedAt"]; !exists {
		updates["UpdatedAt"] = time.Now().UTC()
	}

	res := r.db.WithContext(ctx).
		Model(&models.CommentThread{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
		Updates(updates)
	if res.Error != nil {
		return nil, fmt.Errorf("failed to update comment thread: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrCommentThreadNotFound
	}
	return r.GetThreadByID(ctx, id)
}

func (r *gormCommentThreadRepository) SoftDeleteThread(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("thread id is required")
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.CommentThread{}).
			Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
			Updates(map[string]any{"DeletedAt": now, "UpdatedAt": now})
		if res.Error != nil {
			return fmt.Errorf("failed to delete comment thread: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrCommentThreadNotFound
		}
		if err := tx.Model(&models.CommentMessage{}).
			Where(`"ThreadId" = ? AND "DeletedAt" IS NULL`, id).
			Updates(map[string]any{"DeletedAt": now, "UpdatedAt": now}).Error; err != nil {
			return fmt.Errorf("failed to delete thread messages: %w", err)
		}
		return nil
	})
}

func (r *gormCommentThreadRepository) AddMessage(ctx context.Context, msg *models.CommentMessage) (*models.CommentMessage, error) {
	if msg == nil {
		return nil, errors.New("comment message cannot be nil")
	}
	if strings.TrimSpace(msg.ThreadId) == "" {
		return nil, errors.New("threadId is required")
	}
	if strings.TrimSpace(msg.AuthorId) == "" {
		return nil, errors.New("authorId is required")
	}
	if strings.TrimSpace(msg.Content) == "" {
		return nil, errors.New("comment content is required")
	}
	if msg.Id == "" {
		id, err := ids.NewV7()
		if err != nil {
			return nil, err
		}
		msg.Id = id
	}
	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = now
	}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.CommentThread{}).
			Where(`"Id" = ? AND "DeletedAt" IS NULL`, msg.ThreadId).
			Updates(map[string]any{"LastActivityAt": now, "UpdatedAt": now})
		if res.Error != nil {
			return fmt.Errorf("failed to update thread activity: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrCommentThreadNotFound
		}
		if err := gorm.G[models.CommentMessage](tx).Create(ctx, msg); err != nil {
			return fmt.Errorf("failed to create comment message: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return r.GetMessageByID(ctx, msg.Id)
}

func (r *gormCommentThreadRepository) GetMessageByID(ctx context.Context, id string) (*models.CommentMessage, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("message id is required")
	}
	var msg models.CommentMessage
	err := r.db.WithContext(ctx).
		Preload("Author").
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
		First(&msg).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCommentMessageNotFound
		}
		return nil, fmt.Errorf("failed to get comment message: %w", err)
	}
	return &msg, nil
}

func (r *gormCommentThreadRepository) UpdateMessage(ctx context.Context, id string, content string, editedAt time.Time) (*models.CommentMessage, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("message id is required")
	}
	if strings.TrimSpace(content) == "" {
		return nil, errors.New("comment content is required")
	}
	res := r.db.WithContext(ctx).
		Model(&models.CommentMessage{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
		Updates(map[string]any{
			"Content":   content,
			"EditedAt":  editedAt,
			"UpdatedAt": editedAt,
		})
	if res.Error != nil {
		return nil, fmt.Errorf("failed to update comment message: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrCommentMessageNotFound
	}
	return r.GetMessageByID(ctx, id)
}

func (r *gormCommentThreadRepository) SoftDeleteMessage(ctx context.Context, id string) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, errors.New("message id is required")
	}

	var target models.CommentMessage
	err := r.db.WithContext(ctx).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
		First(&target).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrCommentMessageNotFound
		}
		return false, fmt.Errorf("failed to load comment message: %w", err)
	}

	var rootID string
	err = r.db.WithContext(ctx).
		Model(&models.CommentMessage{}).
		Select(`"Id"`).
		Where(`"ThreadId" = ? AND "DeletedAt" IS NULL`, target.ThreadId).
		Order(`"CreatedAt" ASC, "Id" ASC`).
		Limit(1).
		Scan(&rootID).Error
	if err != nil {
		return false, fmt.Errorf("failed to determine root message: %w", err)
	}

	now := time.Now().UTC()
	isRoot := rootID == target.Id
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if isRoot {
			if err := tx.Model(&models.CommentMessage{}).
				Where(`"ThreadId" = ? AND "DeletedAt" IS NULL`, target.ThreadId).
				Updates(map[string]any{"DeletedAt": now, "UpdatedAt": now}).Error; err != nil {
				return fmt.Errorf("failed to delete thread messages: %w", err)
			}
			if err := tx.Model(&models.CommentThread{}).
				Where(`"Id" = ? AND "DeletedAt" IS NULL`, target.ThreadId).
				Updates(map[string]any{"DeletedAt": now, "UpdatedAt": now}).Error; err != nil {
				return fmt.Errorf("failed to delete parent thread: %w", err)
			}
			return nil
		}

		res := tx.Model(&models.CommentMessage{}).
			Where(`"Id" = ? AND "DeletedAt" IS NULL`, id).
			Updates(map[string]any{"DeletedAt": now, "UpdatedAt": now})
		if res.Error != nil {
			return fmt.Errorf("failed to delete comment message: %w", res.Error)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return isRoot, nil
}

func (r *gormCommentThreadRepository) hydrateThreads(ctx context.Context, threads []models.CommentThread) error {
	threadIDs := make([]string, 0, len(threads))
	elemIDSet := make(map[string]struct{})
	for i := range threads {
		threadIDs = append(threadIDs, threads[i].Id)
		if threads[i].AnchorType == models.AnchorTypeElement && threads[i].ElementId != nil && *threads[i].ElementId != "" {
			elemIDSet[*threads[i].ElementId] = struct{}{}
		}
	}

	var msgs []models.CommentMessage
	if err := r.db.WithContext(ctx).
		Preload("Author").
		Where(`"ThreadId" IN ? AND "DeletedAt" IS NULL`, threadIDs).
		Order(`"CreatedAt" ASC, "Id" ASC`).
		Find(&msgs).Error; err != nil {
		return fmt.Errorf("failed to load thread messages: %w", err)
	}

	msgByThread := make(map[string][]models.CommentMessage, len(threads))
	for _, m := range msgs {
		msgByThread[m.ThreadId] = append(msgByThread[m.ThreadId], m)
	}

	liveElemIDs := make(map[string]bool, len(elemIDSet))
	if len(elemIDSet) > 0 {
		elemIDs := make([]string, 0, len(elemIDSet))
		for eid := range elemIDSet {
			elemIDs = append(elemIDs, eid)
		}
		var foundIDs []string
		if err := r.db.WithContext(ctx).
			Model(&models.Element{}).
			Select(`"Id"`).
			Where(`"Id" IN ?`, elemIDs).
			Scan(&foundIDs).Error; err != nil {
			return fmt.Errorf("failed to verify anchored elements: %w", err)
		}
		for _, fid := range foundIDs {
			liveElemIDs[fid] = true
		}
	}

	for i := range threads {
		list := msgByThread[threads[i].Id]
		if list == nil {
			list = []models.CommentMessage{}
		}
		threads[i].Messages = list
		if len(list) > 0 {
			threads[i].ReplyCount = len(list) - 1
		}
		if threads[i].AnchorType == models.AnchorTypeElement && threads[i].ElementId != nil && *threads[i].ElementId != "" {
			threads[i].Orphaned = !liveElemIDs[*threads[i].ElementId]
		}
	}
	return nil
}
