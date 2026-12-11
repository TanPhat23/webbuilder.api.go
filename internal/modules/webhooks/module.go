package webhooks

import (
	"context"
	"time"

	"gorm.io/gorm"

	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
)

// Deps configures the webhooks module.
type Deps struct {
	DB           *gorm.DB
	Repo         Repository // optional override; when nil and DB != nil, NewRepository(DB) is used
	Projects     ProjectAccessGetter
	ContentTypes ContentTypeGetter
	ContentItems ContentItemGetter
	Bus          *events.Bus
	AllowLocal   *bool
	HTTPTimeout  time.Duration
}

// Module owns outbound CMS webhook configuration, event subscription, and delivery workers.
type Module struct {
	repo    Repository
	svc     *Service
	handler *Handler
	unsub   func()
}

// New constructs the webhooks Module and subscribes to events.ItemMutated when Bus is provided.
func New(deps Deps) *Module {
	if r, ok := deps.Repo.(*GormRepository); ok && r == nil {
		deps.Repo = nil
	}
	repo := deps.Repo
	if repo == nil && deps.DB != nil {
		repo = NewRepository(deps.DB)
	}

	var svc *Service
	var handlerSvc WebhookService
	var unsub func()
	if repo != nil {
		if deps.AllowLocal != nil || deps.HTTPTimeout > 0 {
			allowLocal := envAllowLocal()
			if deps.AllowLocal != nil {
				allowLocal = *deps.AllowLocal
			}
			timeout := deps.HTTPTimeout
			if timeout <= 0 {
				timeout = 10 * time.Second
			}
			svc = NewServiceWithOptions(repo, deps.Projects, deps.ContentTypes, allowLocal, timeout)
		} else {
			svc = NewService(repo, deps.Projects, deps.ContentTypes)
		}
		svc.WithContentItems(deps.ContentItems)
		handlerSvc = svc
		unsub = SubscribeItemMutated(deps.Bus, svc)
	}

	return &Module{
		repo:    repo,
		svc:     svc,
		handler: NewHandler(handlerSvc),
		unsub:   unsub,
	}
}

// Service returns the underlying *Service (or nil when unconfigured).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the webhook HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}

// StartWorkers launches the webhook delivery and retry background workers.
func (m *Module) StartWorkers(ctx context.Context, workerCount int) {
	if m == nil || m.svc == nil {
		return
	}
	m.svc.StartWorkers(ctx, workerCount)
}

// Close unsubscribes webhook event handlers from the bus.
func (m *Module) Close() {
	if m != nil && m.unsub != nil {
		m.unsub()
	}
}
