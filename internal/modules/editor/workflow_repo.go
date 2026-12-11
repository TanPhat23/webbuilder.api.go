package editor

import (
	"context"
	"errors"

	"github.com/lucsky/cuid"
	"gorm.io/gorm"

	"my-go-app/internal/models"
)

// EventWorkflowRepository defines persistence operations for UI event workflows.
type EventWorkflowRepository interface {
	Create(ctx context.Context, workflow *models.EventWorkflow) (*models.EventWorkflow, error)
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
	ExistsByName(ctx context.Context, projectID, name string, excludeID string) (bool, error)
	ListWithFilters(ctx context.Context, projectID string, enabled *bool, searchName string) ([]models.EventWorkflow, error)
}

type gormEventWorkflowRepository struct {
	db *gorm.DB
}

// NewEventWorkflowRepository constructs a GORM-backed EventWorkflowRepository.
func NewEventWorkflowRepository(db *gorm.DB) EventWorkflowRepository {
	return &gormEventWorkflowRepository{db: db}
}

func (r *gormEventWorkflowRepository) Create(ctx context.Context, workflow *models.EventWorkflow) (*models.EventWorkflow, error) {
	if workflow.Id == "" {
		workflow.Id = cuid.New()
	}
	if err := gorm.G[models.EventWorkflow](r.db).Create(ctx, workflow); err != nil {
		return nil, err
	}
	return workflow, nil
}

func (r *gormEventWorkflowRepository) GetByID(ctx context.Context, id string) (*models.EventWorkflow, error) {
	workflow, err := gorm.G[models.EventWorkflow](r.db).
		Preload("Project", nil).
		Preload("ElementEventWorkflows", nil).
		Where(`"Id" = ?`, id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &workflow, nil
}

func (r *gormEventWorkflowRepository) ListByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	workflows, err := gorm.G[models.EventWorkflow](r.db).
		Preload("ElementEventWorkflows", nil).
		Where(`"ProjectId" = ?`, projectID).
		Find(ctx)
	if err != nil {
		return nil, err
	}
	return workflows, nil
}

func (r *gormEventWorkflowRepository) ListByProjectWithElements(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	workflows, err := gorm.G[models.EventWorkflow](r.db).
		Preload("ElementEventWorkflows", nil).
		Preload("ElementEventWorkflows.Element", nil).
		Where(`"ProjectId" = ?`, projectID).
		Find(ctx)
	if err != nil {
		return nil, err
	}
	return workflows, nil
}

func (r *gormEventWorkflowRepository) ListEnabledByProject(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	workflows, err := gorm.G[models.EventWorkflow](r.db).
		Preload("ElementEventWorkflows", nil).
		Where(`"ProjectId" = ? AND "Enabled" = ?`, projectID, true).
		Find(ctx)
	if err != nil {
		return nil, err
	}
	return workflows, nil
}

func (r *gormEventWorkflowRepository) ListByName(ctx context.Context, projectID, name string) ([]models.EventWorkflow, error) {
	workflows, err := gorm.G[models.EventWorkflow](r.db).
		Preload("ElementEventWorkflows", nil).
		Where(`"ProjectId" = ? AND "Name" ILIKE ?`, projectID, "%"+name+"%").
		Find(ctx)
	if err != nil {
		return nil, err
	}
	return workflows, nil
}

func (r *gormEventWorkflowRepository) Update(ctx context.Context, id string, workflow *models.EventWorkflow) (*models.EventWorkflow, error) {
	updates := map[string]any{
		"Name":        workflow.Name,
		"Description": workflow.Description,
		"Enabled":     workflow.Enabled,
	}
	if len(workflow.CanvasData) > 0 {
		updates["CanvasData"] = workflow.CanvasData
	}
	if len(workflow.Handlers) > 0 {
		updates["Handlers"] = workflow.Handlers
	}

	if err := r.db.WithContext(ctx).
		Model(&models.EventWorkflow{Id: id}).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	return r.GetByID(ctx, id)
}

func (r *gormEventWorkflowRepository) SetEnabled(ctx context.Context, id string, enabled bool) error {
	_, err := gorm.G[models.EventWorkflow](r.db).
		Where(`"Id" = ?`, id).
		Update(ctx, "Enabled", enabled)
	return err
}

func (r *gormEventWorkflowRepository) Delete(ctx context.Context, id string) error {
	_, err := gorm.G[models.EventWorkflow](r.db).Where(`"Id" = ?`, id).Delete(ctx)
	return err
}

func (r *gormEventWorkflowRepository) DeleteByProject(ctx context.Context, projectID string) error {
	_, err := gorm.G[models.EventWorkflow](r.db).Where(`"ProjectId" = ?`, projectID).Delete(ctx)
	return err
}

func (r *gormEventWorkflowRepository) CountByProject(ctx context.Context, projectID string) (int64, error) {
	return gorm.G[models.EventWorkflow](r.db).
		Where(`"ProjectId" = ?`, projectID).
		Count(ctx, "*")
}

func (r *gormEventWorkflowRepository) ExistsByName(ctx context.Context, projectID, name string, excludeID string) (bool, error) {
	query := gorm.G[models.EventWorkflow](r.db).
		Where(`"ProjectId" = ? AND "Name" = ?`, projectID, name)
	if excludeID != "" {
		query = query.Where(`"Id" != ?`, excludeID)
	}
	count, err := query.Count(ctx, "*")
	return count > 0, err
}

func (r *gormEventWorkflowRepository) ListWithFilters(ctx context.Context, projectID string, enabled *bool, searchName string) ([]models.EventWorkflow, error) {
	query := gorm.G[models.EventWorkflow](r.db).Where("1 = 1")
	if projectID != "" {
		query = query.Where(`"ProjectId" = ?`, projectID)
	}
	if enabled != nil {
		query = query.Where(`"Enabled" = ?`, *enabled)
	}
	if searchName != "" {
		query = query.Where(`"Name" ILIKE ?`, "%"+searchName+"%")
	}

	workflows, err := query.
		Preload("ElementEventWorkflows", nil).
		Find(ctx)
	if err != nil {
		return nil, err
	}
	return workflows, nil
}

// ElementEventWorkflowRepository defines persistence operations for element-to-workflow links.
type ElementEventWorkflowRepository interface {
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

type gormElementEventWorkflowRepository struct {
	db *gorm.DB
}

// NewElementEventWorkflowRepository constructs a GORM-backed ElementEventWorkflowRepository.
func NewElementEventWorkflowRepository(db *gorm.DB) ElementEventWorkflowRepository {
	return &gormElementEventWorkflowRepository{db: db}
}

func (r *gormElementEventWorkflowRepository) Create(ctx context.Context, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	if eew.Id == "" {
		eew.Id = cuid.New()
	}
	if err := gorm.G[models.ElementEventWorkflow](r.db).Create(ctx, eew); err != nil {
		return nil, err
	}
	return eew, nil
}

func (r *gormElementEventWorkflowRepository) GetByID(ctx context.Context, id string) (*models.ElementEventWorkflow, error) {
	eew, err := gorm.G[models.ElementEventWorkflow](r.db).
		Preload("Element", nil).
		Preload("Workflow", nil).
		Where(`"Id" = ?`, id).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &eew, nil
}

func (r *gormElementEventWorkflowRepository) ListAll(ctx context.Context) ([]models.ElementEventWorkflow, error) {
	return gorm.G[models.ElementEventWorkflow](r.db).
		Preload("Element", nil).
		Preload("Workflow", nil).
		Find(ctx)
}

func (r *gormElementEventWorkflowRepository) ListByElement(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error) {
	return gorm.G[models.ElementEventWorkflow](r.db).
		Preload("Workflow", nil).
		Where(`"ElementId" = ?`, elementID).
		Find(ctx)
}

func (r *gormElementEventWorkflowRepository) ListByWorkflow(ctx context.Context, workflowID string) ([]models.ElementEventWorkflow, error) {
	return gorm.G[models.ElementEventWorkflow](r.db).
		Preload("Element", nil).
		Where(`"WorkflowId" = ?`, workflowID).
		Find(ctx)
}

func (r *gormElementEventWorkflowRepository) ListByEvent(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error) {
	return gorm.G[models.ElementEventWorkflow](r.db).
		Preload("Element", nil).
		Preload("Workflow", nil).
		Where(`"EventName" = ?`, eventName).
		Find(ctx)
}

func (r *gormElementEventWorkflowRepository) ListByFilters(ctx context.Context, elementID, workflowID, eventName string) ([]models.ElementEventWorkflow, error) {
	query := gorm.G[models.ElementEventWorkflow](r.db).Where("1 = 1")
	if elementID != "" {
		query = query.Where(`"ElementId" = ?`, elementID)
	}
	if workflowID != "" {
		query = query.Where(`"WorkflowId" = ?`, workflowID)
	}
	if eventName != "" {
		query = query.Where(`"EventName" = ?`, eventName)
	}

	return query.
		Preload("Element", nil).
		Preload("Workflow", nil).
		Find(ctx)
}

func (r *gormElementEventWorkflowRepository) Update(ctx context.Context, id string, eew *models.ElementEventWorkflow) (*models.ElementEventWorkflow, error) {
	err := r.db.WithContext(ctx).
		Model(&models.ElementEventWorkflow{}).
		Where(`"Id" = ?`, id).
		Updates(eew).Error
	if err != nil {
		return nil, err
	}

	return r.GetByID(ctx, id)
}

func (r *gormElementEventWorkflowRepository) Delete(ctx context.Context, id string) error {
	_, err := gorm.G[models.ElementEventWorkflow](r.db).Where(`"Id" = ?`, id).Delete(ctx)
	return err
}

func (r *gormElementEventWorkflowRepository) DeleteByElement(ctx context.Context, elementID string) error {
	_, err := gorm.G[models.ElementEventWorkflow](r.db).Where(`"ElementId" = ?`, elementID).Delete(ctx)
	return err
}

func (r *gormElementEventWorkflowRepository) DeleteByWorkflow(ctx context.Context, workflowID string) error {
	_, err := gorm.G[models.ElementEventWorkflow](r.db).Where(`"WorkflowId" = ?`, workflowID).Delete(ctx)
	return err
}

func (r *gormElementEventWorkflowRepository) ListByPage(ctx context.Context, pageID string) ([]models.ElementEventWorkflow, error) {
	var eews []models.ElementEventWorkflow
	err := r.db.WithContext(ctx).
		Preload("Workflow").
		Joins(`JOIN "Element" ON "Element"."Id" = "ElementEventWorkflow"."ElementId"`).
		Where(`"Element"."PageId" = ?`, pageID).
		Find(&eews).Error
	if err != nil {
		return nil, err
	}
	return eews, nil
}

func (r *gormElementEventWorkflowRepository) IsLinked(ctx context.Context, elementID, workflowID, eventName string) (bool, error) {
	count, err := gorm.G[models.ElementEventWorkflow](r.db).
		Where(`"ElementId" = ? AND "WorkflowId" = ? AND "EventName" = ?`, elementID, workflowID, eventName).
		Count(ctx, "*")
	return count > 0, err
}
