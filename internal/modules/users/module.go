package users

import (
	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
)

// Deps configures the users module.
type Deps struct {
	DB   *gorm.DB
	Repo Repository // optional override; when nil and DB != nil, NewRepository(DB) is used
}

// Module owns user profile lookups and search.
type Module struct {
	repo    Repository
	svc     *Service
	handler *Handler
}

// New constructs the users Module.
func New(deps Deps) *Module {
	if r, ok := deps.Repo.(*GormRepository); ok && r == nil {
		deps.Repo = nil
	}
	repo := deps.Repo
	if repo == nil && deps.DB != nil {
		repo = NewRepository(deps.DB)
	}

	var svc *Service
	var handlerSvc UserService
	if repo != nil {
		svc = NewService(repo)
		handlerSvc = svc
	}

	return &Module{
		repo:    repo,
		svc:     svc,
		handler: NewHandler(handlerSvc),
	}
}

// Service returns the underlying *Service (or nil when unconfigured).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the user HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
