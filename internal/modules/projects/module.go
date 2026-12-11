package projects

import (
	"os"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"my-go-app/internal/platform/email"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
)

// Deps configures the projects module. DB may be nil in route-wiring tests;
// HTTP routes still mount and answer 503.
type Deps struct {
	DB                *gorm.DB
	Redis             *redis.Client
	Users             UserGetter
	Email             InvitationEmailSender
	Bus               *events.Bus
	OnAccessChanged   func(projectID, userID string)
	InvitationBaseURL string
	PreviewSecret     string
	Elements          PreviewElementGetter
	ContentTypes      PreviewContentTypeGetter
	ContentItems      PreviewContentItemGetter
}

// Module owns projects, collaborators, invitations, preview tickets, and WebSocket tickets.
type Module struct {
	projectRepo      ProjectRepository
	collaboratorRepo CollaboratorRepository
	invitationRepo   InvitationRepository
	authorizer       *Authorizer

	projectSvc      *ProjectService
	collaboratorSvc *CollaboratorService
	invitationSvc   *InvitationService

	projectHandler      *ProjectHandler
	collaboratorHandler *CollaboratorHandler
	invitationHandler   *InvitationHandler
	previewHandler      *PreviewTicketHandler
	wsTicketHandler     *WSTicketHandler
}

// New constructs the projects Module.
func New(deps Deps) *Module {
	if es, ok := deps.Email.(*email.EmailService); ok && es == nil {
		deps.Email = nil
	}

	var projectRepo ProjectRepository
	var collaboratorRepo CollaboratorRepository
	var invitationRepo InvitationRepository
	var authorizer *Authorizer

	var projectSvc *ProjectService
	var collaboratorSvc *CollaboratorService
	var invitationSvc *InvitationService

	var handlerProjectSvc ProjectServiceContract
	var handlerCollabSvc CollaboratorServiceContract
	var handlerInvSvc InvitationServiceContract
	var previewProjectSvc PreviewProjectService

	if deps.DB != nil {
		projectRepo = NewProjectRepository(deps.DB)
		collaboratorRepo = NewCollaboratorRepository(deps.DB)
		invitationRepo = NewInvitationRepository(deps.DB)
		authorizer = NewAuthorizer(projectRepo)

		users := deps.Users
		if users == nil {
			users = &gormUserGetter{db: deps.DB}
		}

		baseURL := deps.InvitationBaseURL
		if baseURL == "" {
			baseURL = os.Getenv("BASE_URL")
		}
		if baseURL == "" {
			baseURL = "http://localhost:3000"
		}

		projectSvc = NewProjectService(projectRepo)
		projectSvc.SetEventBus(deps.Bus)
		projectSvc.SetAccessChangedHook(deps.OnAccessChanged)

		collaboratorSvc = NewCollaboratorService(collaboratorRepo, projectRepo)
		collaboratorSvc.SetEventBus(deps.Bus)
		collaboratorSvc.SetAccessChangedHook(deps.OnAccessChanged)

		invitationSvc = NewInvitationService(invitationRepo, collaboratorRepo, projectRepo, users, deps.Email, baseURL)
		invitationSvc.SetEventBus(deps.Bus)
		invitationSvc.SetAccessChangedHook(deps.OnAccessChanged)

		handlerProjectSvc = projectSvc
		handlerCollabSvc = collaboratorSvc
		handlerInvSvc = invitationSvc
		previewProjectSvc = projectSvc
	}

	previewHandler := NewPreviewTicketHandler(
		deps.Redis,
		previewProjectSvc,
		deps.Elements,
		deps.ContentTypes,
		deps.ContentItems,
	)
	if deps.PreviewSecret != "" {
		previewHandler.WithInternalSecret(deps.PreviewSecret)
	}

	return &Module{
		projectRepo:         projectRepo,
		collaboratorRepo:    collaboratorRepo,
		invitationRepo:      invitationRepo,
		authorizer:          authorizer,
		projectSvc:          projectSvc,
		collaboratorSvc:     collaboratorSvc,
		invitationSvc:       invitationSvc,
		projectHandler:      NewProjectHandler(handlerProjectSvc),
		collaboratorHandler: NewCollaboratorHandler(handlerCollabSvc),
		invitationHandler:   NewInvitationHandler(handlerInvSvc),
		previewHandler:      previewHandler,
		wsTicketHandler:     NewWSTicketHandler(deps.Redis),
	}
}

// ProjectRepo returns the underlying ProjectRepository (or nil when DB is nil).
func (m *Module) ProjectRepo() ProjectRepository {
	if m == nil {
		return nil
	}
	return m.projectRepo
}

// CollaboratorRepo returns the underlying CollaboratorRepository (or nil when DB is nil).
func (m *Module) CollaboratorRepo() CollaboratorRepository {
	if m == nil {
		return nil
	}
	return m.collaboratorRepo
}

// InvitationRepo returns the underlying InvitationRepository (or nil when DB is nil).
func (m *Module) InvitationRepo() InvitationRepository {
	if m == nil {
		return nil
	}
	return m.invitationRepo
}

// Authorizer returns the module's *Authorizer implementing httpx.ProjectAuthorizer (or nil when DB is nil).
func (m *Module) Authorizer() *Authorizer {
	if m == nil {
		return nil
	}
	return m.authorizer
}

// ProjectService returns the underlying *ProjectService (or nil when DB is nil).
func (m *Module) ProjectService() *ProjectService {
	if m == nil {
		return nil
	}
	return m.projectSvc
}

// CollaboratorService returns the underlying *CollaboratorService (or nil when DB is nil).
func (m *Module) CollaboratorService() *CollaboratorService {
	if m == nil {
		return nil
	}
	return m.collaboratorSvc
}

// InvitationService returns the underlying *InvitationService (or nil when DB is nil).
func (m *Module) InvitationService() *InvitationService {
	if m == nil {
		return nil
	}
	return m.invitationSvc
}

// RegisterRoutes mounts all project, collaborator, invitation, preview ticket, and WebSocket ticket endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.projectHandler.RegisterRoutes(r)
	m.wsTicketHandler.RegisterRoutes(r)
	m.previewHandler.RegisterRoutes(r)
	m.collaboratorHandler.RegisterRoutes(r)
	m.invitationHandler.RegisterRoutes(r)
}
