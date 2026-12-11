package payments

import (
	"context"
	"errors"
	"log"
	"sync"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

const (
	maxWebhookRequestBytes  = 256 << 10
	maxWebhookRequestsPerApp = 25
)

// PaymentService is the contract used by payments HTTP handlers.
type PaymentService interface {
	GetPayOSStatus(ctx context.Context, projectID string) (PayOSStatus, error)
	SavePayOSConfig(ctx context.Context, projectID string, cfg PayOSConfig) (PayOSStatus, error)
	DeletePayOSConfig(ctx context.Context, projectID string) error
	HandlePayOSWebhook(ctx context.Context, projectID string, rawPayload []byte) (WebhookResult, error)
}

type webhookLimiter struct {
	max  int
	mu   sync.Mutex
	busy map[string]int
}

func newWebhookLimiter(max int) *webhookLimiter {
	return &webhookLimiter{max: max, busy: map[string]int{}}
}

func (l *webhookLimiter) acquire(projectID string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[projectID] >= l.max {
		return nil, false
	}
	l.busy[projectID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.busy[projectID]--; l.busy[projectID] <= 0 {
				delete(l.busy, projectID)
			}
		})
	}, true
}

// Handler serves builder payment integration routes and public webhook callbacks.
type Handler struct {
	svc     PaymentService // nil when no app database is configured
	limiter *webhookLimiter
}

// NewHandler constructs a payments Handler; svc may be nil to answer 503.
func NewHandler(svc PaymentService) *Handler {
	return &Handler{
		svc:     svc,
		limiter: newWebhookLimiter(maxWebhookRequestsPerApp),
	}
}

// RegisterRoutes mounts builder config routes and public webhook routes onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	base := "/projects/:projectid/app-data/integrations/payos"
	r.Project(fiber.MethodGet, base, "projectid", authz.PermCMSView, h.GetPayOSConfig)
	r.Project(fiber.MethodPut, base, "projectid", authz.PermCMSEdit, h.SavePayOSConfig)
	r.Project(fiber.MethodDelete, base, "projectid", authz.PermCMSEdit, h.DeletePayOSConfig)

	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/webhooks/payos", h.PayOSWebhook)
}

func (h *Handler) ready(c fiber.Ctx) (bool, error) {
	if _, err := utils.RequireUserID(c); err != nil {
		return false, err
	}
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	return true, nil
}

func (h *Handler) GetPayOSConfig(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	status, err := h.svc.GetPayOSStatus(c.RequestCtx(), c.Params("projectid"))
	if err != nil {
		return writePaymentError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, status)
}

func (h *Handler) SavePayOSConfig(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	var cfg PayOSConfig
	if err := c.Bind().Body(&cfg); err != nil {
		return err
	}
	status, err := h.svc.SavePayOSConfig(c.RequestCtx(), c.Params("projectid"), cfg)
	if err != nil {
		return writePaymentError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, status)
}

func (h *Handler) DeletePayOSConfig(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	if err := h.svc.DeletePayOSConfig(c.RequestCtx(), c.Params("projectid")); err != nil {
		return writePaymentError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *Handler) PayOSWebhook(c fiber.Ctx) error {
	if h.svc == nil {
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	projectID := c.Params("projectId")
	if len(c.Body()) > maxWebhookRequestBytes {
		return utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request is too large"})
	}
	release, ok := h.limiter.acquire(projectID)
	if !ok {
		c.Set("Retry-After", "1")
		return utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "This site is busy, please try again in a moment"})
	}
	defer release()

	res, err := h.svc.HandlePayOSWebhook(c.RequestCtx(), projectID, c.Body())
	if err != nil {
		return writePaymentError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, res)
}

func writePaymentError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrInvalidConfig), errors.Is(err, ErrPaymentNotConfigured), errors.Is(err, ErrInvalidWebhook):
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
	case errors.Is(err, ErrEncryptionUnavailable):
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": err.Error()})
	case errors.Is(err, ErrPaymentProvider):
		return utils.SendJSON(c, fiber.StatusBadGateway, fiber.Map{"error": err.Error()})
	}
	log.Printf("payments: request %s failed: %v", utils.RequestID(c), err)
	return utils.SendJSON(c, fiber.StatusInternalServerError, fiber.Map{"error": "Something went wrong with payment processing"})
}
