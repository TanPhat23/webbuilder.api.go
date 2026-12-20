package cms

import (
	"context"
	"errors"
	"fmt"

	"github.com/lucsky/cuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

// ContentFieldRepository defines persistence operations for CMS content fields.
type ContentFieldRepository interface {
	ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentField, error)
	GetByID(ctx context.Context, id string) (*models.ContentField, error)
	Create(ctx context.Context, cf *models.ContentField) (*models.ContentField, error)
	Update(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error)
	Delete(ctx context.Context, id string) error
}

// GormContentFieldRepository implements ContentFieldRepository using GORM.
type GormContentFieldRepository struct {
	db *gorm.DB
}

// NewContentFieldRepository constructs a GORM-backed ContentFieldRepository.
func NewContentFieldRepository(db *gorm.DB) *GormContentFieldRepository {
	return &GormContentFieldRepository{db: db}
}

func (r *GormContentFieldRepository) ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentField, error) {
	if contentTypeID == "" {
		return nil, errors.New("contentTypeID is required")
	}
	contentFields, err := gorm.G[models.ContentField](r.db).
		Where("\"ContentTypeId\" = ?", contentTypeID).
		Order("\"Position\" ASC, \"Name\" ASC").
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get content fields by content type: %w", err)
	}
	return contentFields, nil
}

func (r *GormContentFieldRepository) GetByID(ctx context.Context, id string) (*models.ContentField, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	contentField, err := gorm.G[models.ContentField](r.db).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentFieldNotFound
		}
		return nil, fmt.Errorf("failed to get content field: %w", err)
	}
	return &contentField, nil
}

func (r *GormContentFieldRepository) Create(ctx context.Context, cf *models.ContentField) (*models.ContentField, error) {
	if cf == nil {
		return nil, errors.New("content field cannot be nil")
	}
	count, err := gorm.G[models.ContentField](r.db).
		Where("\"ContentTypeId\" = ? AND \"Name\" = ?", cf.ContentTypeId, cf.Name).
		Count(ctx, "*")
	if err != nil {
		return nil, fmt.Errorf("failed to check content field existence: %w", err)
	}
	if count > 0 {
		return nil, ErrContentFieldDuplicate
	}
	if cf.Id == "" {
		cf.Id = cuid.New()
	}
	if err := gorm.G[models.ContentField](r.db).Create(ctx, cf); err != nil {
		return nil, fmt.Errorf("failed to create content field: %w", err)
	}
	return cf, nil
}

func (r *GormContentFieldRepository) Update(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	if len(updates) == 0 {
		return nil, errors.New("no updates provided")
	}

	existing, err := r.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	utils.NormalizeUpdateColumns(updates)
	if newName, ok := updates["Name"].(string); ok {
		count, err := gorm.G[models.ContentField](r.db).
			Where("\"ContentTypeId\" = ? AND \"Name\" = ? AND \"Id\" != ?", existing.ContentTypeId, newName, id).
			Count(ctx, "*")
		if err != nil {
			return nil, fmt.Errorf("failed to check name uniqueness: %w", err)
		}
		if count > 0 {
			return nil, ErrContentFieldDuplicate
		}
	}

	err = r.db.WithContext(ctx).
		Model(&models.ContentField{}).
		Where("\"Id\" = ?", id).
		Updates(updates).Error
	if err != nil {
		return nil, fmt.Errorf("failed to update content field: %w", err)
	}

	contentField, err := gorm.G[models.ContentField](r.db).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get updated content field: %w", err)
	}
	return &contentField, nil
}

func (r *GormContentFieldRepository) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id is required")
	}
	rowsAffected, err := gorm.G[models.ContentField](r.db).
		Where("\"Id\" = ?", id).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete content field: %w", err)
	}
	if rowsAffected == 0 {
		return ErrContentFieldNotFound
	}
	return nil
}
