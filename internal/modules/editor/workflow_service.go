package editor

import (
	"context"
	"errors"
	"fmt"

	"my-go-app/internal/models"
)

// EventWorkflowService defines the business contract for UI event workflows.
type EventWorkflowService interface {
	Create(ctx context.Context, workflow *models.EventWorkflow, userID string) (*models.EventWorkflow, error)
	GetByID(ctx context.Context, id string) (*models.EventWorkflow, error)
	ListByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	ListByProjectWithElements(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	ListEnabledByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error)
	ListByName(ctx context.Context, projectID, name string) ([]models.EventWorkflow, error)
	Update(ctx context.Context, id string, workflow *models.EventWorkflow) (*models.EventWorkflow, error)
	SetEnabled(ctx context.Context, id string, enabled bool) error
	Delete(ctx context.Context, id string) error
	DeleteByProject(ctx context.Context, projectID string) error
	CountByProject(ctx context.Context, projectID string) (int64, error)
	ExistsByName(ctx context.Context, projectID, name, excludeID string) (bool, error)
	ListWithFilters(ctx context.Context, projectID, userID string, enabled *bool, searchName string) ([]models.EventWorkflow, error)
}

type eventWorkflowService struct {
	eventWorkflowRepo EventWorkflowRepository
	projectRepo       ElementProjectAccess
}

// NewEventWorkflowService constructs an EventWorkflowService.
func NewEventWorkflowService(
	eventWorkflowRepo EventWorkflowRepository,
	projectRepo ElementProjectAccess,
) EventWorkflowService {
	return &eventWorkflowService{
		eventWorkflowRepo: eventWorkflowRepo,
		projectRepo:       projectRepo,
	}
}

func (s *eventWorkflowService) Create(ctx context.Context, workflow *models.EventWorkflow, userID string) (*models.EventWorkflow, error) {
	if workflow == nil {
		return nil, errors.New("workflow cannot be nil")
	}
	if workflow.ProjectId == "" {
		return nil, errors.New("projectId is required")
	}
	if workflow.Name == "" {
		return nil, errors.New("workflow name is required")
	}

	if err := ensureProjectVisible(ctx, s.projectRepo, workflow.ProjectId, userID); err != nil {
		return nil, fmt.Errorf("failed to verify project: %w", err)
	}

	if workflow.CanvasData == nil {
		workflow.CanvasData = []byte("{}")
	}
	if workflow.Handlers == nil {
		workflow.Handlers = []byte("[]")
	}

	return s.eventWorkflowRepo.Create(ctx, workflow)
}

func (s *eventWorkflowService) GetByID(ctx context.Context, id string) (*models.EventWorkflow, error) {
	if id == "" {
		return nil, errors.New("workflow id is required")
	}
	return s.eventWorkflowRepo.GetByID(ctx, id)
}

func (s *eventWorkflowService) verifyPublicProject(ctx context.Context, projectID string) error {
	project, err := s.projectRepo.GetPublicByID(ctx, projectID)
	if err != nil {
		return fmt.Errorf("failed to verify project: %w", err)
	}
	if project == nil {
		return errors.New("project does not exist")
	}
	return nil
}

func (s *eventWorkflowService) ListByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return nil, err
	}
	return s.eventWorkflowRepo.ListByProject(ctx, projectID)
}

func (s *eventWorkflowService) ListByProjectWithElements(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return nil, err
	}
	return s.eventWorkflowRepo.ListByProjectWithElements(ctx, projectID)
}

func (s *eventWorkflowService) ListEnabledByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return nil, err
	}
	return s.eventWorkflowRepo.ListEnabledByProject(ctx, projectID)
}

func (s *eventWorkflowService) ListByName(ctx context.Context, projectID, name string) ([]models.EventWorkflow, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if name == "" {
		return nil, errors.New("workflow name is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return nil, err
	}
	return s.eventWorkflowRepo.ListByName(ctx, projectID, name)
}

func (s *eventWorkflowService) Update(ctx context.Context, id string, workflow *models.EventWorkflow) (*models.EventWorkflow, error) {
	if id == "" {
		return nil, errors.New("workflow id is required")
	}
	if workflow == nil {
		return nil, errors.New("workflow cannot be nil")
	}
	if workflow.Name == "" {
		return nil, errors.New("workflow name is required")
	}

	existing, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, errors.New("workflow does not exist")
	}

	if workflow.ProjectId != "" && workflow.ProjectId != existing.ProjectId {
		return nil, errors.New("projectId cannot be changed")
	}

	if workflow.Description == nil {
		workflow.Description = existing.Description
	}
	if len(workflow.CanvasData) == 0 {
		workflow.CanvasData = existing.CanvasData
	}
	if len(workflow.Handlers) == 0 {
		workflow.Handlers = existing.Handlers
	}
	if workflow.ProjectId == "" {
		workflow.ProjectId = existing.ProjectId
	}
	if workflow.CreatedAt.IsZero() {
		workflow.CreatedAt = existing.CreatedAt
	}

	return s.eventWorkflowRepo.Update(ctx, id, workflow)
}

func (s *eventWorkflowService) SetEnabled(ctx context.Context, id string, enabled bool) error {
	if id == "" {
		return errors.New("workflow id is required")
	}

	existing, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return errors.New("workflow does not exist")
	}

	return s.eventWorkflowRepo.SetEnabled(ctx, id, enabled)
}

func (s *eventWorkflowService) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("workflow id is required")
	}

	existing, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return errors.New("workflow does not exist")
	}

	return s.eventWorkflowRepo.Delete(ctx, id)
}

func (s *eventWorkflowService) DeleteByProject(ctx context.Context, projectID string) error {
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return err
	}
	return s.eventWorkflowRepo.DeleteByProject(ctx, projectID)
}

func (s *eventWorkflowService) CountByProject(ctx context.Context, projectID string) (int64, error) {
	if projectID == "" {
		return 0, errors.New("projectId is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return 0, err
	}
	return s.eventWorkflowRepo.CountByProject(ctx, projectID)
}

func (s *eventWorkflowService) ExistsByName(ctx context.Context, projectID, name, excludeID string) (bool, error) {
	if projectID == "" {
		return false, errors.New("projectId is required")
	}
	if name == "" {
		return false, errors.New("workflow name is required")
	}
	if err := s.verifyPublicProject(ctx, projectID); err != nil {
		return false, err
	}
	return s.eventWorkflowRepo.ExistsByName(ctx, projectID, name, excludeID)
}

func (s *eventWorkflowService) ListWithFilters(ctx context.Context, projectID, userID string, enabled *bool, searchName string) ([]models.EventWorkflow, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}

	if err := ensureProjectVisible(ctx, s.projectRepo, projectID, userID); err != nil {
		return nil, fmt.Errorf("failed to verify project: %w", err)
	}

	return s.eventWorkflowRepo.ListWithFilters(ctx, projectID, enabled, searchName)
}

// ElementEventWorkflowService defines the business contract for element-to-workflow links.
type ElementEventWorkflowService interface {
	Create(ctx context.Context, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error)
	GetByID(ctx context.Context, id string) (*models.ElementEventWorkflow, error)
	ListAll(ctx context.Context) ([]models.ElementEventWorkflow, error)
	ListByElement(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error)
	ListByWorkflow(ctx context.Context, workflowID string) ([]models.ElementEventWorkflow, error)
	ListByEvent(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error)
	ListByFilters(ctx context.Context, elementID, workflowID, eventName string) ([]models.ElementEventWorkflow, error)
	Update(ctx context.Context, id string, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error)
	Delete(ctx context.Context, id string) error
	DeleteByElement(ctx context.Context, elementID string) error
	DeleteByWorkflow(ctx context.Context, workflowID string) error
	ListByPage(ctx context.Context, pageID string) ([]models.ElementEventWorkflow, error)
	IsLinked(ctx context.Context, elementID, workflowID, eventName string) (bool, error)
}

type elementEventWorkflowService struct {
	elementEventWorkflowRepo ElementEventWorkflowRepository
	elementRepo              ElementRepository
	projectRepo              ElementProjectAccess
	pageRepo                 PageRepository
}

// NewElementEventWorkflowService constructs an ElementEventWorkflowService.
func NewElementEventWorkflowService(
	elementEventWorkflowRepo ElementEventWorkflowRepository,
	elementRepo ElementRepository,
	projectRepo ElementProjectAccess,
	pageRepo PageRepository,
) ElementEventWorkflowService {
	return &elementEventWorkflowService{
		elementEventWorkflowRepo: elementEventWorkflowRepo,
		elementRepo:              elementRepo,
		projectRepo:              projectRepo,
		pageRepo:                 pageRepo,
	}
}

func (s *elementEventWorkflowService) Create(ctx context.Context, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.Create(ctx, eew)
}

func (s *elementEventWorkflowService) GetByID(ctx context.Context, id string) (*models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.GetByID(ctx, id)
}

func (s *elementEventWorkflowService) ListAll(ctx context.Context) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListAll(ctx)
}

func (s *elementEventWorkflowService) ListByElement(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListByElement(ctx, elementID)
}

func (s *elementEventWorkflowService) ListByWorkflow(ctx context.Context, workflowID string) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListByWorkflow(ctx, workflowID)
}

func (s *elementEventWorkflowService) ListByEvent(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListByEvent(ctx, eventName)
}

func (s *elementEventWorkflowService) ListByFilters(ctx context.Context, elementID, workflowID, eventName string) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListByFilters(ctx, elementID, workflowID, eventName)
}

func (s *elementEventWorkflowService) Update(ctx context.Context, id string, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.Update(ctx, id, eew)
}

func (s *elementEventWorkflowService) Delete(ctx context.Context, id string) error {
	return s.elementEventWorkflowRepo.Delete(ctx, id)
}

func (s *elementEventWorkflowService) DeleteByElement(ctx context.Context, elementID string) error {
	return s.elementEventWorkflowRepo.DeleteByElement(ctx, elementID)
}

func (s *elementEventWorkflowService) DeleteByWorkflow(ctx context.Context, workflowID string) error {
	return s.elementEventWorkflowRepo.DeleteByWorkflow(ctx, workflowID)
}

func (s *elementEventWorkflowService) ListByPage(ctx context.Context, pageID string) ([]models.ElementEventWorkflow, error) {
	return s.elementEventWorkflowRepo.ListByPage(ctx, pageID)
}

func (s *elementEventWorkflowService) IsLinked(ctx context.Context, elementID, workflowID, eventName string) (bool, error) {
	return s.elementEventWorkflowRepo.IsLinked(ctx, elementID, workflowID, eventName)
}
