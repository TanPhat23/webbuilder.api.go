package editor

import (
	"context"
	"errors"
	"fmt"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

// SnapshotService defines the business contract for snapshot operations.
type SnapshotService interface {
	Save(ctx context.Context, projectID string, snapshot *models.Snapshot) error
	SaveForUser(ctx context.Context, projectID, userID string, snapshot *models.Snapshot) error
	ListByProject(ctx context.Context, projectID, userID string) ([]models.Snapshot, error)
	GetByID(ctx context.Context, id string) (*models.Snapshot, error)
	GetByIDForUser(ctx context.Context, projectID, snapshotID, userID string) (*models.Snapshot, error)
	Delete(ctx context.Context, id string) error
	DeleteForUser(ctx context.Context, snapshotID, projectID, userID string) error
}

type snapshotService struct {
	snapshotRepo SnapshotRepository
	elementRepo  ElementRepository
	projectRepo  ProjectAccess
}

// NewSnapshotService constructs a SnapshotService.
func NewSnapshotService(
	snapshotRepo SnapshotRepository,
	elementRepo ElementRepository,
	projectRepo ProjectAccess,
) SnapshotService {
	return &snapshotService{
		snapshotRepo: snapshotRepo,
		elementRepo:  elementRepo,
		projectRepo:  projectRepo,
	}
}

func (s *snapshotService) Save(ctx context.Context, projectID string, snapshot *models.Snapshot) error {
	if err := s.Validate(ctx, snapshot); err != nil {
		return err
	}
	if projectID == "" {
		return errors.New("projectId is required")
	}

	return s.snapshotRepo.Save(ctx, projectID, snapshot)
}

func (s *snapshotService) SaveForUser(ctx context.Context, projectID, userID string, snapshot *models.Snapshot) error {
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if userID == "" {
		return authz.ErrUnauthorized
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermSnapshotCreate); err != nil {
		return err
	}
	return s.Save(ctx, projectID, snapshot)
}

func (s *snapshotService) ListByProject(ctx context.Context, projectID, userID string) ([]models.Snapshot, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermSnapshotView); err != nil {
		return nil, err
	}

	return s.snapshotRepo.ListByProject(ctx, projectID)
}

func (s *snapshotService) GetByID(ctx context.Context, id string) (*models.Snapshot, error) {
	if id == "" {
		return nil, errors.New("snapshot id is required")
	}

	return s.snapshotRepo.GetByID(ctx, id)
}

func (s *snapshotService) GetByIDForUser(ctx context.Context, projectID, snapshotID, userID string) (*models.Snapshot, error) {
	if snapshotID == "" {
		return nil, errors.New("snapshot id is required")
	}
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if userID == "" {
		return nil, authz.ErrUnauthorized
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermSnapshotView); err != nil {
		return nil, err
	}

	snapshot, err := s.snapshotRepo.GetByID(ctx, snapshotID)
	if err != nil {
		return nil, err
	}
	if snapshot == nil || snapshot.ProjectId != projectID {
		return nil, fmt.Errorf("%w: snapshot not found", authz.ErrNotFound)
	}
	return snapshot, nil
}

func (s *snapshotService) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("snapshot id is required")
	}

	return s.snapshotRepo.Delete(ctx, id)
}

func (s *snapshotService) DeleteForUser(ctx context.Context, snapshotID, projectID, userID string) error {
	if snapshotID == "" {
		return errors.New("snapshot id is required")
	}
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}

	snapshot, err := s.snapshotRepo.GetByID(ctx, snapshotID)
	if err != nil {
		return err
	}
	if snapshot == nil {
		return errors.New("snapshot does not exist")
	}
	if snapshot.ProjectId != projectID {
		return errors.New("snapshot does not belong to the specified project")
	}

	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermSnapshotDelete); err != nil {
		return err
	}

	return s.snapshotRepo.Delete(ctx, snapshotID)
}

func (s *snapshotService) Validate(_ context.Context, snapshot *models.Snapshot) error {
	if snapshot == nil {
		return errors.New("snapshot cannot be nil")
	}
	if snapshot.ProjectId == "" {
		return errors.New("snapshot project ID is required")
	}
	if len(snapshot.Elements) == 0 {
		return errors.New("snapshot elements are required")
	}
	return nil
}
