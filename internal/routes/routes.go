package routes

import (
	"context"
	"encoding/json"

	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/commerce"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"
	"my-go-app/pkg/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

const rbacSyncChannel = "rbac:access:changed"

// Module mounts routes onto an httpx.Router.
type Module interface {
	RegisterRoutes(r *httpx.Router)
}

func publishAccessChange(rdb *redis.Client) func(projectID, userID string) {
	if rdb == nil {
		return nil
	}
	return func(projectID, userID string) {
		payload, err := json.Marshal(struct {
			ProjectID string `json:"projectId"`
			UserID    string `json:"userId"`
		}{ProjectID: projectID, UserID: userID})
		if err != nil {
			return
		}
		_ = rdb.Publish(context.Background(), rbacSyncChannel, payload).Err()
	}
}

func Register(app *fiber.App, repos *repositories.Repositories, storage services.ObjectStorage, invitationService *services.InvitationService, redisClient *redis.Client, modules ...Module) {
	api := app.Group("/api/v1")
	authorizer := services.NewProjectAuthorizer(repos.ProjectRepository)
	router := httpx.NewRouter(api, middleware.NewAuthenticate(repos.AgentTokenRepository), authorizer)

	publicGroup := router.PublicFiberRouter()
	privateGroup := router.PrivateFiberRouter()

	onAccessChanged := publishAccessChange(redisClient)

	var webhookService *services.WebhookService
	var itemEmitter services.ItemEventEmitter
	if repos.WebhookRepository != nil {
		webhookService = services.NewWebhookService(repos.WebhookRepository, repos.ProjectRepository, repos.ContentTypeRepository)
		webhookService.StartWorkers(context.Background(), 4)
		itemEmitter = webhookService
	}

	RegisterElements(publicGroup, privateGroup, repos, redisClient)
	RegisterPages(publicGroup, privateGroup, repos, redisClient)
	RegisterProjects(publicGroup, privateGroup, repos, onAccessChanged)
	RegisterProjectWSTickets(privateGroup, repos, redisClient)
	RegisterPreviewTickets(publicGroup, privateGroup, repos, redisClient)
	RegisterContent(publicGroup, privateGroup, repos, itemEmitter)
	if webhookService != nil {
		RegisterWebhooks(privateGroup, repos, webhookService)
	}

	RegisterAgentTokens(privateGroup, repos)
	RegisterSnapshots(privateGroup, repos)
	RegisterImages(publicGroup, privateGroup, repos, storage)
	RegisterFigma(privateGroup, repos, storage)
	RegisterCustomElements(privateGroup, repos)
	RegisterInvitations(privateGroup, invitationService)
	RegisterCollaborators(privateGroup, repos, onAccessChanged)
	RegisterCommentThreads(privateGroup, repos, redisClient)
	RegisterUsers(privateGroup, repos)
	RegisterWorkflows(privateGroup, repos)
	RegisterNotifications(privateGroup, repos)

	// Mount modular monolith modules; when none are passed (e.g. legacy route tests),
	// mount the appdata/payments/commerce modules in disabled (503) mode so route tables stay complete.
	if len(modules) == 0 {
		modules = []Module{
			appdata.New(appdata.Deps{Projects: repos.ProjectRepository}),
			payments.New(payments.Deps{}),
			commerce.New(commerce.Deps{Projects: repos.ProjectRepository}),
		}
	}
	for _, m := range modules {
		if m != nil {
			m.RegisterRoutes(router)
		}
	}
}
