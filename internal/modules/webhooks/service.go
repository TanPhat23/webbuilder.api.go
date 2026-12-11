package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lucsky/cuid"
	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/events"
)

const (
	maxWebhookAttempts      = 3
	maxWebhookResponseBytes = 2048
)

var webhookRetryBackoffs = []time.Duration{
	5 * time.Second,
	30 * time.Second,
	120 * time.Second,
}

// ProjectAccessGetter resolves a user's role and permissions on a project.
type ProjectAccessGetter interface {
	GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

// ContentTypeGetter looks up CMS content types for webhook validation and payload enrichment.
type ContentTypeGetter interface {
	GetByID(ctx context.Context, id string) (*models.ContentType, error)
	GetByProjectAndSlugOrID(ctx context.Context, projectID, slugOrID string) (*models.ContentType, error)
}

// ContentItemGetter loads a CMS content item when building event-bus webhook payloads.
type ContentItemGetter interface {
	GetByID(ctx context.Context, id string) (*models.ContentItem, error)
}

// WebhookService is the contract used by webhook HTTP handlers.
type WebhookService interface {
	ListByProjectForUser(ctx context.Context, projectID, userID string) ([]WebhookResponse, error)
	CreateForUser(ctx context.Context, projectID, userID string, req *CreateWebhookRequest) (*WebhookResponse, error)
	UpdateForUser(ctx context.Context, projectID, webhookID, userID string, req *UpdateWebhookRequest) (*WebhookResponse, error)
	DeleteForUser(ctx context.Context, projectID, webhookID, userID string) error
	ListDeliveriesForUser(ctx context.Context, projectID, webhookID, userID string, limit int) ([]models.WebhookDelivery, error)
	SendTestWebhookForUser(ctx context.Context, projectID, webhookID, userID string) (*models.WebhookDelivery, error)
}

// SignWebhookPayload computes the HMAC-SHA256 signature header for a webhook delivery.
func SignWebhookPayload(secret string, timestamp int64, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func generateWebhookSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "whsec_" + hex.EncodeToString(buf), nil
}

// FlattenContentItem turns a ContentItem and its preloaded field values into a flat webhook payload map.
func FlattenContentItem(item *models.ContentItem) map[string]any {
	flattened := map[string]any{
		"contentTypeId": item.ContentTypeId,
		"createdAt":     item.CreatedAt,
		"id":            item.Id,
		"published":     item.Published,
		"slug":          item.Slug,
		"title":         item.Title,
		"updatedAt":     item.UpdatedAt,
	}
	if item.SiteUserId != nil && *item.SiteUserId != "" {
		flattened["siteUserId"] = *item.SiteUserId
	}
	for _, fv := range item.FieldValues {
		if fv.Field != nil && fv.Field.Name != "" {
			flattened[fv.Field.Name] = fv.Value
		}
	}
	return flattened
}

type projectAccessLookup struct {
	projects ProjectAccessGetter
}

func (l *projectAccessLookup) LookupProjectAccess(ctx context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if l.projects == nil {
		return nil, errors.New("project repository is not configured")
	}
	access, err := l.projects.GetAccess(ctx, projectID, userID)
	if err != nil {
		if errors.Is(err, authz.ErrNotFound) || errors.Is(err, gorm.ErrRecordNotFound) || strings.Contains(err.Error(), "project not found") {
			return nil, authz.ErrNotFound
		}
		if errors.Is(err, authz.ErrForbidden) || strings.Contains(err.Error(), "unauthorized") {
			return nil, authz.ErrForbidden
		}
		return nil, err
	}
	if access == nil {
		return nil, authz.ErrNotFound
	}
	role := authz.Role(access.Role)
	perms := access.Permissions
	if len(perms) == 0 {
		perms = authz.PermissionsForRole(role)
	}
	return &authz.SubjectAccess{
		UserID:         userID,
		ProjectID:      projectID,
		Role:           role,
		IsOwner:        access.IsOwner,
		IsCollaborator: access.IsCollaborator,
		Permissions:    perms,
	}, nil
}

func authorizeProjectPerm(ctx context.Context, projects ProjectAccessGetter, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return authz.NewAuthorizer(&projectAccessLookup{projects: projects}).Authorize(ctx, projectID, userID, perm)
}

// Service manages project webhooks, event emissions, and outbound HTTP deliveries with retries.
type Service struct {
	webhookRepo     Repository
	projectRepo     ProjectAccessGetter
	contentTypeRepo ContentTypeGetter
	contentItemRepo ContentItemGetter
	httpClient      *http.Client
	allowLocal      bool
	queue           chan string
	now             func() time.Time
}

// ValidateWebhookEnv refuses ALLOW_LOCAL_WEBHOOKS=true in production environments.
func ValidateWebhookEnv() error {
	if strings.EqualFold(os.Getenv("ALLOW_LOCAL_WEBHOOKS"), "true") {
		env := strings.ToLower(strings.TrimSpace(os.Getenv("ENV")))
		if env == "production" || env == "prod" {
			return errors.New("ALLOW_LOCAL_WEBHOOKS cannot be enabled when ENV is production")
		}
	}
	return nil
}

func envAllowLocal() bool {
	allowLocal := strings.EqualFold(os.Getenv("ALLOW_LOCAL_WEBHOOKS"), "true")
	if err := ValidateWebhookEnv(); err != nil {
		log.Printf("WARNING: %v; disabling local webhooks", err)
		return false
	}
	return allowLocal
}

// NewService constructs a webhook Service using environment-driven SSRF settings.
func NewService(
	webhookRepo Repository,
	projectRepo ProjectAccessGetter,
	contentTypeRepo ContentTypeGetter,
) *Service {
	return NewServiceWithOptions(webhookRepo, projectRepo, contentTypeRepo, envAllowLocal(), 10*time.Second)
}

// NewServiceWithOptions constructs a webhook Service with explicit SSRF and timeout settings.
func NewServiceWithOptions(
	webhookRepo Repository,
	projectRepo ProjectAccessGetter,
	contentTypeRepo ContentTypeGetter,
	allowLocal bool,
	timeout time.Duration,
) *Service {
	return &Service{
		webhookRepo:     webhookRepo,
		projectRepo:     projectRepo,
		contentTypeRepo: contentTypeRepo,
		httpClient:      newWebhookHTTPClient(allowLocal, timeout),
		allowLocal:      allowLocal,
		queue:           make(chan string, 256),
		now:             time.Now,
	}
}

// WithContentItems configures optional content item lookups for events.ItemMutated handling.
func (s *Service) WithContentItems(contentItemRepo ContentItemGetter) *Service {
	s.contentItemRepo = contentItemRepo
	return s
}

// SubscribeItemMutated subscribes svc to events.ItemMutated on bus.
func SubscribeItemMutated(bus *events.Bus, svc *Service) func() {
	if bus == nil || svc == nil {
		return func() {}
	}
	return events.Subscribe(bus, svc.HandleItemMutated)
}

// HandleItemMutated translates an events.ItemMutated event into outbound webhook deliveries.
func (s *Service) HandleItemMutated(ctx context.Context, ev events.ItemMutated) error {
	event, ok := normalizeItemMutatedAction(ev.Action)
	if !ok || s == nil || s.webhookRepo == nil || ev.ProjectID == "" || ev.ContentTypeID == "" {
		return nil
	}

	var ct *models.ContentType
	if s.contentTypeRepo != nil {
		if loaded, err := s.contentTypeRepo.GetByID(ctx, ev.ContentTypeID); err == nil && loaded != nil {
			ct = loaded
		}
	}
	if ct == nil {
		ct = &models.ContentType{Id: ev.ContentTypeID}
	}

	var item *models.ContentItem
	if event != models.WebhookEventItemDeleted && s.contentItemRepo != nil && ev.ItemID != "" {
		if loaded, err := s.contentItemRepo.GetByID(ctx, ev.ItemID); err == nil && loaded != nil {
			item = loaded
		}
	}
	if item == nil {
		if ev.ItemID == "" {
			return nil
		}
		item = &models.ContentItem{
			Id:            ev.ItemID,
			ContentTypeId: ev.ContentTypeID,
		}
	}

	s.EmitItemEvent(ctx, ev.ProjectID, ct, event, item)
	return nil
}

func normalizeItemMutatedAction(action string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "created", models.WebhookEventItemCreated:
		return models.WebhookEventItemCreated, true
	case "updated", models.WebhookEventItemUpdated:
		return models.WebhookEventItemUpdated, true
	case "deleted", models.WebhookEventItemDeleted:
		return models.WebhookEventItemDeleted, true
	default:
		return "", false
	}
}

// StartWorkers launches background webhook delivery workers and the DB retry poller.
func (s *Service) StartWorkers(ctx context.Context, workerCount int) {
	if workerCount <= 0 {
		workerCount = 4
	}
	for i := 0; i < workerCount; i++ {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case deliveryID := <-s.queue:
					_ = s.DeliverByID(context.Background(), deliveryID)
				}
			}
		}()
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.processPendingRetries(ctx)
			}
		}
	}()
}

func (s *Service) processPendingRetries(ctx context.Context) {
	if s.webhookRepo == nil {
		return
	}
	pending, err := s.webhookRepo.ListPendingRetries(ctx, s.now(), 20)
	if err != nil {
		return
	}
	for _, d := range pending {
		_ = s.DeliverByID(ctx, d.Id)
	}
}

func (s *Service) ListByProjectForUser(ctx context.Context, projectID, userID string) ([]WebhookResponse, error) {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSView); err != nil {
		return nil, err
	}
	webhooks, err := s.webhookRepo.ListByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]WebhookResponse, 0, len(webhooks))
	for _, wh := range webhooks {
		out = append(out, ToWebhookResponse(wh, false))
	}
	return out, nil
}

func (s *Service) CreateForUser(ctx context.Context, projectID, userID string, req *CreateWebhookRequest) (*WebhookResponse, error) {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSEdit); err != nil {
		return nil, err
	}
	if err := ValidateWebhookURL(req.Url, s.allowLocal); err != nil {
		return nil, err
	}
	if err := validateWebhookEvents(req.Events); err != nil {
		return nil, err
	}

	var contentTypeID *string
	if req.ContentTypeId != nil && strings.TrimSpace(*req.ContentTypeId) != "" && s.contentTypeRepo != nil {
		ct, err := s.contentTypeRepo.GetByProjectAndSlugOrID(ctx, projectID, strings.TrimSpace(*req.ContentTypeId))
		if err != nil {
			return nil, err
		}
		idCopy := ct.Id
		contentTypeID = &idCopy
	}

	secret, err := generateWebhookSecret()
	if err != nil {
		return nil, fmt.Errorf("failed to generate webhook secret: %w", err)
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	wh := &models.ProjectWebhook{
		Id:            cuid.New(),
		ProjectId:     projectID,
		ContentTypeId: contentTypeID,
		Name:          strings.TrimSpace(req.Name),
		Url:           strings.TrimSpace(req.Url),
		Secret:        secret,
		Events:        models.StringSlice(req.Events),
		Enabled:       enabled,
	}
	created, err := s.webhookRepo.Create(ctx, wh)
	if err != nil {
		return nil, err
	}
	resp := ToWebhookResponse(*created, true)
	return &resp, nil
}

func (s *Service) UpdateForUser(ctx context.Context, projectID, webhookID, userID string, req *UpdateWebhookRequest) (*WebhookResponse, error) {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSEdit); err != nil {
		return nil, err
	}
	existing, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		return nil, err
	}
	if existing.ProjectId != projectID {
		return nil, ErrWebhookNotFound
	}

	updates := map[string]any{}
	if req.Name != nil {
		updates["Name"] = strings.TrimSpace(*req.Name)
	}
	if req.Url != nil {
		if err := ValidateWebhookURL(*req.Url, s.allowLocal); err != nil {
			return nil, err
		}
		updates["Url"] = strings.TrimSpace(*req.Url)
	}
	if req.Events != nil {
		if err := validateWebhookEvents(*req.Events); err != nil {
			return nil, err
		}
		updates["Events"] = models.StringSlice(*req.Events)
	}
	if req.Enabled != nil {
		updates["Enabled"] = *req.Enabled
	}
	if req.ContentTypeId != nil {
		trimmed := strings.TrimSpace(*req.ContentTypeId)
		if trimmed == "" {
			updates["ContentTypeId"] = nil
		} else if s.contentTypeRepo != nil {
			ct, err := s.contentTypeRepo.GetByProjectAndSlugOrID(ctx, projectID, trimmed)
			if err != nil {
				return nil, err
			}
			updates["ContentTypeId"] = ct.Id
		}
	}
	if len(updates) == 0 {
		return nil, errors.New("at least one field must be updated")
	}

	updated, err := s.webhookRepo.Update(ctx, webhookID, updates)
	if err != nil {
		return nil, err
	}
	resp := ToWebhookResponse(*updated, false)
	return &resp, nil
}

func (s *Service) DeleteForUser(ctx context.Context, projectID, webhookID, userID string) error {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSEdit); err != nil {
		return err
	}
	existing, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		return err
	}
	if existing.ProjectId != projectID {
		return ErrWebhookNotFound
	}
	return s.webhookRepo.Delete(ctx, webhookID)
}

func (s *Service) ListDeliveriesForUser(ctx context.Context, projectID, webhookID, userID string, limit int) ([]models.WebhookDelivery, error) {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSView); err != nil {
		return nil, err
	}
	existing, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		return nil, err
	}
	if existing.ProjectId != projectID {
		return nil, ErrWebhookNotFound
	}
	return s.webhookRepo.ListDeliveriesByWebhook(ctx, webhookID, limit)
}

func (s *Service) SendTestWebhookForUser(ctx context.Context, projectID, webhookID, userID string) (*models.WebhookDelivery, error) {
	if _, err := authorizeProjectPerm(ctx, s.projectRepo, projectID, userID, authz.PermCMSEdit); err != nil {
		return nil, err
	}
	wh, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		return nil, err
	}
	if wh.ProjectId != projectID {
		return nil, ErrWebhookNotFound
	}

	deliveryID := cuid.New()
	payloadMap := map[string]any{
		"id":        deliveryID,
		"event":     models.WebhookEventTest,
		"timestamp": s.now().UTC().Format(time.RFC3339),
		"projectId": projectID,
		"test":      true,
	}
	raw, err := json.Marshal(payloadMap)
	if err != nil {
		return nil, err
	}
	delivery := &models.WebhookDelivery{
		Id:        deliveryID,
		WebhookId: wh.Id,
		ProjectId: projectID,
		Event:     models.WebhookEventTest,
		Payload:   raw,
		Status:    models.WebhookDeliveryStatusPending,
	}
	created, err := s.webhookRepo.CreateDelivery(ctx, delivery)
	if err != nil {
		return nil, err
	}
	_ = s.DeliverByID(ctx, created.Id)
	latest, err := s.webhookRepo.GetDeliveryByID(ctx, created.Id)
	if err != nil {
		return created, nil
	}
	return latest, nil
}

// EmitItemEvent enqueues outbound webhook deliveries for all enabled project webhooks subscribed to event.
func (s *Service) EmitItemEvent(ctx context.Context, projectID string, ct *models.ContentType, event string, item *models.ContentItem) {
	if s.webhookRepo == nil || ct == nil || item == nil || projectID == "" {
		return
	}
	webhooks, err := s.webhookRepo.ListMatchingForEvent(ctx, projectID, ct.Id, event)
	if err != nil || len(webhooks) == 0 {
		return
	}

	flattened := FlattenContentItem(item)
	for _, wh := range webhooks {
		deliveryID := cuid.New()
		payloadMap := map[string]any{
			"id":        deliveryID,
			"event":     event,
			"timestamp": s.now().UTC().Format(time.RFC3339),
			"projectId": projectID,
			"collection": map[string]any{
				"id":   ct.Id,
				"slug": ct.Slug,
				"name": ct.Name,
			},
			"item": flattened,
		}
		raw, err := json.Marshal(payloadMap)
		if err != nil {
			continue
		}
		delivery := &models.WebhookDelivery{
			Id:        deliveryID,
			WebhookId: wh.Id,
			ProjectId: projectID,
			Event:     event,
			Payload:   raw,
			Status:    models.WebhookDeliveryStatusPending,
		}
		created, err := s.webhookRepo.CreateDelivery(ctx, delivery)
		if err != nil {
			continue
		}
		select {
		case s.queue <- created.Id:
		default:
			// Queue is full; leave pending in DB for the retry poller instead of spawning unbounded goroutines.
			next := s.now()
			_ = s.webhookRepo.UpdateDelivery(ctx, created.Id, map[string]any{
				"NextRetryAt": next,
			})
		}
	}
}

// DeliverByID performs a single signed HTTP delivery attempt and records its outcome or retry schedule.
func (s *Service) DeliverByID(ctx context.Context, deliveryID string) error {
	delivery, err := s.webhookRepo.GetDeliveryByID(ctx, deliveryID)
	if err != nil {
		return err
	}
	wh, err := s.webhookRepo.GetByID(ctx, delivery.WebhookId)
	if err != nil {
		return err
	}

	attempt := delivery.Attempts + 1
	now := s.now()
	ts := now.Unix()
	sig := SignWebhookPayload(wh.Secret, ts, delivery.Payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.Url, bytes.NewReader(delivery.Payload))
	if err != nil {
		return s.recordDeliveryFailure(ctx, delivery.Id, attempt, nil, "", err.Error(), false)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "WebBuilder-Webhooks/1.0")
	req.Header.Set("X-WebBuilder-Event", delivery.Event)
	req.Header.Set("X-WebBuilder-Delivery-Id", delivery.Id)
	req.Header.Set("X-WebBuilder-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-WebBuilder-Signature", sig)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return s.recordDeliveryFailure(ctx, delivery.Id, attempt, nil, "", err.Error(), true)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxWebhookResponseBytes))
	bodyStr := string(bodyBytes)
	statusCode := resp.StatusCode

	if statusCode >= 200 && statusCode < 300 {
		completed := s.now()
		return s.webhookRepo.UpdateDelivery(ctx, delivery.Id, map[string]any{
			"Status":       models.WebhookDeliveryStatusSucceeded,
			"HttpStatus":   statusCode,
			"ResponseBody": bodyStr,
			"ErrorMessage": nil,
			"Attempts":     attempt,
			"NextRetryAt":  nil,
			"CompletedAt":  completed,
		})
	}

	retryable := statusCode >= 500 || statusCode == http.StatusTooManyRequests
	return s.recordDeliveryFailure(ctx, delivery.Id, attempt, &statusCode, bodyStr, fmt.Sprintf("HTTP %d", statusCode), retryable)
}

func (s *Service) recordDeliveryFailure(ctx context.Context, deliveryID string, attempt int, httpStatus *int, responseBody, errMsg string, retryable bool) error {
	now := s.now()
	updates := map[string]any{
		"Attempts":     attempt,
		"HttpStatus":   httpStatus,
		"ResponseBody": responseBody,
		"ErrorMessage": errMsg,
	}
	if retryable && attempt < maxWebhookAttempts {
		idx := attempt - 1
		if idx >= len(webhookRetryBackoffs) {
			idx = len(webhookRetryBackoffs) - 1
		}
		next := now.Add(webhookRetryBackoffs[idx])
		updates["Status"] = models.WebhookDeliveryStatusPending
		updates["NextRetryAt"] = next
	} else {
		updates["Status"] = models.WebhookDeliveryStatusFailed
		updates["NextRetryAt"] = nil
		updates["CompletedAt"] = now
	}
	return s.webhookRepo.UpdateDelivery(ctx, deliveryID, updates)
}

func validateWebhookEvents(evts []string) error {
	if len(evts) == 0 {
		return errors.New("at least one webhook event is required")
	}
	for _, ev := range evts {
		if !models.IsValidWebhookEvent(ev) {
			return fmt.Errorf("invalid webhook event %q", ev)
		}
	}
	return nil
}
