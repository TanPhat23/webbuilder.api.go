package editor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"my-go-app/internal/models"
)

var (
	// ErrSnapshotNotFound is returned when a snapshot cannot be found.
	ErrSnapshotNotFound = errors.New("snapshot not found")
	// ErrInvalidSnapshotType is returned for unsupported snapshot types.
	ErrInvalidSnapshotType = errors.New("invalid snapshot type")
)

const (
	SnapshotTypeWorking   = "working"
	SnapshotTypeVersion   = "version"
	SnapshotTypePublished = "published"
)

// SnapshotRepository defines persistence operations for project snapshots.
type SnapshotRepository interface {
	Save(ctx context.Context, projectID string, snapshot *models.Snapshot) error
	ListByProject(ctx context.Context, projectID string) ([]models.Snapshot, error)
	GetByID(ctx context.Context, snapshotID string) (*models.Snapshot, error)
	Delete(ctx context.Context, snapshotID string) error
}

type gormSnapshotRepository struct {
	db *gorm.DB
}

// NewSnapshotRepository constructs a GORM-backed SnapshotRepository.
func NewSnapshotRepository(db *gorm.DB) SnapshotRepository {
	return &gormSnapshotRepository{db: db}
}

func (r *gormSnapshotRepository) Save(ctx context.Context, projectID string, snapshot *models.Snapshot) error {
	if snapshot == nil {
		return errors.New("snapshot cannot be nil")
	}
	if projectID == "" {
		return errors.New("projectID is required")
	}
	if snapshot.Type == "" {
		return errors.New("snapshot type is required")
	}
	if !isValidSnapshotType(snapshot.Type) {
		return ErrInvalidSnapshotType
	}

	_, err := gorm.G[models.Project](r.db).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrProjectNotFound
		}
		return fmt.Errorf("failed to validate project existence: %w", err)
	}

	snapshot.ProjectId = projectID
	if snapshot.Type == SnapshotTypeWorking {
		return r.upsertWorkingSnapshot(ctx, snapshot)
	}

	return r.createSnapshot(ctx, snapshot)
}

func (r *gormSnapshotRepository) upsertWorkingSnapshot(ctx context.Context, snapshot *models.Snapshot) error {
	existing, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" = ?`, snapshot.ProjectId, SnapshotTypeWorking).
		Order(`"CreatedAt" DESC`).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return r.createSnapshot(ctx, snapshot)
		}
		return fmt.Errorf("failed to check existing working snapshot: %w", err)
	}

	snapshot.Id = existing.Id
	snapshot.CreatedAt = existing.CreatedAt

	err = r.db.WithContext(ctx).
		Model(&models.Snapshot{}).
		Where(`"Id" = ?`, existing.Id).
		Updates(snapshot).Error
	if err != nil {
		return fmt.Errorf("failed to update working snapshot: %w", err)
	}

	return nil
}

func (r *gormSnapshotRepository) createSnapshot(ctx context.Context, snapshot *models.Snapshot) error {
	now := time.Now()
	if snapshot.CreatedAt.IsZero() {
		snapshot.CreatedAt = now
	}

	if err := gorm.G[models.Snapshot](r.db).Create(ctx, snapshot); err != nil {
		return fmt.Errorf("failed to create snapshot: %w", err)
	}

	return nil
}

func (r *gormSnapshotRepository) ListByProject(ctx context.Context, projectID string) ([]models.Snapshot, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}

	snapshots, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ?`, projectID).
		Order(`"CreatedAt" DESC`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get snapshots by project ID: %w", err)
	}

	return snapshots, nil
}

func (r *gormSnapshotRepository) ListByProjectAndType(ctx context.Context, projectID, snapshotType string) ([]models.Snapshot, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	if snapshotType == "" {
		return nil, errors.New("snapshot type is required")
	}
	if !isValidSnapshotType(snapshotType) {
		return nil, ErrInvalidSnapshotType
	}

	snapshots, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" = ?`, projectID, snapshotType).
		Order(`"CreatedAt" DESC`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get snapshots by project ID and type: %w", err)
	}

	return snapshots, nil
}

func (r *gormSnapshotRepository) GetByID(ctx context.Context, snapshotID string) (*models.Snapshot, error) {
	if snapshotID == "" {
		return nil, errors.New("snapshotID is required")
	}

	snapshot, err := gorm.G[models.Snapshot](r.db).
		Where(`"Id" = ?`, snapshotID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSnapshotNotFound
		}
		return nil, fmt.Errorf("failed to get snapshot: %w", err)
	}

	return &snapshot, nil
}

func (r *gormSnapshotRepository) GetLatestWorking(ctx context.Context, projectID string) (*models.Snapshot, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}

	snapshot, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" = ?`, projectID, SnapshotTypeWorking).
		Order(`"CreatedAt" DESC`).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSnapshotNotFound
		}
		return nil, fmt.Errorf("failed to get latest working snapshot: %w", err)
	}

	return &snapshot, nil
}

func (r *gormSnapshotRepository) GetLatestPublished(ctx context.Context, projectID string) (*models.Snapshot, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}

	snapshot, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" = ?`, projectID, SnapshotTypePublished).
		Order(`"CreatedAt" DESC`).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSnapshotNotFound
		}
		return nil, fmt.Errorf("failed to get latest published snapshot: %w", err)
	}

	return &snapshot, nil
}

func (r *gormSnapshotRepository) Delete(ctx context.Context, snapshotID string) error {
	if snapshotID == "" {
		return errors.New("snapshotID is required")
	}

	rowsAffected, err := gorm.G[models.Snapshot](r.db).
		Where(`"Id" = ?`, snapshotID).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete snapshot: %w", err)
	}
	if rowsAffected == 0 {
		return ErrSnapshotNotFound
	}

	return nil
}

func (r *gormSnapshotRepository) DeleteByProject(ctx context.Context, projectID string) error {
	if projectID == "" {
		return errors.New("projectID is required")
	}

	if _, err := gorm.G[models.Snapshot](r.db).Where(`"ProjectId" = ?`, projectID).Delete(ctx); err != nil {
		return fmt.Errorf("failed to delete snapshots by project ID: %w", err)
	}

	return nil
}

func (r *gormSnapshotRepository) DeleteOlderThan(ctx context.Context, projectID string, olderThan time.Duration) error {
	if projectID == "" {
		return errors.New("projectID is required")
	}

	cutoffTime := time.Now().Add(-olderThan)
	if _, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" != ? AND "CreatedAt" < ?`, projectID, SnapshotTypeWorking, cutoffTime).
		Delete(ctx); err != nil {
		return fmt.Errorf("failed to delete old snapshots: %w", err)
	}

	return nil
}

func (r *gormSnapshotRepository) CountByProject(ctx context.Context, projectID string) (int64, error) {
	if projectID == "" {
		return 0, errors.New("projectID is required")
	}

	count, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ?`, projectID).
		Count(ctx, "*")
	if err != nil {
		return 0, fmt.Errorf("failed to count snapshots: %w", err)
	}

	return count, nil
}

func (r *gormSnapshotRepository) CountByType(ctx context.Context, projectID, snapshotType string) (int64, error) {
	if projectID == "" {
		return 0, errors.New("projectID is required")
	}
	if snapshotType == "" {
		return 0, errors.New("snapshot type is required")
	}
	if !isValidSnapshotType(snapshotType) {
		return 0, ErrInvalidSnapshotType
	}

	count, err := gorm.G[models.Snapshot](r.db).
		Where(`"ProjectId" = ? AND "Type" = ?`, projectID, snapshotType).
		Count(ctx, "*")
	if err != nil {
		return 0, fmt.Errorf("failed to count snapshots by type: %w", err)
	}

	return count, nil
}

func (r *gormSnapshotRepository) ExistsByID(ctx context.Context, snapshotID string) (bool, error) {
	if snapshotID == "" {
		return false, errors.New("snapshotID is required")
	}

	count, err := gorm.G[models.Snapshot](r.db).
		Where(`"Id" = ?`, snapshotID).
		Count(ctx, "*")
	if err != nil {
		return false, fmt.Errorf("failed to check snapshot existence: %w", err)
	}

	return count > 0, nil
}

func isValidSnapshotType(snapshotType string) bool {
	switch snapshotType {
	case SnapshotTypeWorking, SnapshotTypeVersion, SnapshotTypePublished:
		return true
	default:
		return false
	}
}
