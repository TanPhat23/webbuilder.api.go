package app

import (
	"context"
	"encoding/json"
	"log"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"my-go-app/internal/auth"
	"my-go-app/internal/modules/agenttokens"
	"my-go-app/internal/modules/aiprovider"
	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/cms"
	"my-go-app/internal/modules/collab"
	"my-go-app/internal/modules/commerce"
	"my-go-app/internal/modules/editor"
	"my-go-app/internal/modules/figma"
	"my-go-app/internal/modules/media"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/modules/platformauth"
	"my-go-app/internal/modules/projects"
	"my-go-app/internal/modules/siteauthmod"
	"my-go-app/internal/modules/supabaseint"
	"my-go-app/internal/modules/users"
	"my-go-app/internal/modules/webhooks"
	"my-go-app/internal/platform/email"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
	"my-go-app/internal/platform/storage"
	"my-go-app/pkg/middleware"
)

const rbacSyncChannel = "rbac:access:changed"

type routeModule interface {
	RegisterRoutes(r *httpx.Router)
}

// Deps configures the modular monolith composition root.
// Any optional dependency (DB, AdminDB, AppData, Redis, Storage, Email, Sealer)
// may be nil, in which case affected routes still mount and answer 503.
type Deps struct {
	DB                *gorm.DB
	AdminDB           *gorm.DB
	AppData           *appdata.Service
	Redis             *redis.Client
	Storage           storage.ObjectStorage
	Email             projects.InvitationEmailSender
	Sealer            security.Sealer
	Bus               *events.Bus
	InvitationBaseURL string
	PreviewSecret     string
	Verifier          auth.TokenVerifier
	UserInfo          auth.UserInfoFetcher
	IdentityResolver  auth.IdentityResolver
}

// App owns the wired business modules, event subscriptions, and background workers.
type App struct {
	bus         *events.Bus
	tokenLookup middleware.AgentTokenLookup
	verifier    auth.TokenVerifier
	userInfo    auth.UserInfoFetcher
	resolver    auth.IdentityResolver
	authorizer  httpx.ProjectAuthorizer
	modules      []routeModule
	platformAuth *platformauth.Module
	paymentsMod  *payments.Module
	webhooksMod *webhooks.Module
	closers     []func()
}

// New constructs and wires all 12 business modules.
func New(deps Deps) *App {
	if s, ok := deps.Storage.(*storage.S3StorageService); ok && s == nil {
		deps.Storage = nil
	}
	if es, ok := deps.Email.(*email.EmailService); ok && es == nil {
		deps.Email = nil
	}
	if b, ok := deps.Sealer.(*security.SecretBox); ok && b == nil {
		deps.Sealer = nil
	}
	if v, ok := deps.Verifier.(*auth.ZitadelVerifier); ok && v == nil {
		deps.Verifier = nil
	}
	if ui, ok := deps.UserInfo.(*auth.UserInfoClient); ok && ui == nil {
		deps.UserInfo = nil
	}

	bus := deps.Bus
	if bus == nil {
		bus = events.NewBus()
	}

	var closers []func()
	if deps.Redis != nil {
		unsub := subscribeRBACAccessChanged(bus, deps.Redis)
		closers = append(closers, unsub)
	}

	// Pre-construct leaf read dependencies needed by projects' PreviewTicketHandler
	// so projects, editor, and cms avoid circular construction order.
	var (
		elRepo editor.ElementRepository
		elSvc  editor.ElementQueryService
		ctRepo cms.ContentTypeRepository
		ciRepo cms.ContentItemRepository
	)
	if deps.DB != nil {
		elRepo = editor.NewElementRepository(deps.DB)
		elSvc = editor.NewElementQueryService(elRepo)
		ctRepo = cms.NewContentTypeRepository(deps.DB)
		ciRepo = cms.NewContentItemRepository(deps.DB)
	}

	projectsMod := projects.New(projects.Deps{
		DB:                deps.DB,
		Redis:             deps.Redis,
		Email:             deps.Email,
		Bus:               bus,
		InvitationBaseURL: deps.InvitationBaseURL,
		PreviewSecret:     deps.PreviewSecret,
		Elements:          elSvc,
		ContentTypes:      ctRepo,
		ContentItems:      ciRepo,
	})

	usersMod := users.New(users.Deps{
		DB: deps.DB,
	})

	editorMod := editor.New(editor.Deps{
		DB:          deps.DB,
		Projects:    projectsMod.ProjectRepo(),
		Authorizer:  projectsMod.Authorizer(),
		Redis:       deps.Redis,
		ElementRepo: elRepo,
	})

	cmsMod := cms.New(cms.Deps{
		DB:           deps.DB,
		ContentTypes: ctRepo,
		ContentItems: ciRepo,
		Projects:     projectsMod.ProjectRepo(),
		Bus:          bus,
	})

	webhooksMod := webhooks.New(webhooks.Deps{
		DB:           deps.DB,
		Projects:     projectsMod.ProjectRepo(),
		ContentTypes: cmsMod.ContentTypeRepo(),
		ContentItems: cmsMod.ContentItemRepo(),
		Bus:          bus,
	})

	mediaMod := media.New(media.Deps{
		DB:      deps.DB,
		Storage: deps.Storage,
	})

	collabMod := collab.New(collab.Deps{
		DB:         deps.DB,
		Pages:      editorMod.PageRepo(),
		Authorizer: projectsMod.Authorizer(),
		Redis:      deps.Redis,
	})

	var figmaImages figma.ImageUploader
	if imgSvc := mediaMod.Service(); imgSvc != nil {
		figmaImages = imgSvc
	}
	figmaMod := figma.New(figma.Deps{
		DB:     deps.DB,
		Sealer: deps.Sealer,
		Images: figmaImages,
	})

	supabaseMod := supabaseint.New(supabaseint.Deps{
		DB:       deps.DB,
		Sealer:   deps.Sealer,
		Projects: projectsMod.ProjectRepo(),
	})

	agentTokensMod := agenttokens.New(agenttokens.Deps{
		DB: deps.DB,
	})

	aiProviderMod := aiprovider.New(aiprovider.Deps{
		DB:     deps.DB,
		Sealer: deps.Sealer,
	})

	var (
		appDataService appdata.DataService
		appRunner      appdata.Runner
	)
	if deps.AppData != nil {
		appDataService = deps.AppData
		appRunner = deps.AppData
	}
	appDataMod := appdata.New(appdata.Deps{
		Service:  appDataService,
		Projects: projectsMod.ProjectRepo(),
	})

	paymentsMod := payments.New(payments.Deps{
		AdminDB: deps.AdminDB,
		Sealer:  deps.Sealer,
		Bus:     bus,
	})
	var linkCreator payments.LinkCreator
	if paySvc := paymentsMod.Service(); paySvc != nil {
		linkCreator = paySvc
	}

	commerceMod := commerce.New(commerce.Deps{
		AppData:  appRunner,
		Payments: linkCreator,
		Projects: projectsMod.ProjectRepo(),
		Bus:      bus,
	})

	siteAuthDB := deps.DB
	if siteAuthDB == nil {
		siteAuthDB = deps.AdminDB
	}
	siteAuthMod := siteauthmod.New(siteAuthDB, projectsMod.ProjectRepo())
	if siteMailer, ok := deps.Email.(siteauthmod.SiteEmailSender); ok && siteMailer != nil {
		siteAuthMod.WithMailer(siteMailer)
	}
	httpx.SetDefaultNativeVerifier(siteAuthMod.VerifyNativeUser)

	closers = append(closers, webhooksMod.Close, commerceMod.Close)

	var tokenLookup middleware.AgentTokenLookup
	if repo := agentTokensMod.Repository(); repo != nil {
		tokenLookup = repo
	}
	var authorizer httpx.ProjectAuthorizer
	if authz := projectsMod.Authorizer(); authz != nil {
		authorizer = authz
	}

	resolver := deps.IdentityResolver
	if resolver == nil {
		if svc := usersMod.Service(); svc != nil {
			resolver = svc
		}
	}

	var userProfiles platformauth.UserProfileLookup
	if svc := usersMod.Service(); svc != nil {
		userProfiles = svc
	}
	platformAuthMod := platformauth.New(platformauth.Deps{
		Config:         platformauth.LoadConfigFromEnv(),
		AccessVerifier: deps.Verifier,
		UserInfo:       deps.UserInfo,
		Users:          userProfiles,
	})

	return &App{
		bus:          bus,
		tokenLookup:  tokenLookup,
		verifier:     deps.Verifier,
		userInfo:     deps.UserInfo,
		resolver:     resolver,
		authorizer:   authorizer,
		platformAuth: platformAuthMod,
		paymentsMod:  paymentsMod,
		webhooksMod: webhooksMod,
		closers:     closers,
		modules: []routeModule{
			editorMod,
			projectsMod,
			cmsMod,
			webhooksMod,
			agentTokensMod,
			aiProviderMod,
			mediaMod,
			figmaMod,
			supabaseMod,
			collabMod,
			usersMod,
			appDataMod,
			paymentsMod,
			commerceMod,
			siteAuthMod,
		},
	}
}

func subscribeRBACAccessChanged(bus *events.Bus, rdb *redis.Client) func() {
	return events.Subscribe(bus, func(ctx context.Context, ev events.AccessChanged) error {
		payload, err := json.Marshal(struct {
			ProjectID string `json:"projectId"`
			UserID    string `json:"userId"`
		}{ProjectID: ev.ProjectID, UserID: ev.UserID})
		if err != nil {
			return err
		}
		if ctx == nil {
			ctx = context.Background()
		}
		_ = rdb.Publish(ctx, rbacSyncChannel, payload).Err()
		return nil
	})
}

// RegisterRoutes mounts platform auth endpoints at /api/auth/* & /api/gettoken
// and all module endpoints onto fiberApp under /api/v1.
func (a *App) RegisterRoutes(fiberApp *fiber.App) {
	if a == nil || fiberApp == nil {
		return
	}
	if a.platformAuth != nil {
		a.platformAuth.RegisterRoutes(fiberApp)
	}
	api := fiberApp.Group("/api/v1")
	router := httpx.NewRouter(
		api,
		middleware.NewAuthenticate(
			a.tokenLookup,
			middleware.WithTokenVerifier(a.verifier),
			middleware.WithIdentityResolver(a.resolver),
			middleware.WithUserInfoFetcher(a.userInfo),
		),
		a.authorizer,
	)
	for _, m := range a.modules {
		if m != nil {
			m.RegisterRoutes(router)
		}
	}
}

// Start initializes runtime module state (such as payment metadata tables)
// and launches background workers bound to ctx.
func (a *App) Start(ctx context.Context) {
	if a == nil {
		return
	}
	if a.paymentsMod != nil {
		if paySvc := a.paymentsMod.Service(); paySvc != nil {
			if err := paySvc.EnsureTables(ctx); err != nil {
				log.Println("Warning: failed to initialize payment metadata tables:", err)
			}
		}
	}
	if a.webhooksMod != nil {
		a.webhooksMod.StartWorkers(ctx, 4)
	}
}

// Close releases event subscriptions and module resources in reverse setup order.
func (a *App) Close() {
	if a == nil {
		return
	}
	for i := len(a.closers) - 1; i >= 0; i-- {
		if a.closers[i] != nil {
			a.closers[i]()
		}
	}
}
