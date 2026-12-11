package commerce

import (
	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
)

// Deps configures the commerce module. AppData may be nil when APP_DATABASE_URL is unset;
// HTTP routes still mount and answer 503.
type Deps struct {
	AppData  appdata.Runner
	Payments payments.LinkCreator
	Projects httpx.PublicProjectGetter
	Bus      *events.Bus
}

// Module owns transactional commerce actions and payment settlement subscriptions.
type Module struct {
	svc     *Service
	handler *Handler
	unsub   func()
}

// New constructs the commerce Module and subscribes to events.PaymentSucceeded when wired.
func New(deps Deps) *Module {
	if s, ok := deps.AppData.(*appdata.Service); ok && s == nil {
		deps.AppData = nil
	}
	if p, ok := deps.Payments.(*payments.Service); ok && p == nil {
		deps.Payments = nil
	}

	var svc *Service
	var orderSvc OrderService
	var unsub func()
	if deps.AppData != nil {
		svc = NewService(deps.AppData, deps.Payments)
		orderSvc = svc
		unsub = RegisterSettlement(deps.Bus, deps.AppData)
	}
	return &Module{
		svc:     svc,
		handler: NewHandler(orderSvc, deps.Projects),
		unsub:   unsub,
	}
}

// Service returns the underlying *Service (or nil when AppData is nil).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the commerce HTTP routes on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}

// Close unsubscribes commerce event handlers from the bus.
func (m *Module) Close() {
	if m != nil && m.unsub != nil {
		m.unsub()
	}
}
