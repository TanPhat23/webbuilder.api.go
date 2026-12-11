package editor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

// ErrInvalidPageSlug is returned when dynamic route segments are used on a non-dynamic page.
var ErrInvalidPageSlug = errors.New("dynamic :param or * segments are only allowed on dynamic pages")

// PageService defines the business contract for page operations.
type PageService interface {
	ListByProject(ctx context.Context, projectID, userID string) ([]models.Page, error)
	GetByID(ctx context.Context, pageID string) (*models.Page, error)
	GetByIDForUser(ctx context.Context, projectID, pageID, userID string) (*models.Page, error)
	GetPublicByID(ctx context.Context, projectID, pageID string) (*models.Page, error)
	Create(ctx context.Context, page *models.Page) (*models.Page, error)
	CreateForUser(ctx context.Context, page *models.Page, userID string) (*models.Page, error)
	Update(ctx context.Context, pageID string, page *models.Page) (*models.Page, error)
	UpdateFields(ctx context.Context, pageID string, updates map[string]any) error
	UpdateFieldsForUser(ctx context.Context, projectID, pageID, userID string, updates map[string]any) error
	Delete(ctx context.Context, pageID string) error
	DeleteForUser(ctx context.Context, pageID, projectID, userID string) error
}

type pageService struct {
	pageRepo    PageRepository
	projectRepo ProjectAccess
}

// NewPageService constructs a PageService.
func NewPageService(pageRepo PageRepository, projectRepo ProjectAccess) PageService {
	return &pageService{
		pageRepo:    pageRepo,
		projectRepo: projectRepo,
	}
}

func (s *pageService) ListByProject(ctx context.Context, projectID, userID string) ([]models.Page, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}

	isMember, err := resolveProjectVisibility(ctx, s.projectRepo, projectID, userID)
	if err != nil {
		return nil, err
	}

	pages, err := s.pageRepo.ListByProject(ctx, projectID)
	if err != nil || isMember {
		return pages, err
	}

	visible := make([]models.Page, 0, len(pages))
	for _, page := range pages {
		if page.Type != models.PageTypeComponent {
			visible = append(visible, page)
		} else if code, ok := publicComponentPage(page); ok {
			visible = append(visible, code)
		}
	}
	return visible, nil
}

func publicComponentPage(page models.Page) (models.Page, bool) {
	var stored struct {
		Version    json.RawMessage `json:"version"`
		CompiledJs string          `json:"compiledJs"`
	}
	if len(page.CodePreamble) == 0 || json.Unmarshal(page.CodePreamble, &stored) != nil || strings.TrimSpace(stored.CompiledJs) == "" {
		return models.Page{}, false
	}
	code := map[string]any{"imports": "", "top": "", "body": "", "compiledJs": stored.CompiledJs}
	if len(stored.Version) > 0 && string(stored.Version) != "null" {
		code["version"] = stored.Version
	}
	raw, err := json.Marshal(code)
	if err != nil {
		return models.Page{}, false
	}
	return models.Page{Id: page.Id, ProjectId: page.ProjectId, Type: page.Type, CodePreamble: raw}, true
}

func (s *pageService) GetByID(ctx context.Context, pageID string) (*models.Page, error) {
	if pageID == "" {
		return nil, errors.New("pageId is required")
	}
	return s.pageRepo.GetByID(ctx, pageID, "")
}

func (s *pageService) GetByIDForUser(ctx context.Context, projectID, pageID, userID string) (*models.Page, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if pageID == "" {
		return nil, errors.New("pageId is required")
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermPageView); err != nil {
		return nil, err
	}
	return s.pageRepo.GetByID(ctx, pageID, projectID)
}

func (s *pageService) GetPublicByID(ctx context.Context, projectID, pageID string) (*models.Page, error) {
	if projectID == "" || pageID == "" {
		return nil, errors.New("projectId and pageId are required")
	}
	project, err := s.projectRepo.GetPublicByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, ErrProjectNotFound
	}
	page, err := s.pageRepo.GetByID(ctx, pageID, projectID)
	if err != nil {
		return nil, err
	}
	if page == nil || page.Type == models.PageTypeComponent {
		return nil, ErrPageNotFound
	}
	return page, nil
}

func (s *pageService) Create(ctx context.Context, page *models.Page) (*models.Page, error) {
	if page == nil {
		return nil, errors.New("page cannot be nil")
	}
	if page.ProjectId == "" {
		return nil, errors.New("projectId is required")
	}
	if page.Name == "" {
		return nil, errors.New("page name is required")
	}
	if page.Type == "" {
		return nil, errors.New("page type is required")
	}

	project, err := s.projectRepo.GetPublicByID(ctx, page.ProjectId)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, errors.New("project does not exist")
	}

	return s.insertPage(ctx, page)
}

func (s *pageService) checkRouteCollision(ctx context.Context, projectID, excludePageID, pageType, slug string) error {
	if pageType == models.PageTypeComponent {
		return nil
	}
	if pageType != models.PageTypeDynamic && models.HasDynamicSegments(slug) {
		return ErrInvalidPageSlug
	}
	if !models.HasDynamicSegments(slug) {
		return nil
	}
	canonical := models.CanonicalRoutePattern(slug)
	pages, err := s.pageRepo.ListByProject(ctx, projectID)
	if err != nil {
		return err
	}
	for _, existing := range pages {
		if existing.Id == excludePageID || existing.Type == models.PageTypeComponent {
			continue
		}
		if models.CanonicalRoutePattern(existing.Slug) == canonical {
			return ErrPageSlugTaken
		}
	}
	return nil
}

func (s *pageService) insertPage(ctx context.Context, page *models.Page) (*models.Page, error) {
	if err := s.checkRouteCollision(ctx, page.ProjectId, "", page.Type, page.Slug); err != nil {
		return nil, err
	}
	if err := s.pageRepo.Create(ctx, page); err != nil {
		return nil, err
	}
	return page, nil
}

func (s *pageService) Update(ctx context.Context, pageID string, page *models.Page) (*models.Page, error) {
	if pageID == "" {
		return nil, errors.New("pageId is required")
	}
	if page == nil {
		return nil, errors.New("page cannot be nil")
	}

	page.Id = pageID
	if err := s.pageRepo.Update(ctx, page); err != nil {
		return nil, err
	}
	return page, nil
}

func (s *pageService) UpdateFields(ctx context.Context, pageID string, updates map[string]any) error {
	if pageID == "" {
		return errors.New("pageId is required")
	}
	if len(updates) == 0 {
		return errors.New("no updates provided")
	}
	return s.pageRepo.UpdateFields(ctx, pageID, updates)
}

func (s *pageService) UpdateFieldsForUser(ctx context.Context, projectID, pageID, userID string, updates map[string]any) error {
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if pageID == "" {
		return errors.New("pageId is required")
	}
	if len(updates) == 0 {
		return errors.New("no updates provided")
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermPageEdit); err != nil {
		return err
	}
	existing, err := s.pageRepo.GetByID(ctx, pageID, projectID)
	if err != nil {
		return err
	}
	effectiveType := existing.Type
	if nextType, ok := updates["Type"].(string); ok && nextType != "" {
		effectiveType = nextType
	}
	effectiveSlug := existing.Slug
	if nextSlug, ok := updates["Slug"].(string); ok {
		effectiveSlug = nextSlug
	}
	if err := s.checkRouteCollision(ctx, projectID, pageID, effectiveType, effectiveSlug); err != nil {
		return err
	}
	if effectiveType != models.PageTypeDynamic && existing.ContentTypeId != nil {
		updates["ContentTypeId"] = nil
	}
	return s.pageRepo.UpdateFields(ctx, pageID, updates)
}

func (s *pageService) Delete(ctx context.Context, pageID string) error {
	if pageID == "" {
		return errors.New("pageId is required")
	}
	return s.pageRepo.Delete(ctx, pageID)
}

func (s *pageService) DeleteForUser(ctx context.Context, pageID, projectID, userID string) error {
	if pageID == "" {
		return errors.New("pageId is required")
	}
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}

	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermPageDelete); err != nil {
		return err
	}

	return s.pageRepo.DeleteForUser(ctx, pageID, projectID, userID)
}

func (s *pageService) DeleteInProject(ctx context.Context, pageID, projectID string) error {
	if pageID == "" {
		return errors.New("pageId is required")
	}
	if projectID == "" {
		return errors.New("projectId is required")
	}

	return s.pageRepo.DeleteForUser(ctx, pageID, projectID, "")
}

func (s *pageService) CreateForUser(ctx context.Context, page *models.Page, userID string) (*models.Page, error) {
	if page == nil {
		return nil, errors.New("page cannot be nil")
	}
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, page.ProjectId, userID, authz.PermPageCreate); err != nil {
		return nil, err
	}
	if page.Name == "" {
		return nil, errors.New("page name is required")
	}
	if page.Type == "" {
		return nil, errors.New("page type is required")
	}
	return s.insertPage(ctx, page)
}
