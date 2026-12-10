package routes

import (
	"context"
	"my-go-app/internal/authz"
	"my-go-app/internal/handlers"
	wsentity "my-go-app/internal/realtime/delivery/ws/entity"
	domainEntity "my-go-app/internal/realtime/domain/entity"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

type redisCommentBroadcaster struct {
	rdb *redis.Client
}

func (b *redisCommentBroadcaster) PublishProjectComment(ctx context.Context, projectID string, event services.CommentBroadcastEvent) {
	if b == nil || b.rdb == nil {
		return
	}
	_ = wsentity.PublishProjectEvent(ctx, b.rdb, projectID, event.PageID, domainEntity.MessageType(event.Type), event)
}

func RegisterCommentThreads(group fiber.Router, repos *repositories.Repositories, redisClient *redis.Client) {
	var broadcaster services.CommentBroadcaster
	if redisClient != nil {
		broadcaster = &redisCommentBroadcaster{rdb: redisClient}
	}

	svc := services.NewCommentThreadService(
		repos.CommentThreadRepository,
		repos.PageRepository,
		repos.ProjectRepository,
		broadcaster,
	)
	handler := handlers.NewCommentThreadHandler(svc)
	authorizer := services.NewProjectAuthorizer(repos.ProjectRepository)

	group.Get("/projects/:projectId/comments", authorizer.RequireProjectPermission("projectId", authz.PermCommentView), handler.ListByProject)
	group.Post("/projects/:projectId/comments", authorizer.RequireProjectPermission("projectId", authz.PermCommentCreate), handler.CreateThread)
	group.Get("/comment-threads/:threadId", handler.GetThread)
	group.Patch("/comment-threads/:threadId", handler.UpdateThread)
	group.Delete("/comment-threads/:threadId", handler.DeleteThread)
	group.Post("/comment-threads/:threadId/messages", handler.AddMessage)
	group.Patch("/comment-messages/:messageId", handler.UpdateMessage)
	group.Delete("/comment-messages/:messageId", handler.DeleteMessage)
}
