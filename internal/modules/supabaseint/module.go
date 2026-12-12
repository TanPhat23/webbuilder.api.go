package supabaseint

import (
	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
)

// Deps configures the supabaseint module. Sealer or OAuth config may be unset,
// in which case Status reports Available=false and mutating routes answer 503.
type Deps struct {
	DB       *gorm.DB
	Store    Store
	Sealer   security.Sealer
	API      ManagementAPI
	Projects ProjectLookup
	Config   *OAuthConfig
}

// Module owns per-user Supabase OAuth tokens and Management API project linking.
type Module struct {
	svc     *Service
	handler *Handler
}

// New constructs the supabaseint Module.
func New(deps Deps) *Module {
	if s, ok := deps.Store.(*Repository); ok && s == nil {
		deps.Store = nil
	}
	if b, ok := deps.Sealer.(*security.SecretBox); ok && b == nil {
		deps.Sealer = nil
	}
	if a, ok := deps.API.(*Client); ok && a == nil {
		deps.API = nil
	}

	cfg := ConfigFromEnv()
	if deps.Config != nil {
		cfg = *deps.Config
	}

	store := deps.Store
	if store == nil && deps.DB != nil {
		store = NewRepository(deps.DB)
	}
	api := deps.API
	if api == nil {
		api = NewClient(cfg.APIBaseURL, cfg.ClientID, cfg.ClientSecret, nil)
	}

	var svc *Service
	var manager Manager
	if store != nil {
		svc = NewService(store, deps.Sealer, api, deps.Projects, cfg)
		manager = svc
	}
	return &Module{
		svc:     svc,
		handler: NewHandler(manager),
	}
}

// Service returns the underlying *Service (or nil when no Store/DB is configured).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// RegisterRoutes mounts the Supabase integration HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
