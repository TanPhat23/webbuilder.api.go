package aiprovider

import (
	"net/http"

	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
)

// Deps configures the aiprovider module.
type Deps struct {
	DB         *gorm.DB
	Store      Store
	Sealer     security.Sealer
	HTTPClient *http.Client
}

// Module owns BYO AI provider API keys and SSE chat relay routes.
type Module struct {
	handler *Handler
}

// New constructs the aiprovider Module.
func New(deps Deps) *Module {
	if s, ok := deps.Store.(*Repository); ok && s == nil {
		deps.Store = nil
	}
	if b, ok := deps.Sealer.(*security.SecretBox); ok && b == nil {
		deps.Sealer = nil
	}
	store := deps.Store
	if store == nil && deps.DB != nil {
		store = NewRepository(deps.DB)
	}
	return &Module{handler: NewHandler(store, deps.Sealer, deps.HTTPClient)}
}

// RegisterRoutes mounts /ai/* endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
