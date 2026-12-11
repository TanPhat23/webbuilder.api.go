package media

import (
	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/storage"
)

// Deps configures the media module. DB may be nil in route-wiring tests;
// HTTP routes still mount and answer 503.
type Deps struct {
	DB            *gorm.DB
	Storage       storage.ObjectStorage
	PublicBaseURL string
}

// Module owns uploaded image metadata and object storage delivery.
type Module struct {
	svc     *Service
	handler *Handler
}

// New constructs the media Module.
func New(deps Deps) *Module {
	var svc *Service
	var handlerSvc ImageService
	if deps.DB != nil {
		repo := NewRepository(deps.DB)
		if deps.PublicBaseURL != "" {
			svc = NewServiceWithBaseURL(repo, deps.Storage, deps.PublicBaseURL)
		} else {
			svc = NewService(repo, deps.Storage)
		}
		handlerSvc = svc
	}
	return &Module{
		svc:     svc,
		handler: NewHandler(handlerSvc),
	}
}

// Service returns the underlying *Service (or nil when DB is nil).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the media HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
