package agenttokens

import (
	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
)

// Deps configures the agenttokens module. Store may be omitted when DB is provided;
// MCPBaseURL defaults to PublicMCPURL() when empty.
type Deps struct {
	DB         *gorm.DB
	Store      Store
	MCPBaseURL string
}

// Module owns personal access tokens presented to the MCP service.
type Module struct {
	repo    *Repository
	svc     *Service
	handler *Handler
}

// New constructs the agenttokens Module.
func New(deps Deps) *Module {
	if r, ok := deps.Store.(*Repository); ok && r == nil {
		deps.Store = nil
	}

	var repo *Repository
	store := deps.Store
	if store == nil && deps.DB != nil {
		repo = NewRepository(deps.DB)
		store = repo
	}

	var svc *Service
	var mgr AgentTokenManager
	if store != nil {
		svc = NewService(store)
		mgr = svc
	}

	mcpURL := deps.MCPBaseURL
	if mcpURL == "" {
		mcpURL = PublicMCPURL()
	}

	return &Module{
		repo:    repo,
		svc:     svc,
		handler: NewHandler(mgr, mcpURL),
	}
}

// Service returns the underlying *Service (or nil when no Store/DB is configured).
func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.svc
}

// Repository returns the module's *Repository when constructed from Deps.DB (or nil otherwise).
func (m *Module) Repository() *Repository {
	if m == nil {
		return nil
	}
	return m.repo
}

// RegisterRoutes mounts the agent token HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
