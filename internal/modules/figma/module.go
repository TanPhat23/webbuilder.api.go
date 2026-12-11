package figma

import (
	"net/http"

	"gorm.io/gorm"

	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
)

// Deps configures the figma module. Store may be omitted when DB is provided;
// Sealer may be nil when INTEGRATION_ENCRYPTION_KEY is unset (Status reports
// Available=false and Connect/Import return ErrUnavailable).
type Deps struct {
	DB         *gorm.DB
	Store      Store
	Sealer     security.Sealer
	API        API
	Images     ImageUploader
	Downloader Downloader
}

// Module owns Figma personal access token credentials and design node imports.
type Module struct {
	svc     *Service
	handler *Handler
}

// New constructs the figma Module.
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

	store := deps.Store
	if store == nil && deps.DB != nil {
		store = NewRepository(deps.DB)
	}
	api := deps.API
	if api == nil {
		api = NewClient(DefaultBaseURL, nil)
	}
	download := deps.Downloader
	if download == nil {
		download = NewDownloader(&http.Client{}, MaxAssetBytes, AllowedAssetHost)
	}

	var svc *Service
	var manager FigmaManager
	if store != nil {
		svc = NewService(store, deps.Sealer, api, deps.Images, download)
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

// RegisterRoutes mounts the Figma HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.handler.RegisterRoutes(r)
}
