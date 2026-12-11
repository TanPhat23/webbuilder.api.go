package collab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"my-go-app/internal/models"

	"github.com/lucsky/cuid"
	"gorm.io/gorm"
)

// ErrNotificationNotFound is returned when a notification does not exist for the caller.
var ErrNotificationNotFound = errors.New("notification not found")

const defaultNotificationLimit = 50

// NotificationRepository defines persistence operations for user notifications.
type NotificationRepository interface {
	ListForUser(ctx context.Context, userID string, filter models.NotificationFilter) (*models.NotificationList, error)
	SetRead(ctx context.Context, userID, notificationID string, read bool) (*models.Notification, error)
	MarkAllRead(ctx context.Context, userID string) error
	Create(ctx context.Context, n *models.Notification) error
}

type gormNotificationRepository struct {
	db *gorm.DB
}

// NewNotificationRepository constructs a GORM-backed NotificationRepository.
func NewNotificationRepository(db *gorm.DB) NotificationRepository {
	return &gormNotificationRepository{db: db}
}

func (r *gormNotificationRepository) forUser(userID string) gorm.ChainInterface[models.Notification] {
	return gorm.G[models.Notification](r.db).Where(`"UserId" = ?`, userID)
}

func (r *gormNotificationRepository) count(ctx context.Context, q gorm.ChainInterface[models.Notification]) (int64, error) {
	return q.Count(ctx, "*")
}

func (r *gormNotificationRepository) ListForUser(ctx context.Context, userID string, filter models.NotificationFilter) (*models.NotificationList, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}
	limit := filter.Limit
	if limit <= 0 || limit > defaultNotificationLimit {
		limit = defaultNotificationLimit
	}

	q := r.forUser(userID)
	switch filter.Filter {
	case "", "all":
	case "unread":
		q = q.Where(`"Read" = false`)
	default:
		q = q.Where(`"Type" = ?`, filter.Filter)
	}
	if s := strings.TrimSpace(filter.Search); s != "" {
		like := "%" + s + "%"
		q = q.Where(`("Title" ILIKE ? OR "Description" ILIKE ?)`, like, like)
	}

	list := &models.NotificationList{Notifications: []models.Notification{}}
	notifications, err := q.Order(`"CreatedAt" DESC`).Limit(limit).Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}

	list.Notifications = notifications

	// Timestamps are stored as UTC wall-clock (timestamp without time zone),
	// as Prisma wrote them; "today" is the server's local day, as before.
	y, m, d := time.Now().Date()
	startOfDay := time.Date(y, m, d, 0, 0, 0, 0, time.Local).UTC()

	counts := []struct {
		dst   *int64
		where string
		args  []any
	}{
		{&list.Stats.Total, "", nil},
		{&list.Stats.Unread, `"Read" = false`, nil},
		{&list.Stats.ReadToday, `"Read" = true AND "UpdatedAt" >= ?`, []any{startOfDay}},
		{&list.FilterCounts.Messages, `"Type" = ?`, []any{"message"}},
		{&list.FilterCounts.Followers, `"Type" = ?`, []any{"user"}},
		{&list.FilterCounts.Alerts, `"Type" = ?`, []any{"alert"}},
		{&list.FilterCounts.Updates, `"Type" = ?`, []any{"settings"}},
	}
	for _, c := range counts {
		q := r.forUser(userID)
		if c.where != "" {
			q = q.Where(c.where, c.args...)
		}
		n, err := r.count(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("count notifications: %w", err)
		}
		*c.dst = n
	}
	list.FilterCounts.All = list.Stats.Total
	list.FilterCounts.Unread = list.Stats.Unread
	return list, nil
}

func (r *gormNotificationRepository) SetRead(ctx context.Context, userID, notificationID string, read bool) (*models.Notification, error) {
	n, err := r.forUser(userID).Where(`"Id" = ?`, notificationID).First(ctx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get notification: %w", err)
	}
	n.Read = read
	n.UpdatedAt = time.Now().UTC()
	if err := r.db.WithContext(ctx).Model(&n).
		Updates(map[string]any{"Read": n.Read, "UpdatedAt": n.UpdatedAt}).Error; err != nil {
		return nil, fmt.Errorf("update notification: %w", err)
	}
	return &n, nil
}

func (r *gormNotificationRepository) MarkAllRead(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Model(&models.Notification{}).Where(`"UserId" = ?`, userID).Where(`"Read" = false`).
		Updates(map[string]any{"Read": true, "UpdatedAt": time.Now().UTC()}).Error
}

func (r *gormNotificationRepository) Create(ctx context.Context, n *models.Notification) error {
	if n.UserId == "" || n.Type == "" || n.Title == "" {
		return errors.New("userId, type and title are required")
	}
	if n.Id == "" {
		n.Id = cuid.New()
	}
	now := time.Now().UTC()
	n.CreatedAt, n.UpdatedAt = now, now
	return gorm.G[models.Notification](r.db).Create(ctx, n)
}
