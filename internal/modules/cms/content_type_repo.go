package cms

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lucsky/cuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

const (
	// DefaultPageSize is the default page size for pagination.
	DefaultPageSize = 20
	// MaxPageSize is the maximum allowed page size for pagination.
	MaxPageSize = 100
)

// ContentTypeRepository defines persistence operations for CMS content types.
type ContentTypeRepository interface {
	List(ctx context.Context) ([]models.ContentType, error)
	ListByProject(ctx context.Context, projectID string) ([]models.ContentType, error)
	ListByUser(ctx context.Context, userID string) ([]models.ContentType, error)
	GetByID(ctx context.Context, id string) (*models.ContentType, error)
	GetByProjectAndSlugOrID(ctx context.Context, projectID, slugOrID string) (*models.ContentType, error)
	Create(ctx context.Context, ct *models.ContentType) (*models.ContentType, error)
	Update(ctx context.Context, id string, updates map[string]any) (*models.ContentType, error)
	Delete(ctx context.Context, id string) error
}

// GormContentTypeRepository implements ContentTypeRepository using GORM.
type GormContentTypeRepository struct {
	db *gorm.DB
}

// NewContentTypeRepository constructs a GORM-backed ContentTypeRepository.
func NewContentTypeRepository(db *gorm.DB) *GormContentTypeRepository {
	return &GormContentTypeRepository{db: db}
}

func normalizeUpdateColumns(updates map[string]any) {
	for key, value := range updates {
		if key == "" {
			continue
		}
		column := strings.ToUpper(key[:1]) + key[1:]
		if column != key {
			if _, exists := updates[column]; !exists {
				updates[column] = value
			}
			delete(updates, key)
		}
	}
}

func (r *GormContentTypeRepository) List(ctx context.Context) ([]models.ContentType, error) {
	contentTypes, err := gorm.G[models.ContentType](r.db).
		Order("\"CreatedAt\" DESC").
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get content types: %w", err)
	}
	return contentTypes, nil
}

// ListByProject retrieves all content types belonging to projectID.
func (r *GormContentTypeRepository) ListByProject(ctx context.Context, projectID string) ([]models.ContentType, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	contentTypes, err := gorm.G[models.ContentType](r.db).
		Preload("Fields", nil).
		Where("\"ProjectId\" = ?", projectID).
		Order("\"CreatedAt\" DESC").
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get content types: %w", err)
	}
	return contentTypes, nil
}

// ListByUser retrieves content types for all non-deleted projects userID can view.
func (r *GormContentTypeRepository) ListByUser(ctx context.Context, userID string) ([]models.ContentType, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}
	var contentTypes []models.ContentType
	err := r.db.WithContext(ctx).
		Model(&models.ContentType{}).
		Joins(`JOIN "Project" ON "Project"."Id" = "ContentType"."ProjectId"`).
		Where(`"Project"."DeletedAt" IS NULL AND ("Project"."OwnerId" = ? OR EXISTS (SELECT 1 FROM "Collaborator" WHERE "Collaborator"."ProjectId" = "Project"."Id" AND "Collaborator"."UserId" = ?))`, userID, userID).
		Order(`"ContentType"."CreatedAt" DESC`).
		Find(&contentTypes).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get user content types: %w", err)
	}
	return contentTypes, nil
}

func (r *GormContentTypeRepository) GetByID(ctx context.Context, id string) (*models.ContentType, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	contentType, err := gorm.G[models.ContentType](r.db).
		Preload("Fields", nil).
		Preload("Items", nil).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentTypeNotFound
		}
		return nil, fmt.Errorf("failed to get content type: %w", err)
	}
	return &contentType, nil
}

func (r *GormContentTypeRepository) GetByProjectAndSlugOrID(ctx context.Context, projectID, slugOrID string) (*models.ContentType, error) {
	if projectID == "" || slugOrID == "" {
		return nil, errors.New("projectID and slugOrID are required")
	}
	var contentType models.ContentType
	err := r.db.WithContext(ctx).
		Model(&models.ContentType{}).
		Preload("Fields").
		Joins(`JOIN public."Project" ON public."Project"."Id" = public."ContentType"."ProjectId"`).
		Where(`public."ContentType"."ProjectId" = ? AND (public."ContentType"."Id" = ? OR public."ContentType"."Slug" = ?) AND public."Project"."Published" = true AND public."Project"."DeletedAt" IS NULL`, projectID, slugOrID, slugOrID).
		First(&contentType).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentTypeNotFound
		}
		return nil, fmt.Errorf("failed to get content type by project and slug/id: %w", err)
	}
	return &contentType, nil
}

func (r *GormContentTypeRepository) GetByName(ctx context.Context, name string) (*models.ContentType, error) {
	if name == "" {
		return nil, errors.New("name is required")
	}
	contentType, err := gorm.G[models.ContentType](r.db).
		Where("\"Name\" = ?", name).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentTypeNotFound
		}
		return nil, fmt.Errorf("failed to get content type by name: %w", err)
	}
	return &contentType, nil
}

func (r *GormContentTypeRepository) Create(ctx context.Context, ct *models.ContentType) (*models.ContentType, error) {
	if ct == nil {
		return nil, errors.New("content type cannot be nil")
	}
	if ct.Name == "" {
		return nil, errors.New("content type name is required")
	}

	var exists bool
	var err error
	if ct.ProjectId != nil && *ct.ProjectId != "" {
		var count int64
		count, err = gorm.G[models.ContentType](r.db).
			Where(`"ProjectId" = ? AND "Name" = ?`, *ct.ProjectId, ct.Name).
			Count(ctx, "*")
		exists = count > 0
	} else {
		exists, err = r.ExistsByName(ctx, ct.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to check content type existence: %w", err)
	}
	if exists {
		return nil, ErrContentTypeDuplicate
	}

	if ct.Id == "" {
		ct.Id = cuid.New()
	}

	if ct.Slug == "" {
		ct.Slug = models.SlugifyCollectionName(ct.Name, ct.Id)
	} else {
		ct.Slug = models.SlugifyCollectionName(ct.Slug, ct.Id)
	}
	if ct.ProjectId != nil && *ct.ProjectId != "" {
		slugCount, slugErr := gorm.G[models.ContentType](r.db).
			Where(`"ProjectId" = ? AND "Slug" = ?`, *ct.ProjectId, ct.Slug).
			Count(ctx, "*")
		if slugErr == nil && slugCount > 0 {
			suffix := ct.Id
			if len(suffix) > 6 {
				suffix = suffix[len(suffix)-6:]
			}
			ct.Slug = ct.Slug + "-" + suffix
		}
	}
	if ct.RateLimitPerMin <= 0 {
		ct.RateLimitPerMin = 30
	}

	now := time.Now()
	ct.CreatedAt = now
	ct.UpdatedAt = now

	err = gorm.G[models.ContentType](r.db).Create(ctx, ct)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrContentTypeDuplicate
		}
		return nil, fmt.Errorf("failed to create content type: %w", err)
	}
	return ct, nil
}

func (r *GormContentTypeRepository) Update(ctx context.Context, id string, updates map[string]any) (*models.ContentType, error) {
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

	normalizeUpdateColumns(updates)

	if newName, ok := updates["Name"].(string); ok {
		q := gorm.G[models.ContentType](r.db).Where(`"Name" = ? AND "Id" != ?`, newName, id)
		if existing.ProjectId != nil && *existing.ProjectId != "" {
			q = q.Where(`"ProjectId" = ?`, *existing.ProjectId)
		} else {
			q = q.Where(`"ProjectId" IS NULL`)
		}
		existingCount, err := q.Count(ctx, "*")
		if err != nil {
			return nil, fmt.Errorf("failed to check name uniqueness: %w", err)
		}
		if existingCount > 0 {
			return nil, ErrContentTypeDuplicate
		}
	}

	if newSlug, ok := updates["Slug"].(string); ok {
		q := gorm.G[models.ContentType](r.db).Where(`"Slug" = ? AND "Id" != ?`, newSlug, id)
		if existing.ProjectId != nil && *existing.ProjectId != "" {
			q = q.Where(`"ProjectId" = ?`, *existing.ProjectId)
		} else {
			q = q.Where(`"ProjectId" IS NULL`)
		}
		slugCount, err := q.Count(ctx, "*")
		if err != nil {
			return nil, fmt.Errorf("failed to check slug uniqueness: %w", err)
		}
		if slugCount > 0 {
			return nil, ErrContentTypeDuplicate
		}
	}

	updates["UpdatedAt"] = time.Now()

	err = r.db.WithContext(ctx).
		Model(&models.ContentType{}).
		Where("\"Id\" = ?", id).
		Updates(updates).Error
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrContentTypeDuplicate
		}
		return nil, fmt.Errorf("failed to update content type: %w", err)
	}

	contentType, err := gorm.G[models.ContentType](r.db).
		Where("\"Id\" = ?", id).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get updated content type: %w", err)
	}
	return &contentType, nil
}

func (r *GormContentTypeRepository) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id is required")
	}
	rowsAffected, err := gorm.G[models.ContentType](r.db).
		Where("\"Id\" = ?", id).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete content type: %w", err)
	}
	if rowsAffected == 0 {
		return ErrContentTypeNotFound
	}
	return nil
}

func (r *GormContentTypeRepository) ExistsByName(ctx context.Context, name string) (bool, error) {
	if name == "" {
		return false, errors.New("name is required")
	}
	count, err := gorm.G[models.ContentType](r.db).
		Where("\"Name\" = ?", name).
		Count(ctx, "*")
	if err != nil {
		return false, fmt.Errorf("failed to check content type existence: %w", err)
	}
	return count > 0, nil
}

func (r *GormContentTypeRepository) ExistsByID(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, errors.New("id is required")
	}
	count, err := gorm.G[models.ContentType](r.db).
		Where("\"Id\" = ?", id).
		Count(ctx, "*")
	if err != nil {
		return false, fmt.Errorf("failed to check content type existence: %w", err)
	}
	return count > 0, nil
}

func (r *GormContentTypeRepository) ListWithFieldCount(ctx context.Context) ([]map[string]any, error) {
	var results []map[string]any
	err := r.db.WithContext(ctx).
		Model(&models.ContentType{}).
		Select(`public."ContentType".*, COUNT(public."ContentField"."Id") as field_count`).
		Joins(`LEFT JOIN public."ContentField" ON public."ContentField"."ContentTypeId" = public."ContentType"."Id"`).
		Group(`public."ContentType"."Id"`).
		Order(`public."ContentType"."CreatedAt" DESC`).
		Scan(&results).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get content types with field count: %w", err)
	}
	return results, nil
}

func (r *GormContentTypeRepository) ListWithItemCount(ctx context.Context) ([]map[string]any, error) {
	var results []map[string]any
	err := r.db.WithContext(ctx).
		Model(&models.ContentType{}).
		Select(`public."ContentType".*, COUNT(public."ContentItem"."Id") as item_count`).
		Joins(`LEFT JOIN public."ContentItem" ON public."ContentItem"."ContentTypeId" = public."ContentType"."Id"`).
		Group(`public."ContentType"."Id"`).
		Order(`public."ContentType"."CreatedAt" DESC`).
		Scan(&results).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get content types with item count: %w", err)
	}
	return results, nil
}
