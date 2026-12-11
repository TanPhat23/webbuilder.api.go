package editor

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

// CustomElementService defines the business contract for custom element operations.
type CustomElementService interface {
	List(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error)
	GetByID(ctx context.Context, id, userID string) (*models.CustomElement, error)
	Create(ctx context.Context, element *models.CustomElement) (*models.CustomElement, error)
	Update(ctx context.Context, id, userID string, updates map[string]any) (*models.CustomElement, error)
	Delete(ctx context.Context, id, userID string) error
	ListPublic(ctx context.Context, category *string, limit, offset int) ([]models.CustomElement, error)
	Duplicate(ctx context.Context, id, userID, newName string) (*models.CustomElement, error)
}

var customElementAllowedCols = map[string]string{
	"name": "Name", "typeId": "TypeId", "description": "Description", "category": "Category",
	"icon": "Icon", "thumbnail": "Thumbnail", "tags": "Tags", "isPublic": "IsPublic",
	"version": "Version", "structure": "Structure", "defaultProps": "DefaultProps",
}

type customElementService struct {
	customElementRepo CustomElementRepository
}

// NewCustomElementService constructs a CustomElementService.
func NewCustomElementService(customElementRepo CustomElementRepository) CustomElementService {
	return &customElementService{customElementRepo: customElementRepo}
}

func (s *customElementService) List(ctx context.Context, userID string, isPublic *bool) ([]models.CustomElement, error) {
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	return s.customElementRepo.List(ctx, userID, isPublic)
}

func (s *customElementService) GetByID(ctx context.Context, id string, userID string) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("custom element id is required")
	}
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	return s.customElementRepo.GetByID(ctx, id, userID)
}

func (s *customElementService) Create(ctx context.Context, element *models.CustomElement) (*models.CustomElement, error) {
	if element == nil {
		return nil, errors.New("custom element cannot be nil")
	}
	if strings.TrimSpace(element.Name) == "" {
		return nil, errors.New("name is required")
	}
	if element.UserId == "" {
		return nil, errors.New("userId is required")
	}
	if len(element.Structure) == 0 {
		return nil, errors.New("structure is required")
	}
	if len(element.DefaultProps) == 0 {
		element.DefaultProps = []byte("{}")
	}
	if strings.TrimSpace(element.Version) == "" {
		element.Version = "1.0.0"
	}

	return s.customElementRepo.Create(ctx, element)
}

func (s *customElementService) Update(ctx context.Context, id string, userID string, updates map[string]any) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("custom element id is required")
	}
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	if len(updates) == 0 {
		return nil, errors.New("no updates provided")
	}

	current, err := s.GetByID(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, errors.New("custom element does not exist")
	}

	if name, ok := updates["name"]; ok {
		if value, ok := name.(string); ok && strings.TrimSpace(value) == "" {
			return nil, errors.New("name cannot be empty")
		}
	}
	if structure, ok := updates["structure"]; ok {
		if value, ok := structure.([]byte); ok && len(value) == 0 {
			return nil, errors.New("structure cannot be empty")
		}
	}
	if version, ok := updates["version"]; ok {
		if value, ok := version.(string); ok && strings.TrimSpace(value) == "" {
			return nil, errors.New("version cannot be empty")
		}
	}
	columns, err := utils.BuildColumnUpdates(updates, customElementAllowedCols)
	if err != nil {
		return nil, err
	}
	return s.customElementRepo.Update(ctx, id, userID, columns)
}

func (s *customElementService) Delete(ctx context.Context, id string, userID string) error {
	if id == "" {
		return errors.New("custom element id is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}

	current, err := s.GetByID(ctx, id, userID)
	if err != nil {
		return err
	}
	if current == nil {
		return errors.New("custom element does not exist")
	}

	return s.customElementRepo.Delete(ctx, id, userID)
}

func (s *customElementService) ListPublic(ctx context.Context, category *string, limit int, offset int) ([]models.CustomElement, error) {
	if limit <= 0 {
		return nil, errors.New("limit must be greater than zero")
	}
	if offset < 0 {
		return nil, errors.New("offset cannot be negative")
	}
	if category != nil && strings.TrimSpace(*category) == "" {
		return nil, errors.New("category cannot be empty")
	}

	return s.customElementRepo.ListPublic(ctx, category, limit, offset)
}

func (s *customElementService) Duplicate(ctx context.Context, id string, userID string, newName string) (*models.CustomElement, error) {
	if id == "" {
		return nil, errors.New("custom element id is required")
	}
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	if strings.TrimSpace(newName) == "" {
		return nil, errors.New("newName is required")
	}

	current, err := s.GetByID(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, errors.New("custom element does not exist")
	}

	return s.customElementRepo.Duplicate(ctx, id, userID, newName)
}

func (s *customElementService) ValidateVersion(version string) error {
	if strings.TrimSpace(version) == "" {
		return errors.New("version is required")
	}

	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return fmt.Errorf("invalid version format: %s", version)
	}

	for _, part := range parts {
		if _, err := strconv.Atoi(part); err != nil {
			return fmt.Errorf("invalid version format: %s", version)
		}
	}

	return nil
}

// CustomElementTypeService defines the business contract for custom element type operations.
type CustomElementTypeService interface {
	List(ctx context.Context) ([]models.CustomElementType, error)
	GetByID(ctx context.Context, id string) (*models.CustomElementType, error)
	GetByName(ctx context.Context, name string) (*models.CustomElementType, error)
	Create(ctx context.Context, ceType *models.CustomElementType) (*models.CustomElementType, error)
	Update(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error)
	Delete(ctx context.Context, id string) error
}

type customElementTypeService struct {
	customElementTypeRepo CustomElementTypeRepository
}

// NewCustomElementTypeService constructs a CustomElementTypeService.
func NewCustomElementTypeService(customElementTypeRepo CustomElementTypeRepository) CustomElementTypeService {
	return &customElementTypeService{customElementTypeRepo: customElementTypeRepo}
}

func (s *customElementTypeService) List(ctx context.Context) ([]models.CustomElementType, error) {
	return s.customElementTypeRepo.List(ctx)
}

func (s *customElementTypeService) GetByID(ctx context.Context, id string) (*models.CustomElementType, error) {
	return s.customElementTypeRepo.GetByID(ctx, id)
}

func (s *customElementTypeService) GetByName(ctx context.Context, name string) (*models.CustomElementType, error) {
	return s.customElementTypeRepo.GetByName(ctx, name)
}

func (s *customElementTypeService) Create(ctx context.Context, ceType *models.CustomElementType) (*models.CustomElementType, error) {
	return s.customElementTypeRepo.Create(ctx, ceType)
}

func (s *customElementTypeService) Update(ctx context.Context, id string, updates map[string]any) (*models.CustomElementType, error) {
	return s.customElementTypeRepo.Update(ctx, id, updates)
}

func (s *customElementTypeService) Delete(ctx context.Context, id string) error {
	return s.customElementTypeRepo.Delete(ctx, id)
}
