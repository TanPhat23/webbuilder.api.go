package editor

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

var (
	// ErrCustomElementNotFound is returned when a custom element cannot be found.
	ErrCustomElementNotFound = errors.New("custom element not found")
	// ErrCustomElementUnauthorized is returned when a caller does not own the custom element.
	ErrCustomElementUnauthorized = errors.New("unauthorized to access custom element")
	// ErrCustomElementAlreadyExists is returned on a duplicate custom element name for the owner.
	ErrCustomElementAlreadyExists = errors.New("custom element with this name already exists")

	// ErrCustomElementTypeNotFound is returned when a custom element type cannot be found.
	ErrCustomElementTypeNotFound = errors.New("custom element type not found")
	// ErrCustomElementTypeAlreadyExists is returned when a custom element type name already exists.
	ErrCustomElementTypeAlreadyExists = errors.New("custom element type with this name already exists")
)

// CustomElementRepository defines persistence operations for user-saved custom elements.
type CustomElementRepository interface {
	List(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error)
	GetByID(ctx context.Context, id string, userID string) (*models.CustomElement, error)
	Create(ctx context.Context, customElement *models.CustomElement) (*models.CustomElement, error)
	Update(ctx context.Context, id string, userID string, updates map[string]any) (*models.CustomElement, error)
	Delete(ctx context.Context, id string, userID string) error
	ListPublic(ctx context.Context, category *string, limit int, offset int) ([]models.CustomElement, error)
	Duplicate(ctx context.Context, id string, userID string, newName string) (*models.CustomElement, error)
}

type gormCustomElementRepository struct {
	db *gorm.DB
}

// NewCustomElementRepository constructs a GORM-backed CustomElementRepository.
func NewCustomElementRepository(db *gorm.DB) CustomElementRepository {
	return &gormCustomElementRepository{db: db}
}

func isCustomElementNameConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		pgErr.ConstraintName == "CustomElement_UserId_Name_key"
}

func (r *gormCustomElementRepository) List(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	query := gorm.G[models.CustomElement](r.db).Where(`"UserId" = ?`, userID)
	if isPublic != nil {
		query = query.Where(`"IsPublic" = ?`, *isPublic)
	}

	customElements, err := query.Order(`"CreatedAt" DESC`).Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get custom elements: %w", err)
	}

	return customElements, nil
}

func (r *gormCustomElementRepository) GetByID(ctx context.Context, id string, userID string) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	customElement, err := gorm.G[models.CustomElement](r.db).
		Where(`"Id" = ? AND ("UserId" = ? OR "IsPublic" = ?)`, id, userID, true).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementNotFound
		}
		return nil, fmt.Errorf("failed to get custom element: %w", err)
	}

	return &customElement, nil
}

func (r *gormCustomElementRepository) Create(ctx context.Context, customElement *models.CustomElement) (*models.CustomElement, error) {
	if customElement == nil {
		return nil, errors.New("customElement is required")
	}
	if customElement.UserId == "" {
		return nil, errors.New("userId is required")
	}
	if customElement.Name == "" {
		return nil, errors.New("name is required")
	}

	if err := gorm.G[models.CustomElement](r.db).Create(ctx, customElement); err != nil {
		if isCustomElementNameConflict(err) {
			return nil, ErrCustomElementAlreadyExists
		}
		return nil, fmt.Errorf("failed to create custom element: %w", err)
	}

	return customElement, nil
}

func (r *gormCustomElementRepository) Update(ctx context.Context, id string, userID string, updates map[string]any) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	customElement, err := gorm.G[models.CustomElement](r.db).
		Where(`"Id" = ? AND "UserId" = ?`, id, userID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementUnauthorized
		}
		return nil, fmt.Errorf("failed to find custom element: %w", err)
	}

	utils.NormalizeUpdateColumns(updates)

	result := r.db.WithContext(ctx).
		Model(&customElement).
		Where(`"UserId" = ?`, userID).
		Updates(updates)
	if result.Error != nil {
		if isCustomElementNameConflict(result.Error) {
			return nil, ErrCustomElementAlreadyExists
		}
		return nil, fmt.Errorf("failed to update custom element: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, ErrCustomElementUnauthorized
	}

	err = r.db.WithContext(ctx).
		Where(`"Id" = ? AND "UserId" = ?`, id, userID).
		First(&customElement).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch updated custom element: %w", err)
	}

	return &customElement, nil
}

func (r *gormCustomElementRepository) Delete(ctx context.Context, id string, userID string) error {
	if id == "" {
		return errors.New("id is required")
	}
	if userID == "" {
		return errors.New("userID is required")
	}

	rowsAffected, err := gorm.G[models.CustomElement](r.db).
		Where(`"Id" = ? AND "UserId" = ?`, id, userID).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete custom element: %w", err)
	}
	if rowsAffected == 0 {
		return ErrCustomElementUnauthorized
	}

	return nil
}

func (r *gormCustomElementRepository) ListPublic(ctx context.Context, category *string, limit int, offset int) ([]models.CustomElement, error) {
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}

	query := gorm.G[models.CustomElement](r.db).Where(`"IsPublic" = ?`, true)
	if category != nil && *category != "" {
		query = query.Where(`"Category" = ?`, *category)
	}

	customElements, err := query.
		Order(`"CreatedAt" DESC`).
		Limit(limit).
		Offset(offset).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get public custom elements: %w", err)
	}

	return customElements, nil
}

func (r *gormCustomElementRepository) Duplicate(ctx context.Context, id string, userID string, newName string) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}
	if userID == "" {
		return nil, errors.New("userID is required")
	}
	if newName == "" {
		return nil, errors.New("newName is required")
	}

	original, err := gorm.G[models.CustomElement](r.db).
		Where(`"Id" = ? AND ("UserId" = ? OR "IsPublic" = ?)`, id, userID, true).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementNotFound
		}
		return nil, fmt.Errorf("failed to find custom element: %w", err)
	}

	duplicate := models.CustomElement{
		Name:         newName,
		Description:  original.Description,
		Category:     original.Category,
		Icon:         original.Icon,
		Thumbnail:    original.Thumbnail,
		Structure:    original.Structure,
		DefaultProps: original.DefaultProps,
		Tags:         original.Tags,
		UserId:       userID,
		IsPublic:     false,
		Version:      original.Version,
	}

	if err := gorm.G[models.CustomElement](r.db).Create(ctx, &duplicate); err != nil {
		return nil, fmt.Errorf("failed to duplicate custom element: %w", err)
	}

	return &duplicate, nil
}

// CustomElementTypeRepository defines persistence operations for custom element types.
type CustomElementTypeRepository interface {
	List(ctx context.Context) ([]models.CustomElementType, error)
	GetByID(ctx context.Context, id string) (*models.CustomElementType, error)
	GetByName(ctx context.Context, name string) (*models.CustomElementType, error)
	Create(ctx context.Context, customElementType *models.CustomElementType) (*models.CustomElementType, error)
	Update(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error)
	Delete(ctx context.Context, id string) error
}

type gormCustomElementTypeRepository struct {
	db *gorm.DB
}

// NewCustomElementTypeRepository constructs a GORM-backed CustomElementTypeRepository.
func NewCustomElementTypeRepository(db *gorm.DB) CustomElementTypeRepository {
	return &gormCustomElementTypeRepository{db: db}
}

func (r *gormCustomElementTypeRepository) List(ctx context.Context) ([]models.CustomElementType, error) {
	customElementTypes, err := gorm.G[models.CustomElementType](r.db).
		Order(`"Name" ASC`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get custom element types: %w", err)
	}

	return customElementTypes, nil
}

func (r *gormCustomElementTypeRepository) GetByID(ctx context.Context, id string) (*models.CustomElementType, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}

	customElementType, err := gorm.G[models.CustomElementType](r.db).
		Where(`"Id" = ?`, id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementTypeNotFound
		}
		return nil, fmt.Errorf("failed to get custom element type: %w", err)
	}

	return &customElementType, nil
}

func (r *gormCustomElementTypeRepository) GetByName(ctx context.Context, name string) (*models.CustomElementType, error) {
	if name == "" {
		return nil, errors.New("name is required")
	}

	customElementType, err := gorm.G[models.CustomElementType](r.db).
		Where(`"Name" = ?`, name).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementTypeNotFound
		}
		return nil, fmt.Errorf("failed to get custom element type: %w", err)
	}

	return &customElementType, nil
}

func (r *gormCustomElementTypeRepository) Create(ctx context.Context, customElementType *models.CustomElementType) (*models.CustomElementType, error) {
	if customElementType == nil {
		return nil, errors.New("customElementType is required")
	}
	if customElementType.Name == "" {
		return nil, errors.New("name is required")
	}

	count, err := gorm.G[models.CustomElementType](r.db).
		Where(`"Name" = ?`, customElementType.Name).
		Count(ctx, "*")
	if err != nil {
		return nil, fmt.Errorf("failed to check for existing custom element type: %w", err)
	}
	if count > 0 {
		return nil, ErrCustomElementTypeAlreadyExists
	}

	if err := gorm.G[models.CustomElementType](r.db).Create(ctx, customElementType); err != nil {
		return nil, fmt.Errorf("failed to create custom element type: %w", err)
	}

	return customElementType, nil
}

func (r *gormCustomElementTypeRepository) Update(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error) {
	if id == "" {
		return nil, errors.New("id is required")
	}

	customElementType, err := gorm.G[models.CustomElementType](r.db).
		Where(`"Id" = ?`, id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCustomElementTypeNotFound
		}
		return nil, fmt.Errorf("failed to find custom element type: %w", err)
	}

	utils.NormalizeUpdateColumns(updates)

	if err := r.db.WithContext(ctx).Model(&customElementType).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to update custom element type: %w", err)
	}

	if err := r.db.WithContext(ctx).Where(`"Id" = ?`, id).First(&customElementType).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch updated custom element type: %w", err)
	}

	return &customElementType, nil
}

func (r *gormCustomElementTypeRepository) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id is required")
	}

	rowsAffected, err := gorm.G[models.CustomElementType](r.db).
		Where(`"Id" = ?`, id).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete custom element type: %w", err)
	}
	if rowsAffected == 0 {
		return ErrCustomElementTypeNotFound
	}

	return nil
}
