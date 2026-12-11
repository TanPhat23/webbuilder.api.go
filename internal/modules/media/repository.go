package media

import (
	"context"
	"errors"
	"fmt"
	"time"

	"my-go-app/internal/models"

	"gorm.io/gorm"
)

// ErrImageNotFound is returned when a requested image record does not exist or is soft-deleted.
var ErrImageNotFound = errors.New("image not found")

// Repository defines persistence operations for uploaded image metadata.
type Repository interface {
	Create(ctx context.Context, image models.Image) (*models.Image, error)
	ListByUser(ctx context.Context, userID string) ([]models.Image, error)
	GetByID(ctx context.Context, imageID string, userID string) (*models.Image, error)
	GetPublicByID(ctx context.Context, imageID string) (*models.Image, error)
	Delete(ctx context.Context, imageID string, userID string) error
	SoftDelete(ctx context.Context, imageID string, userID string) error
	ListAll(ctx context.Context, limit int, offset int) ([]models.Image, error)
}

type gormRepository struct {
	db *gorm.DB
}

// NewRepository constructs a GORM-backed image Repository.
func NewRepository(db *gorm.DB) Repository {
	return &gormRepository{db: db}
}

func (r *gormRepository) Create(ctx context.Context, image models.Image) (*models.Image, error) {
	if err := gorm.G[models.Image](r.db).Create(ctx, &image); err != nil {
		return nil, fmt.Errorf("failed to create image: %w", err)
	}
	return &image, nil
}

func (r *gormRepository) ListByUser(ctx context.Context, userID string) ([]models.Image, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	images, err := gorm.G[models.Image](r.db).
		Where(`"UserId" = ? AND "DeletedAt" IS NULL`, userID).
		Order(`"CreatedAt" DESC`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get images by user ID: %w", err)
	}
	return images, nil
}

func (r *gormRepository) GetByID(ctx context.Context, imageID, userID string) (*models.Image, error) {
	if imageID == "" {
		return nil, errors.New("imageID is required")
	}
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	image, err := gorm.G[models.Image](r.db).
		Where(`"ImageId" = ? AND "UserId" = ? AND "DeletedAt" IS NULL`, imageID, userID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrImageNotFound
		}
		return nil, fmt.Errorf("failed to get image by ID: %w", err)
	}
	return &image, nil
}

func (r *gormRepository) GetPublicByID(ctx context.Context, imageID string) (*models.Image, error) {
	if imageID == "" {
		return nil, errors.New("imageID is required")
	}

	image, err := gorm.G[models.Image](r.db).
		Where(`"ImageId" = ? AND "DeletedAt" IS NULL`, imageID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrImageNotFound
		}
		return nil, fmt.Errorf("failed to get public image by ID: %w", err)
	}
	return &image, nil
}

func (r *gormRepository) Delete(ctx context.Context, imageID, userID string) error {
	if imageID == "" {
		return errors.New("imageID is required")
	}
	if userID == "" {
		return errors.New("userID is required")
	}

	rowsAffected, err := gorm.G[models.Image](r.db).
		Where(`"ImageId" = ? AND "UserId" = ?`, imageID, userID).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete image: %w", err)
	}
	if rowsAffected == 0 {
		return ErrImageNotFound
	}
	return nil
}

func (r *gormRepository) SoftDelete(ctx context.Context, imageID, userID string) error {
	if imageID == "" {
		return errors.New("imageID is required")
	}
	if userID == "" {
		return errors.New("userID is required")
	}

	now := time.Now()
	rowsAffected, err := gorm.G[models.Image](r.db).
		Where(`"ImageId" = ? AND "UserId" = ? AND "DeletedAt" IS NULL`, imageID, userID).
		Update(ctx, `"DeletedAt"`, now)
	if err != nil {
		return fmt.Errorf("failed to soft-delete image: %w", err)
	}
	if rowsAffected == 0 {
		return ErrImageNotFound
	}
	return nil
}

func (r *gormRepository) ListAll(ctx context.Context, limit, offset int) ([]models.Image, error) {
	query := gorm.G[models.Image](r.db).
		Where(`"DeletedAt" IS NULL`).
		Order(`"CreatedAt" DESC`)

	if limit > 0 {
		query = query.Limit(limit)
	}
	if offset > 0 {
		query = query.Offset(offset)
	}

	images, err := query.Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get all images: %w", err)
	}
	return images, nil
}
