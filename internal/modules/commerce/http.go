package commerce

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
)

const (
	maxOrderRequestBytes  = 256 << 10
	maxOrderRequestsPerApp = 25
)

// OrderService is the contract used by commerce HTTP handlers.
type OrderService interface {
	PlaceOrder(ctx context.Context, projectID string, sess appdata.Session, input PlaceOrderInput) (PlaceOrderResult, error)
}

// Handler serves public transactional commerce actions for published sites.
type Handler struct {
	svc      OrderService
	visitors httpx.SiteVisitorResolver
	limiter  *appdata.Limiter
}

// NewHandler constructs a commerce Handler; svc may be nil to answer 503.
func NewHandler(svc OrderService, projects httpx.PublicProjectGetter) *Handler {
	return &Handler{
		svc:      svc,
		visitors: httpx.SiteVisitorResolver{Projects: projects},
		limiter:  appdata.NewLimiter(maxOrderRequestsPerApp),
	}
}

// RegisterRoutes mounts the commerce action endpoints onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Public(fiber.MethodPost, "/public/projects/:projectId/app-data/actions/place-order", h.PlaceOrder)
}

func (h *Handler) PlaceOrder(c fiber.Ctx) error {
	if h.svc == nil {
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	projectID := c.Params("projectId")
	if len(c.Body()) > maxOrderRequestBytes {
		return utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request is too large"})
	}
	var sess appdata.Session
	visitor, presented := h.visitors.Resolve(c, projectID)
	if presented && visitor == nil {
		return utils.SendJSON(c, fiber.StatusUnauthorized, fiber.Map{"error": "Your session is not valid. Please sign in again."})
	}
	if visitor != nil {
		sess = appdata.Session{UserID: visitor.UserID, Roles: visitor.Roles}
	}
	release, ok := h.limiter.Acquire(projectID)
	if !ok {
		c.Set("Retry-After", "1")
		return utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "This site is busy, please try again in a moment"})
	}
	defer release()

	var input PlaceOrderInput
	if err := c.Bind().Body(&input); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	res, err := h.svc.PlaceOrder(c.RequestCtx(), projectID, sess, input)
	if err != nil {
		return writeCommerceError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, res)
}

func writeCommerceError(c fiber.Ctx, err error) error {
	var stockErr *StockError
	switch {
	case errors.As(err, &stockErr):
		return utils.SendJSON(c, fiber.StatusConflict, fiber.Map{
			"code": "insufficient_stock", "error": stockErr.Error(), "productId": stockErr.ProductID, "available": stockErr.Available, "requested": stockErr.Requested,
		})
	case errors.Is(err, ErrInvalidAction), errors.Is(err, payments.ErrPaymentNotConfigured), errors.Is(err, payments.ErrInvalidConfig):
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": err.Error()})
	case errors.Is(err, payments.ErrEncryptionUnavailable):
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": err.Error()})
	case errors.Is(err, payments.ErrPaymentProvider):
		return utils.SendJSON(c, fiber.StatusBadGateway, fiber.Map{"error": err.Error()})
	case errors.Is(err, ErrProductNotFound):
		return utils.SendJSON(c, fiber.StatusNotFound, fiber.Map{"error": err.Error()})
	}
	if status, body, ok := appdata.MapError(err); ok {
		return utils.SendJSON(c, status, body)
	}
	log.Printf("commerce: request %s failed: %v", utils.RequestID(c), err)
	return utils.SendJSON(c, fiber.StatusInternalServerError, fiber.Map{"error": "Something went wrong with the app database"})
}
