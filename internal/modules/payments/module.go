package payments

import (
	"net/http"

	"gorm.io/gorm"

	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
)

// Deps configures the payments module. AdminDB may be nil when APP_DATABASE_URL is unset;
// HTTP routes still mount and answer 503.
type Deps struct {
	AdminDB      *gorm.DB
	Sealer       security.Sealer
	Bus          *events.Bus
	HTTPClient   *http.Client
	PayOSBaseURL string
}

// Module owns payment provider credentials, checkout link creation, and webhook verification.
type Module struct {
	svc     *Service
	handler *Handler
}

// New constructs the payments Module.
func New(deps Deps) *Module {
	var svc *Service
	var handlerSvc PaymentService
	if deps.AdminDB != nil {
		svc = NewService(NewStore(deps.AdminDB), deps.Sealer, deps.Bus)
		svc.HTTPClient = deps.HTTPClient
		svc.PayOSBaseURL = deps.PayOSBaseURL
		handlerSvc = svc
	}
	return &Module{
		svc:     svc,
		handler: NewHandler(handlerSvc),
	}
}

// Service returns the underlying *Service (or nil when AdminDB is nil).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the payments HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
