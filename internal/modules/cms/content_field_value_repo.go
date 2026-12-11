package cms

import (
	"context"
	"errors"
	"fmt"

	"github.com/lucsky/cuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

// ContentFieldValueRepository defines persistence operations for CMS content field values.
type ContentFieldValueRepository interface {
	ListByContentItem(ctx context.Context, contentItemID string) ([]models.ContentFieldValue, error)
	GetByID(ctx context.Context, id string) (*models.ContentFieldValue, error)
	Create(ctx context.Context, cfv *models.ContentFieldValue) (*models.ContentFieldValue, error)
	Update(ctx context.Context, id string, value *string) (*models.ContentFieldValue, error)
	Delete(ctx context.Context, id string) error
}

// GormContentFieldValueRepository implements ContentFieldValueRepository using GORM.
type GormContentFieldValueRepository struct {
	db *gorm.DB
}

// NewContentFieldValueRepository constructs a GORM-backed ContentFieldValueRepository.
func NewContentFieldValueRepository(db *gorm.DB) *GormContentFieldValueRepository {
	return &GormContentFieldValueRepository{db: db}
}

func (r *GormContentFieldValueRepository) ListByContentItem(ctx context.Context, contentItemID string) ([]models.ContentFieldValue, error) {
	if contentItemID == "" {
		return nil, errors.New("contentItemID is required")
	}
	contentFieldValues, err := gorm.G[models.ContentFieldValue](r.db).
		Where("\"ContentItemId\" = ?", contentItemID).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get content field values by content item: %w", err)
	}
	return contentFieldValues, nil
}

func (r *GormContentFieldValueRepository) GetByID(ctx context.Context, id string) (*models.ContentFieldValue, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	contentFieldValue, err := gorm.G[models.ContentFieldValue](r.db).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentFieldValueNotFound
		}
		return nil, fmt.Errorf("failed to get content field value: %w", err)
	}
	return &contentFieldValue, nil
}

func (r *GormContentFieldValueRepository) Create(ctx context.Context, cfv *models.ContentFieldValue) (*models.ContentFieldValue, error) {
	if cfv == nil {
		return nil, errors.New("content field value cannot be nil")
	}
	if cfv.ContentItemId == "" {
		return nil, errors.New("content item ID is required")
	}
	if cfv.FieldId == "" {
		return nil, errors.New("field ID is required")
	}
	if cfv.Id == "" {
		cfv.Id = cuid.New()
	}
	if err := gorm.G[models.ContentFieldValue](r.db).Create(ctx, cfv); err != nil {
		return nil, fmt.Errorf("failed to create content field value: %w", err)
	}
	return cfv, nil
}

func (r *GormContentFieldValueRepository) Update(ctx context.Context, id string, value *string) (*models.ContentFieldValue, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	rowsAffected, err := gorm.G[models.ContentFieldValue](r.db).
		Where("\"Id\" = ?", id).
		Update(ctx, "\"Value\"", value)
	if err != nil {
		return nil, fmt.Errorf("failed to update content field value: %w", err)
	}
	if rowsAffected == 0 {
		return nil, ErrContentFieldValueNotFound
	}
	contentFieldValue, err := gorm.G[models.ContentFieldValue](r.db).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get updated content field value: %w", err)
	}
	return &contentFieldValue, nil
}

func (r *GormContentFieldValueRepository) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id is required")
	}
	rowsAffected, err := gorm.G[models.ContentFieldValue](r.db).
		Where("\"Id\" = ?", id).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete content field value: %w", err)
	}
	if rowsAffected == 0 {
		return ErrContentFieldValueNotFound
	}
	return nil
}
