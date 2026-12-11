package cms

import (
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
)

// Deps configures the cms module. DB may be nil in route-wiring tests;
// HTTP routes still mount and answer 503.
type Deps struct {
	DB                 *gorm.DB
	ContentTypes       ContentTypeRepository
	ContentFields      ContentFieldRepository
	ContentItems       ContentItemRepository
	ContentFieldValues ContentFieldValueRepository
	Projects           ProjectGetter
	Bus                *events.Bus
	Emitter            ItemEventEmitter
}

// Module owns CMS v2 content types, fields, items, and public collection endpoints.
type Module struct {
	contentTypeRepo       ContentTypeRepository
	contentFieldRepo      ContentFieldRepository
	contentItemRepo       ContentItemRepository
	contentFieldValueRepo ContentFieldValueRepository

	contentTypeSvc      *ContentTypeService
	contentFieldSvc     *ContentFieldService
	contentItemSvc      *ContentItemService
	publicCollectionSvc *PublicCollectionService

	contentTypeHandler      *ContentTypeHandler
	contentFieldHandler     *ContentFieldHandler
	contentItemHandler      *ContentItemHandler
	publicCollectionHandler *PublicCollectionHandler
	schemaHandler           *PublicCollectionSchemaHandler
}

// New constructs the cms Module.
func New(deps Deps) *Module {
	if r, ok := deps.ContentTypes.(*GormContentTypeRepository); ok && r == nil {
		deps.ContentTypes = nil
	}
	if r, ok := deps.ContentFields.(*GormContentFieldRepository); ok && r == nil {
		deps.ContentFields = nil
	}
	if r, ok := deps.ContentItems.(*GormContentItemRepository); ok && r == nil {
		deps.ContentItems = nil
	}
	if r, ok := deps.ContentFieldValues.(*GormContentFieldValueRepository); ok && r == nil {
		deps.ContentFieldValues = nil
	}

	ctRepo := deps.ContentTypes
	if ctRepo == nil && deps.DB != nil {
		ctRepo = NewContentTypeRepository(deps.DB)
	}
	cfRepo := deps.ContentFields
	if cfRepo == nil && deps.DB != nil {
		cfRepo = NewContentFieldRepository(deps.DB)
	}
	ciRepo := deps.ContentItems
	if ciRepo == nil && deps.DB != nil {
		ciRepo = NewContentItemRepository(deps.DB)
	}
	cfvRepo := deps.ContentFieldValues
	if cfvRepo == nil && deps.DB != nil {
		cfvRepo = NewContentFieldValueRepository(deps.DB)
	}

	var ctSvc *ContentTypeService
	var ctHandlerSvc ContentTypeServiceInterface
	if ctRepo != nil {
		ctSvc = NewContentTypeService(ctRepo).WithProjectRepo(deps.Projects)
		ctHandlerSvc = ctSvc
	}

	var cfSvc *ContentFieldService
	var cfHandlerSvc ContentFieldServiceInterface
	if cfRepo != nil {
		cfSvc = NewContentFieldService(cfRepo).WithAuth(ctRepo, deps.Projects)
		cfHandlerSvc = cfSvc
	}

	var ciSvc *ContentItemService
	var ciHandlerSvc ContentItemServiceInterface
	if ciRepo != nil {
		ciSvc = NewContentItemService(ciRepo).
			WithAuth(ctRepo, deps.Projects).
			WithBus(deps.Bus).
			WithEventEmitter(deps.Emitter)
		ciHandlerSvc = ciSvc
	}

	var pubSvc *PublicCollectionService
	if ctRepo != nil && ciRepo != nil {
		pubSvc = NewPublicCollectionService(ctRepo, ciRepo).
			WithBus(deps.Bus).
			WithEventEmitter(deps.Emitter)
	}

	return &Module{
		contentTypeRepo:         ctRepo,
		contentFieldRepo:        cfRepo,
		contentItemRepo:         ciRepo,
		contentFieldValueRepo:   cfvRepo,
		contentTypeSvc:          ctSvc,
		contentFieldSvc:         cfSvc,
		contentItemSvc:          ciSvc,
		publicCollectionSvc:     pubSvc,
		contentTypeHandler:      NewContentTypeHandler(ctHandlerSvc),
		contentFieldHandler:     NewContentFieldHandler(cfHandlerSvc),
		contentItemHandler:      NewContentItemHandler(ciHandlerSvc),
		publicCollectionHandler: NewPublicCollectionHandler(pubSvc).WithProjectRepo(deps.Projects),
		schemaHandler:           NewPublicCollectionSchemaHandler(ctRepo),
	}
}

// ContentTypeRepo returns the underlying ContentTypeRepository (or nil when unconfigured).
func (m *Module) ContentTypeRepo() ContentTypeRepository {
	if m == nil {
		return nil
	}
	return m.contentTypeRepo
}

// ContentFieldRepo returns the underlying ContentFieldRepository (or nil when unconfigured).
func (m *Module) ContentFieldRepo() ContentFieldRepository {
	if m == nil {
		return nil
	}
	return m.contentFieldRepo
}

// ContentItemRepo returns the underlying ContentItemRepository (or nil when unconfigured).
func (m *Module) ContentItemRepo() ContentItemRepository {
	if m == nil {
		return nil
	}
	return m.contentItemRepo
}

// ContentFieldValueRepo returns the underlying ContentFieldValueRepository (or nil when unconfigured).
func (m *Module) ContentFieldValueRepo() ContentFieldValueRepository {
	if m == nil {
		return nil
	}
	return m.contentFieldValueRepo
}

// ContentTypeService returns the underlying *ContentTypeService (or nil when unconfigured).
func (m *Module) ContentTypeService() *ContentTypeService {
	if m == nil {
		return nil
	}
	return m.contentTypeSvc
}

// ContentFieldService returns the underlying *ContentFieldService (or nil when unconfigured).
func (m *Module) ContentFieldService() *ContentFieldService {
	if m == nil {
		return nil
	}
	return m.contentFieldSvc
}

// ContentItemService returns the underlying *ContentItemService (or nil when unconfigured).
func (m *Module) ContentItemService() *ContentItemService {
	if m == nil {
		return nil
	}
	return m.contentItemSvc
}

// PublicCollectionService returns the underlying *PublicCollectionService (or nil when unconfigured).
func (m *Module) PublicCollectionService() *PublicCollectionService {
	if m == nil {
		return nil
	}
	return m.publicCollectionSvc
}

// RegisterRoutes mounts public and private CMS v2 endpoints onto r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}

	r.Public(fiber.MethodGet, "/public/content", m.contentItemHandler.ListPublic)
	r.Public(fiber.MethodGet, "/public/content/:contentTypeId/*", m.contentItemHandler.GetPublicBySlug)
	r.Public(fiber.MethodGet, "/public/projects/:projectId/collections/:collection/schema", m.schemaHandler.Get)
	r.Public(fiber.MethodGet, "/public/projects/:projectId/collections/:collection/items", m.publicCollectionHandler.ListPublicItems)
	r.Public(fiber.MethodGet, "/public/projects/:projectId/collections/:collection/items/*", m.publicCollectionHandler.GetPublicItem)
	r.Public(fiber.MethodPost, "/public/projects/:projectId/collections/:collection/items", m.publicCollectionHandler.SubmitPublicItem)
	r.Public(fiber.MethodDelete, "/public/projects/:projectId/collections/:collection/items/:itemId", m.publicCollectionHandler.DeletePublicItem)

	r.Project(fiber.MethodGet, "/projects/:projectid/content-types", "projectid", authz.PermCMSView, m.contentTypeHandler.List)
	r.Project(fiber.MethodPost, "/projects/:projectid/content-types", "projectid", authz.PermCMSEdit, m.contentTypeHandler.Create)

	r.Private(fiber.MethodPost, "/content-types", m.contentTypeHandler.Create)
	r.Private(fiber.MethodGet, "/content-types", m.contentTypeHandler.List)
	r.Private(fiber.MethodGet, "/content-types/:id", m.contentTypeHandler.GetByID)
	r.Private(fiber.MethodPatch, "/content-types/:id", m.contentTypeHandler.Update)
	r.Private(fiber.MethodDelete, "/content-types/:id", m.contentTypeHandler.Delete)

	// Fields and items nested under a content type (the shape the web UI calls).
	r.Private(fiber.MethodPost, "/content-types/:contentTypeId/fields", m.contentFieldHandler.Create)
	r.Private(fiber.MethodPatch, "/content-types/:contentTypeId/fields/reorder", m.contentFieldHandler.Reorder)
	r.Private(fiber.MethodGet, "/content-types/:contentTypeId/fields", m.contentFieldHandler.ListByContentType)
	r.Private(fiber.MethodGet, "/content-types/:contentTypeId/fields/:fieldId", m.contentFieldHandler.GetByID)
	r.Private(fiber.MethodPatch, "/content-types/:contentTypeId/fields/:fieldId", m.contentFieldHandler.Update)
	r.Private(fiber.MethodDelete, "/content-types/:contentTypeId/fields/:fieldId", m.contentFieldHandler.Delete)
	r.Private(fiber.MethodPost, "/content-types/:contentTypeId/items", m.contentItemHandler.Create)
	r.Private(fiber.MethodPost, "/content-types/:contentTypeId/items/bulk", m.contentItemHandler.Bulk)
	r.Private(fiber.MethodGet, "/content-types/:contentTypeId/items", m.contentItemHandler.ListByContentType)
	r.Private(fiber.MethodGet, "/content-types/:contentTypeId/items/:itemId", m.contentItemHandler.GetByID)
	r.Private(fiber.MethodPatch, "/content-types/:contentTypeId/items/:itemId", m.contentItemHandler.Update)
	r.Private(fiber.MethodDelete, "/content-types/:contentTypeId/items/:itemId", m.contentItemHandler.Delete)

	// Flat forms. The param names must match what the handlers read.
	r.Private(fiber.MethodGet, "/content-fields/:contentTypeId", m.contentFieldHandler.ListByContentType)
	r.Private(fiber.MethodGet, "/content-fields/by-id/:fieldId", m.contentFieldHandler.GetByID)
	r.Private(fiber.MethodPatch, "/content-fields/:fieldId", m.contentFieldHandler.Update)
	r.Private(fiber.MethodDelete, "/content-fields/:fieldId", m.contentFieldHandler.Delete)

	r.Private(fiber.MethodGet, "/content-items/:contentTypeId", m.contentItemHandler.ListByContentType)
	r.Private(fiber.MethodGet, "/content-items/by-id/:itemId", m.contentItemHandler.GetByID)
	r.Private(fiber.MethodPatch, "/content-items/:itemId", m.contentItemHandler.Update)
	r.Private(fiber.MethodDelete, "/content-items/:itemId", m.contentItemHandler.Delete)
}
