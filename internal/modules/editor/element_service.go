package editor

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
	"my-go-app/proto"
)

// ElementQueryService defines read operations for canvas element trees.
type ElementQueryService interface {
	List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error)
	ListByPage(ctx context.Context, pageID string) ([]models.Element, error)
	ListByPageIDs(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error)
	ListByIDs(ctx context.Context, elementIDs []string) ([]models.Element, error)
}

type elementQueryService struct {
	elementRepo ElementRepository
}

// NewElementQueryService constructs an ElementQueryService.
func NewElementQueryService(elementRepo ElementRepository) ElementQueryService {
	return &elementQueryService{elementRepo: elementRepo}
}

func (s *elementQueryService) List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error) {
	return s.elementRepo.List(ctx, projectID, pageID...)
}

func (s *elementQueryService) ListByPage(ctx context.Context, pageID string) ([]models.Element, error) {
	return s.elementRepo.ListByPage(ctx, pageID)
}

func (s *elementQueryService) ListByPageIDs(ctx context.Context, projectID string, pageIDs []string) ([]models.EditorElement, error) {
	return s.elementRepo.ListByPageIDs(ctx, projectID, pageIDs)
}

func (s *elementQueryService) ListByIDs(ctx context.Context, elementIDs []string) ([]models.Element, error) {
	return s.elementRepo.ListByIDs(ctx, elementIDs)
}

// ElementService implements the gRPC ElementServiceServer and realtime element-workflow helpers.
type ElementService struct {
	proto.UnimplementedElementServiceServer
	snapshotRepo             SnapshotRepository
	elementRepo              ElementRepository
	eventWorkflowRepo        EventWorkflowRepository
	elementEventWorkflowRepo ElementEventWorkflowRepository
}

// NewElementService constructs an ElementService.
func NewElementService(
	snapshotRepo SnapshotRepository,
	elementRepo ElementRepository,
	eventWorkflowRepo EventWorkflowRepository,
	elementEventWorkflowRepo ElementEventWorkflowRepository,
) *ElementService {
	return &ElementService{
		snapshotRepo:             snapshotRepo,
		elementRepo:              elementRepo,
		eventWorkflowRepo:        eventWorkflowRepo,
		elementEventWorkflowRepo: elementEventWorkflowRepo,
	}
}

func (s *ElementService) SaveSnapshot(ctx context.Context, req *proto.SaveSnapshotRequest) (*proto.SaveSnapshotResponse, error) {
	var rawElements []any
	if err := json.Unmarshal([]byte(req.Elements), &rawElements); err != nil {
		log.Printf("Error parsing elements JSON: %v", err)
		return nil, err
	}

	elements, err := s.convertRawElementsToEditorElements(rawElements)
	if err != nil {
		log.Printf("Error converting elements: %v", err)
		return nil, err
	}

	elementsJSON, err := json.Marshal(elements)
	if err != nil {
		log.Printf("Error marshaling elements: %v", err)
		return nil, err
	}

	if req.PageId == "" {
		return nil, errors.New("pageId is required")
	}
	if req.ProjectId == "" {
		return nil, errors.New("projectId is required")
	}

	projectID := req.ProjectId
	log.Printf("SaveSnapshot: pageId=%s, projectId=%s, timestamp=%d, elements count=%d", req.PageId, projectID, req.Timestamp, len(elements))

	snapshot := models.Snapshot{
		Id:        req.Id,
		ProjectId: projectID,
		Name:      req.Name,
		Type:      req.Type,
		Elements:  elementsJSON,
		Timestamp: req.Timestamp,
	}

	if err := s.snapshotRepo.Save(ctx, projectID, &snapshot); err != nil {
		log.Printf("Error saving snapshot: %v", err)
		return nil, err
	}

	if err := s.elementRepo.Replace(ctx, projectID, elements); err != nil {
		log.Printf("Error replacing elements: %v", err)
		return nil, err
	}

	return &proto.SaveSnapshotResponse{Message: "Snapshot saved successfully"}, nil
}

func (s *ElementService) List(ctx context.Context, elementID string) ([]models.ElementEventWorkflow, error) {
	if s.elementEventWorkflowRepo == nil {
		log.Printf("Warning: ElementEventWorkflowRepository not initialized")
		return []models.ElementEventWorkflow{}, nil
	}

	workflows, err := s.elementEventWorkflowRepo.ListByElement(ctx, elementID)
	if err != nil {
		log.Printf("Error retrieving event workflows for element %s: %v", elementID, err)
		return nil, err
	}

	return workflows, nil
}

func (s *ElementService) LinkElementToWorkflow(ctx context.Context, elementID, workflowID, eventName string) (*models.ElementEventWorkflow, error) {
	if s.elementEventWorkflowRepo == nil {
		log.Printf("Error: ElementEventWorkflowRepository not initialized")
		return nil, errors.New("element event workflow repository not initialized")
	}

	eew := &models.ElementEventWorkflow{
		ElementId:  elementID,
		WorkflowId: workflowID,
		EventName:  eventName,
	}

	created, err := s.elementEventWorkflowRepo.Create(ctx, eew)
	if err != nil {
		log.Printf("Error linking element %s to workflow %s: %v", elementID, workflowID, err)
		return nil, err
	}

	return created, nil
}

func (s *ElementService) UnlinkElementFromWorkflow(ctx context.Context, elementID, workflowID, eventName string) error {
	if s.elementEventWorkflowRepo == nil {
		log.Printf("Error: ElementEventWorkflowRepository not initialized")
		return errors.New("element event workflow repository not initialized")
	}

	if elementID == "" || workflowID == "" || eventName == "" {
		return errors.New("element, workflow and event are required")
	}
	links, err := s.elementEventWorkflowRepo.ListByFilters(ctx, elementID, workflowID, eventName)
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return errors.New("workflow not linked to element")
	}
	for _, link := range links {
		if err := s.elementEventWorkflowRepo.Delete(ctx, link.Id); err != nil {
			return err
		}
	}

	return nil
}

func (s *ElementService) GetProjectWorkflows(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	if s.eventWorkflowRepo == nil {
		log.Printf("Warning: EventWorkflowRepository not initialized")
		return []models.EventWorkflow{}, nil
	}

	workflows, err := s.eventWorkflowRepo.ListByProject(ctx, projectID)
	if err != nil {
		log.Printf("Error retrieving workflows for project %s: %v", projectID, err)
		return nil, err
	}

	return workflows, nil
}

func (s *ElementService) GetEnabledWorkflows(ctx context.Context, projectID string) ([]models.EventWorkflow, error) {
	if s.eventWorkflowRepo == nil {
		log.Printf("Warning: EventWorkflowRepository not initialized")
		return []models.EventWorkflow{}, nil
	}

	workflows, err := s.eventWorkflowRepo.ListEnabledByProject(ctx, projectID)
	if err != nil {
		log.Printf("Error retrieving enabled workflows for project %s: %v", projectID, err)
		return nil, err
	}

	return workflows, nil
}

func (s *ElementService) GetWorkflowsByEvent(ctx context.Context, eventName string) ([]models.ElementEventWorkflow, error) {
	if s.elementEventWorkflowRepo == nil {
		log.Printf("Warning: ElementEventWorkflowRepository not initialized")
		return []models.ElementEventWorkflow{}, nil
	}

	workflows, err := s.elementEventWorkflowRepo.ListByEvent(ctx, eventName)
	if err != nil {
		log.Printf("Error retrieving workflows for event %s: %v", eventName, err)
		return nil, err
	}

	return workflows, nil
}

func (s *ElementService) convertRawElementsToEditorElements(rawElements []any) ([]models.EditorElement, error) {
	elements := make([]models.EditorElement, len(rawElements))
	for i, e := range rawElements {
		ee, err := utils.ConvertToEditorElement(e)
		if err != nil {
			return nil, err
		}
		elements[i] = ee
	}
	return elements, nil
}

func (s *ElementService) GetPageElements(ctx context.Context, req *proto.PageElementsRequest) (*proto.PageElementsResponse, error) {
	if req.PageId == "" {
		return nil, errors.New("pageId is required")
	}
	if req.ProjectId == "" {
		return nil, errors.New("projectId is required")
	}

	log.Printf("GetPageElements called for pageId=%s, projectId=%s", req.PageId, req.ProjectId)

	elements, err := s.elementRepo.ListByPage(ctx, req.PageId)
	if err != nil {
		log.Printf("Error retrieving elements for page %s: %v", req.PageId, err)
		return nil, err
	}

	editorElements := make([]models.EditorElement, len(elements))
	for i, elem := range elements {
		elemCopy := elem
		editorElements[i] = &elemCopy
	}

	log.Printf("Building element tree for %d elements", len(editorElements))
	editorElements = utils.BuildElementTree(editorElements)
	log.Printf("Element tree built, root elements: %d", len(editorElements))

	protoElements := s.convertEditorElementsToProto(editorElements)
	log.Printf("Returning %d elements for pageId=%s, projectId=%s", len(protoElements), req.PageId, req.ProjectId)

	return &proto.PageElementsResponse{Elements: protoElements}, nil
}

func (s *ElementService) convertEditorElementsToProto(elements []models.EditorElement) []*proto.Element {
	protoElements := make([]*proto.Element, 0, len(elements))
	for _, editorElem := range elements {
		if protoElem := s.convertSingleEditorElementToProto(editorElem); protoElem != nil {
			protoElements = append(protoElements, protoElem)
		}
	}
	return protoElements
}

func (s *ElementService) convertSingleEditorElementToProto(editorElem models.EditorElement) *proto.Element {
	if editorElem == nil {
		return nil
	}
	elem := editorElem.GetElement()
	if elem == nil {
		return nil
	}
	protoElem := &proto.Element{
		Id:             elem.Id,
		Type:           elem.Type,
		Content:        elem.Content,
		Name:           elem.Name,
		Styles:         string(elem.Styles),
		TailwindStyles: elem.TailwindStyles,
		Src:            elem.Src,
		Href:           elem.Href,
		ParentId:       elem.ParentId,
		PageId:         elem.PageId,
		EventWorkflows: utils.MarshalEventWorkflows(elem.EventWorkflows),
		Order:          int32(elem.Order),
	}
	if elem.Settings != nil {
		settingsStr := string(*elem.Settings)
		protoElem.Settings = &settingsStr
	}
	children := utils.EditorElementChildren(editorElem)
	if len(children) > 0 {
		protoElem.Elements = s.convertChildSliceToProto(children)
	}
	return protoElem
}

func (s *ElementService) convertChildSliceToProto(children []any) []*proto.Element {
	childElements := make([]models.EditorElement, 0, len(children))
	for _, child := range children {
		if childElem, err := utils.ConvertToEditorElement(child); err == nil {
			childElements = append(childElements, childElem)
		}
	}
	return s.convertEditorElementsToProto(childElements)
}
