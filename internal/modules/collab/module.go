package collab

import (
	"context"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	wsentity "my-go-app/internal/realtime/delivery/ws/entity"
	domainEntity "my-go-app/internal/realtime/domain/entity"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Deps configures the collab module. DB may be nil in route-wiring tests;
// HTTP routes still mount and answer 503.
type Deps struct {
	DB          *gorm.DB
	Pages       PageGetter
	Authorizer  *authz.Authorizer
	Redis       *redis.Client
	Broadcaster CommentBroadcaster
}

type redisCommentBroadcaster struct {
	rdb *redis.Client
}

func (b *redisCommentBroadcaster) PublishProjectComment(ctx context.Context, projectID string, event CommentBroadcastEvent) {
	if b == nil || b.rdb == nil {
		return
	}
	_ = wsentity.PublishProjectEvent(ctx, b.rdb, projectID, event.PageID, domainEntity.MessageType(event.Type), event)
}

// Module owns comment threads and user notifications.
type Module struct {
	commentSvc          *CommentThreadService
	commentHandler      *CommentHandler
	notificationRepo    NotificationRepository
	notificationHandler *NotificationHandler
}

// New constructs the collab Module.
func New(deps Deps) *Module {
	var authorizer ProjectAuthorizer
	if deps.Authorizer != nil {
		authorizer = deps.Authorizer
	}

	broadcaster := deps.Broadcaster
	if broadcaster == nil && deps.Redis != nil {
		broadcaster = &redisCommentBroadcaster{rdb: deps.Redis}
	}

	var commentSvc *CommentThreadService
	var handlerCommentSvc CommentService
	var notificationRepo NotificationRepository

	if deps.DB != nil {
		commentRepo := NewCommentThreadRepository(deps.DB)
		commentSvc = NewCommentThreadService(commentRepo, deps.Pages, authorizer, broadcaster)
		handlerCommentSvc = commentSvc
		notificationRepo = NewNotificationRepository(deps.DB)
	}

	return &Module{
		commentSvc:          commentSvc,
		commentHandler:      NewCommentHandler(handlerCommentSvc),
		notificationRepo:    notificationRepo,
		notificationHandler: NewNotificationHandler(notificationRepo),
	}
}

// Comments returns the underlying *CommentThreadService (or nil when DB is nil).
func (m *Module) Comments() *CommentThreadService {
	if m == nil {
		return nil
	}
	return m.commentSvc
}

// Notifications returns the underlying NotificationRepository (or nil when DB is nil).
func (m *Module) Notifications() NotificationRepository {
	if m == nil {
		return nil
	}
	return m.notificationRepo
}

// RegisterRoutes mounts comment thread and notification HTTP endpoints on r.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	if m == nil || r == nil {
		return
	}
	m.commentHandler.RegisterRoutes(r)
	m.notificationHandler.RegisterRoutes(r)
}
