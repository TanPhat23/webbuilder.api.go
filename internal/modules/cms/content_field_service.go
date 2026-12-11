package cms

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

// ContentFieldServiceInterface defines the contract consumed by content field HTTP handlers.
type ContentFieldServiceInterface interface {
	ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentField, error)
	ListByContentTypeForUser(ctx context.Context, contentTypeID, userID string) ([]models.ContentField, error)
	GetByID(ctx context.Context, id string) (*models.ContentField, error)
	GetByIDForUser(ctx context.Context, id, userID string) (*models.ContentField, error)
	Create(ctx context.Context, field *models.ContentField) (*models.ContentField, error)
	CreateForUser(ctx context.Context, field *models.ContentField, userID string) (*models.ContentField, error)
	Update(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error)
	UpdateForUser(ctx context.Context, id, userID string, updates map[string]any) (*models.ContentField, error)
	Delete(ctx context.Context, id string) error
	DeleteForUser(ctx context.Context, id, userID string) error
}

// ContentFieldService implements CMS content field business logic and authorization.
type ContentFieldService struct {
	contentFieldRepo ContentFieldRepository
	contentTypeRepo  ContentTypeRepository
	projectRepo      ProjectAccessGetter
}

// NewContentFieldService constructs a ContentFieldService.
func NewContentFieldService(contentFieldRepo ContentFieldRepository) *ContentFieldService {
	return &ContentFieldService{
		contentFieldRepo: contentFieldRepo,
	}
}

// WithAuth configures project-scoped RBAC checks via contentTypeRepo and projectRepo.
func (s *ContentFieldService) WithAuth(
	contentTypeRepo ContentTypeRepository,
	projectRepo ProjectAccessGetter,
) *ContentFieldService {
	s.contentTypeRepo = contentTypeRepo
	s.projectRepo = projectRepo
	return s
}

func (s *ContentFieldService) authorizeContentType(ctx context.Context, contentTypeID, userID string, perm authz.Permission) error {
	if userID == "" {
		return authz.ErrUnauthorized
	}
	if s.contentTypeRepo == nil || s.projectRepo == nil {
		return nil
	}
	ct, err := s.contentTypeRepo.GetByID(ctx, contentTypeID)
	if err != nil {
		return err
	}
	if ct == nil {
		return ErrContentTypeNotFound
	}
	if ct.ProjectId == nil || *ct.ProjectId == "" {
		return fmt.Errorf("%w: content type is not scoped to a project", authz.ErrForbidden)
	}
	_, err = authorizeProjectPerm(ctx, s.projectRepo, *ct.ProjectId, userID, perm)
	return err
}

func (s *ContentFieldService) ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentField, error) {
	if strings.TrimSpace(contentTypeID) == "" {
		return nil, errors.New("contentTypeId is required")
	}
	return s.contentFieldRepo.ListByContentType(ctx, contentTypeID)
}

func (s *ContentFieldService) ListByContentTypeForUser(ctx context.Context, contentTypeID, userID string) ([]models.ContentField, error) {
	if strings.TrimSpace(contentTypeID) == "" {
		return nil, errors.New("contentTypeId is required")
	}
	if err := s.authorizeContentType(ctx, contentTypeID, userID, authz.PermCMSView); err != nil {
		return nil, err
	}
	return s.contentFieldRepo.ListByContentType(ctx, contentTypeID)
}

func (s *ContentFieldService) GetByID(ctx context.Context, id string) (*models.ContentField, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("content field id is required")
	}
	field, err := s.contentFieldRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if field == nil {
		return nil, errors.New("content field does not exist")
	}
	return field, nil
}

func (s *ContentFieldService) GetByIDForUser(ctx context.Context, id, userID string) (*models.ContentField, error) {
	field, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeContentType(ctx, field.ContentTypeId, userID, authz.PermCMSView); err != nil {
		return nil, err
	}
	return field, nil
}

func (s *ContentFieldService) Create(ctx context.Context, field *models.ContentField) (*models.ContentField, error) {
	if field == nil {
		return nil, errors.New("content field cannot be nil")
	}
	if strings.TrimSpace(field.ContentTypeId) == "" {
		return nil, errors.New("contentTypeId is required")
	}
	if strings.TrimSpace(field.Name) == "" {
		return nil, errors.New("name is required")
	}
	if strings.TrimSpace(field.Type) == "" {
		return nil, errors.New("type is required")
	}
	created, err := s.contentFieldRepo.Create(ctx, field)
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *ContentFieldService) CreateForUser(ctx context.Context, field *models.ContentField, userID string) (*models.ContentField, error) {
	if field == nil {
		return nil, errors.New("content field cannot be nil")
	}
	if err := s.authorizeContentType(ctx, field.ContentTypeId, userID, authz.PermCMSEdit); err != nil {
		return nil, err
	}
	return s.Create(ctx, field)
}

func (s *ContentFieldService) Update(ctx context.Context, id string, updates map[string]any) (*models.ContentField, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("content field id is required")
	}
	if len(updates) == 0 {
		return nil, errors.New("no updates provided")
	}

	current, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, errors.New("content field does not exist")
	}

	if name, ok := updates["Name"]; ok {
		if value, ok := name.(string); ok && strings.TrimSpace(value) == "" {
			return nil, errors.New("name cannot be empty")
		}
	}
	if typ, ok := updates["Type"]; ok {
		if value, ok := typ.(string); ok && strings.TrimSpace(value) == "" {
			return nil, errors.New("type cannot be empty")
		}
	}
	if required, ok := updates["Required"]; ok {
		if _, ok := required.(bool); !ok {
			return nil, fmt.Errorf("required must be a boolean")
		}
	}

	updated, err := s.contentFieldRepo.Update(ctx, id, updates)
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *ContentFieldService) UpdateForUser(ctx context.Context, id, userID string, updates map[string]any) (*models.ContentField, error) {
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeContentType(ctx, current.ContentTypeId, userID, authz.PermCMSEdit); err != nil {
		return nil, err
	}
	return s.Update(ctx, id, updates)
}

func (s *ContentFieldService) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("content field id is required")
	}
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if current == nil {
		return errors.New("content field does not exist")
	}
	return s.contentFieldRepo.Delete(ctx, id)
}

func (s *ContentFieldService) DeleteForUser(ctx context.Context, id, userID string) error {
	current, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.authorizeContentType(ctx, current.ContentTypeId, userID, authz.PermCMSEdit); err != nil {
		return err
	}
	return s.contentFieldRepo.Delete(ctx, id)
}
