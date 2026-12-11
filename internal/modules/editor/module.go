package editor

import (
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
)

// Deps configures the editor module. DB may be nil in route-wiring tests;
// HTTP routes still mount and answer 503.
type Deps struct {
	DB                       *gorm.DB
	Projects                 ProjectAccess
	Authorizer               *authz.Authorizer
	Redis                    *redis.Client
	PageRepo                 PageRepository
	ElementRepo              ElementRepository
	CustomElementRepo        CustomElementRepository
	CustomElementTypeRepo    CustomElementTypeRepository
	SnapshotRepo             SnapshotRepository
	EventWorkflowRepo        EventWorkflowRepository
	ElementEventWorkflowRepo ElementEventWorkflowRepository
}

// Module owns pages, elements, custom elements, snapshots, and UI event workflows.
type Module struct {
	projects                    ProjectAccess
	redis                       *redis.Client
	pageRepo                    PageRepository
	elementRepo                 ElementRepository
	elementQuerySvc             ElementQueryService
	elementGRPCSvc              *ElementService
	pageSvc                     PageService
	pageHandler                 *PageHandler
	elementHandler              *ElementHandler
	customElementHandler        *CustomElementHandler
	customElementTypeHandler    *CustomElementTypeHandler
	snapshotHandler             *SnapshotHandler
	eventWorkflowHandler        *EventWorkflowHandler
	elementEventWorkflowHandler *ElementEventWorkflowHandler
}

// New constructs the editor Module.
func New(deps Deps) *Module {
	if r, ok := deps.PageRepo.(*gormPageRepository); ok && r == nil {
		deps.PageRepo = nil
	}
	if r, ok := deps.ElementRepo.(*gormElementRepository); ok && r == nil {
		deps.ElementRepo = nil
	}
	if r, ok := deps.CustomElementRepo.(*gormCustomElementRepository); ok && r == nil {
		deps.CustomElementRepo = nil
	}
	if r, ok := deps.CustomElementTypeRepo.(*gormCustomElementTypeRepository); ok && r == nil {
		deps.CustomElementTypeRepo = nil
	}
	if r, ok := deps.SnapshotRepo.(*gormSnapshotRepository); ok && r == nil {
		deps.SnapshotRepo = nil
	}
	if r, ok := deps.EventWorkflowRepo.(*gormEventWorkflowRepository); ok && r == nil {
		deps.EventWorkflowRepo = nil
	}
	if r, ok := deps.ElementEventWorkflowRepo.(*gormElementEventWorkflowRepository); ok && r == nil {
		deps.ElementEventWorkflowRepo = nil
	}

	pageRepo := deps.PageRepo
	elementRepo := deps.ElementRepo
	customElementRepo := deps.CustomElementRepo
	customElementTypeRepo := deps.CustomElementTypeRepo
	snapshotRepo := deps.SnapshotRepo
	eventWorkflowRepo := deps.EventWorkflowRepo
	elementEventWorkflowRepo := deps.ElementEventWorkflowRepo

	if deps.DB != nil {
		if pageRepo == nil {
			pageRepo = NewPageRepository(deps.DB)
		}
		if elementRepo == nil {
			elementRepo = NewElementRepository(deps.DB)
		}
		if customElementRepo == nil {
			customElementRepo = NewCustomElementRepository(deps.DB)
		}
		if customElementTypeRepo == nil {
			customElementTypeRepo = NewCustomElementTypeRepository(deps.DB)
		}
		if snapshotRepo == nil {
			snapshotRepo = NewSnapshotRepository(deps.DB)
		}
		if eventWorkflowRepo == nil {
			eventWorkflowRepo = NewEventWorkflowRepository(deps.DB)
		}
		if elementEventWorkflowRepo == nil {
			elementEventWorkflowRepo = NewElementEventWorkflowRepository(deps.DB)
		}
	}

	authorizer := deps.Authorizer
	if authorizer == nil && deps.Projects != nil {
		authorizer = newProjectAuthorizer(deps.Projects)
	}

	var pageSvc PageService
	if pageRepo != nil {
		pageSvc = NewPageService(pageRepo, deps.Projects)
	}

	var elementQuerySvc ElementQueryService
	if elementRepo != nil {
		elementQuerySvc = NewElementQueryService(elementRepo)
	}

	var customElementSvc CustomElementService
	if customElementRepo != nil {
		customElementSvc = NewCustomElementService(customElementRepo)
	}

	var customElementTypeSvc CustomElementTypeService
	if customElementTypeRepo != nil {
		customElementTypeSvc = NewCustomElementTypeService(customElementTypeRepo)
	}

	var snapshotSvc SnapshotService
	if snapshotRepo != nil {
		snapshotSvc = NewSnapshotService(snapshotRepo, elementRepo, deps.Projects)
	}

	var eventWorkflowSvc EventWorkflowService
	if eventWorkflowRepo != nil {
		eventWorkflowSvc = NewEventWorkflowService(eventWorkflowRepo, deps.Projects)
	}

	var elementEventWorkflowSvc ElementEventWorkflowService
	if elementEventWorkflowRepo != nil {
		elementEventWorkflowSvc = NewElementEventWorkflowService(elementEventWorkflowRepo, elementRepo, deps.Projects, pageRepo)
	}

	var elementGRPCSvc *ElementService
	if snapshotRepo != nil || elementRepo != nil || eventWorkflowRepo != nil || elementEventWorkflowRepo != nil {
		elementGRPCSvc = NewElementService(snapshotRepo, elementRepo, eventWorkflowRepo, elementEventWorkflowRepo)
	}

	ewHandler := NewEventWorkflowHandler(eventWorkflowSvc, elementEventWorkflowSvc)
	if authorizer != nil {
		ewHandler.WithAuthorizer(authorizer)
	}

	eewHandler := NewElementEventWorkflowHandler(elementEventWorkflowSvc, deps.Projects, pageSvc)
	if authorizer != nil {
		eewHandler.WithWorkflowAuth(authorizer, eventWorkflowSvc, elementRepo)
	}

	return &Module{
		projects:                    deps.Projects,
		redis:                       deps.Redis,
		pageRepo:                    pageRepo,
		elementRepo:                 elementRepo,
		elementQuerySvc:             elementQuerySvc,
		elementGRPCSvc:              elementGRPCSvc,
		pageSvc:                     pageSvc,
		pageHandler:                 NewPageHandler(pageSvc),
		elementHandler:              NewElementHandler(elementQuerySvc, deps.Projects, pageRepo),
		customElementHandler:        NewCustomElementHandler(customElementSvc),
		customElementTypeHandler:    NewCustomElementTypeHandler(customElementTypeSvc),
		snapshotHandler:             NewSnapshotHandler(snapshotSvc, elementRepo),
		eventWorkflowHandler:        ewHandler,
		elementEventWorkflowHandler: eewHandler,
	}
}

// PageRepo returns the underlying PageRepository (or nil when unconfigured).
func (m *Module) PageRepo() PageRepository {
	if m == nil {
		return nil
	}
	return m.pageRepo
}

// ElementService returns the underlying ElementQueryService (or nil when unconfigured).
func (m *Module) ElementService() ElementQueryService {
	if m == nil {
		return nil
	}
	return m.elementQuerySvc
}

// GRPCElementService returns the gRPC *ElementService server (or nil when unconfigured).
func (m *Module) GRPCElementService() *ElementService {
	if m == nil {
		return nil
	}
	return m.elementGRPCSvc
}

// RegisterRoutes mounts pages, elements, custom elements, snapshots, and workflows HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.pageHandler.RegisterRoutes(r, m.redis, m.projects)
	m.elementHandler.RegisterRoutes(r, m.redis, m.projects)
	registerCustomElementRoutes(r, m.customElementHandler, m.customElementTypeHandler)
	m.snapshotHandler.RegisterRoutes(r)
	registerWorkflowRoutes(r, m.eventWorkflowHandler, m.elementEventWorkflowHandler)
}
