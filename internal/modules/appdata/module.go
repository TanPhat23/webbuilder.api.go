package appdata

import "my-go-app/internal/platform/httpx"

// Deps configures the appdata module. Service may be nil when APP_DATABASE_URL is not set;
// HTTP routes still mount and answer 503 so clients see the feature is disabled.
type Deps struct {
	Service  DataService
	Projects httpx.PublicProjectGetter
}

// Module owns the per-app relational database engine HTTP endpoints.
type Module struct {
	builder *BuilderHandler
	visitor *VisitorHandler
}

// New constructs the appdata Module.
func New(deps Deps) *Module {
	if s, ok := deps.Service.(*Service); ok && s == nil {
		deps.Service = nil
	}
	return &Module{
		builder: NewBuilderHandler(deps.Service),
		visitor: NewVisitorHandler(deps.Service, deps.Projects),
	}
}

// RegisterRoutes mounts builder and visitor app-data routes on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.builder.RegisterRoutes(r)
	m.visitor.RegisterRoutes(r)
}
