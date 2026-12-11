package editor

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"gorm.io/gorm"
	"roci.dev/fracdex"

	"my-go-app/internal/models"
	"my-go-app/pkg/ids"
	"my-go-app/pkg/utils"
)

// ErrElementNotFound is returned when an element cannot be found.
var ErrElementNotFound = errors.New("element not found")

// ElementRepository defines persistence operations for canvas elements.
type ElementRepository interface {
	List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error)
	Replace(ctx context.Context, projectID string, elements []models.EditorElement) error
	GetByID(ctx context.Context, elementID string) (*models.Element, error)
	ListByPage(ctx context.Context, pageID string) ([]models.Element, error)
	ListByPageIDs(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error)
	ListChildren(ctx context.Context, parentID string) ([]models.Element, error)
	ListRoots(ctx context.Context, projectID string) ([]models.Element, error)
	Create(ctx context.Context, element *models.Element) error
	Update(ctx context.Context, element *models.Element) error
	UpdateEventWorkflows(ctx context.Context, elementID string, workflows []byte) error
	Delete(ctx context.Context, elementID string) error
	DeleteByPage(ctx context.Context, pageID string) error
	DeleteByProject(ctx context.Context, projectID string) error
	CountByProject(ctx context.Context, projectID string) (int64, error)
	GetWithRelations(ctx context.Context, elementID string) (*models.Element, error)
	ListByIDs(ctx context.Context, elementIDs []string) ([]models.Element, error)
}

type gormElementRepository struct {
	db           *gorm.DB
	projectLocks sync.Map
}

// NewElementRepository constructs a GORM-backed ElementRepository.
func NewElementRepository(db *gorm.DB) ElementRepository {
	return &gormElementRepository{db: db}
}

func (r *gormElementRepository) getProjectMutex(projectID string) *sync.Mutex {
	mu, _ := r.projectLocks.LoadOrStore(projectID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func (r *gormElementRepository) List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}

	var elements []models.Element
	query := r.db.WithContext(ctx).
		Where(`"Element"."PageId" IN (SELECT "Id" FROM "Page" WHERE "ProjectId" = ? AND "DeletedAt" IS NULL)`, projectID)

	if len(pageID) > 0 && pageID[0] != "" {
		query = query.Where(`"Element"."PageId" = ?`, pageID[0])
	}

	if err := query.Order(`"Element"."Order"`).Find(&elements).Error; err != nil {
		return nil, fmt.Errorf("failed to get elements: %w", err)
	}
	if len(elements) == 0 {
		return []models.EditorElement{}, nil
	}

	editorElements := make([]models.EditorElement, len(elements))
	for i, elem := range elements {
		elemCopy := elem
		editorElements[i] = &elemCopy
	}

	return utils.BuildElementTree(editorElements), nil
}

func (r *gormElementRepository) GetByID(ctx context.Context, elementID string) (*models.Element, error) {
	if elementID == "" {
		return nil, errors.New("elementID is required")
	}

	element, err := gorm.G[models.Element](r.db).
		Preload("Page", nil).
		Where(`"Id" = ?`, elementID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrElementNotFound
		}
		return nil, fmt.Errorf("failed to get element by ID: %w", err)
	}

	return &element, nil
}

func (r *gormElementRepository) GetWithRelations(ctx context.Context, elementID string) (*models.Element, error) {
	if elementID == "" {
		return nil, errors.New("elementID is required")
	}

	element, err := gorm.G[models.Element](r.db).
		Preload("Page", nil).
		Preload("Parent", nil).
		Where(`"Id" = ?`, elementID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrElementNotFound
		}
		return nil, fmt.Errorf("failed to get element with relations: %w", err)
	}

	return &element, nil
}

func (r *gormElementRepository) ListByPage(ctx context.Context, pageID string) ([]models.Element, error) {
	if pageID == "" {
		return nil, errors.New("pageID is required")
	}

	elements, err := gorm.G[models.Element](r.db).
		Where(`"PageId" = ?`, pageID).
		Order(`"Order"`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get elements by page ID: %w", err)
	}

	return elements, nil
}

func (r *gormElementRepository) ListByPageIDs(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	if len(pageIDs) == 0 {
		return nil, errors.New("pageIDs is required")
	}

	elements, err := gorm.G[models.Element](r.db).
		Where(`"PageId" IN (SELECT "Id" FROM "Page" WHERE "ProjectId" = ? AND "Id" IN ? AND "DeletedAt" IS NULL)`, projectID, pageIDs).
		Order(`"Order"`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get elements by page IDs: %w", err)
	}
	if len(elements) == 0 {
		return []models.EditorElement{}, nil
	}

	editorElements := make([]models.EditorElement, len(elements))
	for i, elem := range elements {
		elemCopy := elem
		editorElements[i] = &elemCopy
	}

	return utils.BuildElementTree(editorElements), nil
}

func (r *gormElementRepository) ListChildren(ctx context.Context, parentID string) ([]models.Element, error) {
	if parentID == "" {
		return nil, errors.New("parentID is required")
	}

	elements, err := gorm.G[models.Element](r.db).
		Where(`"ParentId" = ?`, parentID).
		Order(`"Order"`).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get child elements: %w", err)
	}

	return elements, nil
}

func (r *gormElementRepository) ListRoots(ctx context.Context, projectID string) ([]models.Element, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}

	var elements []models.Element
	err := r.db.WithContext(ctx).
		Where(`"Element"."PageId" IN (SELECT "Id" FROM "Page" WHERE "ProjectId" = ?) AND "Element"."ParentId" IS NULL`, projectID).
		Order(`"Element"."Order"`).
		Find(&elements).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get root elements: %w", err)
	}

	return elements, nil
}

func (r *gormElementRepository) ListByIDs(ctx context.Context, elementIDs []string) ([]models.Element, error) {
	if len(elementIDs) == 0 {
		return []models.Element{}, nil
	}

	elements, err := gorm.G[models.Element](r.db).
		Where(`"Id" IN ?`, elementIDs).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get elements by IDs: %w", err)
	}

	return elements, nil
}

func (r *gormElementRepository) Create(ctx context.Context, element *models.Element) error {
	if element == nil {
		return errors.New("element cannot be nil")
	}
	if element.Id == "" {
		id, err := ids.NewV7()
		if err != nil {
			return err
		}
		element.Id = id
	}
	if element.Type == "" {
		return errors.New("type is required")
	}

	if err := gorm.G[models.Element](r.db).Create(ctx, element); err != nil {
		return fmt.Errorf("failed to create element: %w", err)
	}

	return nil
}

func (r *gormElementRepository) Update(ctx context.Context, element *models.Element) error {
	if element == nil {
		return errors.New("element cannot be nil")
	}
	if element.Id == "" {
		return errors.New("element ID is required")
	}

	result := r.db.WithContext(ctx).
		Model(&models.Element{}).
		Where(`"Id" = ?`, element.Id).
		Updates(element)
	if result.Error != nil {
		return fmt.Errorf("failed to update element: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrElementNotFound
	}

	return nil
}

func (r *gormElementRepository) UpdateEventWorkflows(ctx context.Context, elementID string, workflows []byte) error {
	if elementID == "" {
		return errors.New("elementID is required")
	}

	rows, err := gorm.G[models.Element](r.db).
		Where(`"Id" = ?`, elementID).
		Update(ctx, `"EventWorkflows"`, workflows)
	if err != nil {
		return fmt.Errorf("failed to update event workflows: %w", err)
	}
	if rows == 0 {
		return ErrElementNotFound
	}

	return nil
}

func (r *gormElementRepository) Delete(ctx context.Context, elementID string) error {
	if elementID == "" {
		return errors.New("elementID is required")
	}

	rowsAffected, err := gorm.G[models.Element](r.db).
		Where(`"Id" = ?`, elementID).
		Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete element: %w", err)
	}
	if rowsAffected == 0 {
		return ErrElementNotFound
	}

	return nil
}

func (r *gormElementRepository) DeleteByPage(ctx context.Context, pageID string) error {
	if pageID == "" {
		return errors.New("pageID is required")
	}

	if _, err := gorm.G[models.Element](r.db).Where(`"PageId" = ?`, pageID).Delete(ctx); err != nil {
		return fmt.Errorf("failed to delete elements by page ID: %w", err)
	}

	return nil
}

func (r *gormElementRepository) DeleteByProject(ctx context.Context, projectID string) error {
	if projectID == "" {
		return errors.New("projectID is required")
	}

	result := r.db.WithContext(ctx).
		Joins("Page").
		Where(`"Page"."ProjectId" = ?`, projectID).
		Delete(&models.Element{})
	if result.Error != nil {
		return fmt.Errorf("failed to delete elements: %w", result.Error)
	}

	return nil
}

func (r *gormElementRepository) CountByProject(ctx context.Context, projectID string) (int64, error) {
	if projectID == "" {
		return 0, errors.New("projectID is required")
	}

	var count int64
	err := r.db.WithContext(ctx).
		Model(&models.Element{}).
		Joins("Page").
		Where(`"Page"."ProjectId" = ?`, projectID).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("failed to count elements: %w", err)
	}

	return count, nil
}

func (r *gormElementRepository) Replace(ctx context.Context, projectID string, elements []models.EditorElement) error {
	if projectID == "" {
		return errors.New("projectID is required")
	}

	mu := r.getProjectMutex(projectID)
	mu.Lock()
	defer mu.Unlock()

	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := gorm.G[models.Element](tx).
			Where(`"PageId" IN (SELECT "Id" FROM "Page" WHERE "ProjectId" = ?)`, projectID).
			Delete(ctx)
		if err != nil {
			return fmt.Errorf("failed to delete existing elements: %w", err)
		}

		return r.createElementsAndSettings(ctx, tx, elements, projectID)
	})
}

func (r *gormElementRepository) createElementsAndSettings(ctx context.Context, tx *gorm.DB, elements []models.EditorElement, projectID string) error {
	flatElements, err := r.flattenElementsForInsert(ctx, tx, elements, projectID)
	if err != nil {
		return err
	}

	if len(flatElements) > 0 {
		if err := gorm.G[models.Element](tx).Omit("EventWorkflows").CreateInBatches(ctx, &flatElements, defaultBatchSize); err != nil {
			return fmt.Errorf("failed to create elements: %w", err)
		}
	}

	return nil
}

func (r *gormElementRepository) flattenElementsForInsert(_ context.Context, _ *gorm.DB, rootElements []models.EditorElement, _ string) ([]models.Element, error) {
	flattened, err := flattenEditorElementTree(rootElements)
	if err != nil {
		return nil, err
	}
	if err := assignSiblingOrderKeys(flattened); err != nil {
		return nil, err
	}
	return flattened, nil
}

type elementQueueItem struct {
	element  models.EditorElement
	parentID *string
}

func flattenEditorElementTree(rootElements []models.EditorElement) ([]models.Element, error) {
	queue := initElementQueue(rootElements)
	flattened := make([]models.Element, 0, 256)
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		base, err := buildFlattenedElement(item)
		if err != nil {
			return nil, err
		}
		if base == nil {
			continue
		}
		flattened = append(flattened, *base)
		children, err := collectChildQueueItems(item.element, base.Id)
		if err != nil {
			return nil, err
		}
		queue = append(queue, children...)
	}
	return flattened, nil
}

func initElementQueue(rootElements []models.EditorElement) []elementQueueItem {
	queue := make([]elementQueueItem, 0, len(rootElements))
	for _, e := range rootElements {
		if e != nil {
			queue = append(queue, elementQueueItem{element: e})
		}
	}
	return queue
}

func buildFlattenedElement(item elementQueueItem) (*models.Element, error) {
	if item.element == nil {
		return nil, nil
	}
	base := item.element.GetElement()
	if base == nil {
		return nil, nil
	}
	if base.Id == "" {
		id, err := ids.NewV7()
		if err != nil {
			return nil, err
		}
		base.Id = id
	}
	if base.ParentId != nil && *base.ParentId == "" {
		base.ParentId = nil
	}
	if item.parentID != nil {
		base.ParentId = item.parentID
	}
	return base, nil
}

func collectChildQueueItems(parent models.EditorElement, parentID string) ([]elementQueueItem, error) {
	children := utils.EditorElementChildren(parent)
	out := make([]elementQueueItem, 0, len(children))
	for _, child := range children {
		childEditor, err := utils.ConvertToEditorElement(child)
		if err != nil {
			return nil, fmt.Errorf("failed to convert child element: %w", err)
		}
		pid := parentID
		out = append(out, elementQueueItem{element: childEditor, parentID: &pid})
	}
	return out, nil
}

func assignSiblingOrderKeys(flattened []models.Element) error {
	type siblingGroup struct{ pageID, parentID string }
	groups := make(map[siblingGroup][]int)
	for i := range flattened {
		elem := &flattened[i]
		var group siblingGroup
		if elem.PageId != nil {
			group.pageID = *elem.PageId
		}
		if elem.ParentId != nil {
			group.parentID = *elem.ParentId
		}
		groups[group] = append(groups[group], i)
	}

	for _, indices := range groups {
		if hasValidOrderKeys(flattened, indices) {
			continue
		}
		keys, err := fracdex.NKeysBetween("", "", uint(len(indices)))
		if err != nil {
			return fmt.Errorf("failed to assign element order keys: %w", err)
		}
		for position, index := range indices {
			flattened[index].OrderKey = &keys[position]
		}
	}
	return nil
}

func hasValidOrderKeys(flattened []models.Element, indices []int) bool {
	valid := true
	previous := ""
	for position, index := range indices {
		elem := &flattened[index]
		elem.Order = position + 1
		if !isValidSiblingOrderKey(elem, previous) {
			valid = false
			continue
		}
		previous = *elem.OrderKey
	}
	return valid
}

func isValidSiblingOrderKey(elem *models.Element, previous string) bool {
	if elem.OrderKey == nil || *elem.OrderKey == "" {
		return false
	}
	if previous != "" && *elem.OrderKey <= previous {
		return false
	}
	_, err := fracdex.KeyBetween(*elem.OrderKey, "")
	return err == nil
}
