package handlers

import (
	"my-go-app/internal/appdata"
	"my-go-app/internal/repositories"
	"my-go-app/pkg/utils"
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// maxVisitorRequestBytes bounds a visitor's request body; an app's own rows are small.
const maxVisitorRequestBytes = 256 << 10

// maxVisitorRequestsPerApp is how many requests one app may have in flight at once.
const maxVisitorRequestsPerApp = 25

// AppDataPublicHandler serves a published site's visitors. It never acts as a builder: what a
// visitor can do is decided by the row-level security policies generated from the table's access
// rules, whatever the request says.
type AppDataPublicHandler struct {
	svc      AppDataService
	visitors siteVisitorResolver
	limiter  *appdata.Limiter
}

func NewAppDataPublicHandler(svc AppDataService, projectRepo repositories.ProjectRepositoryInterface) *AppDataPublicHandler {
	return &AppDataPublicHandler{
		svc:      svc,
		visitors: siteVisitorResolver{projectRepo: projectRepo},
		limiter:  appdata.NewLimiter(maxVisitorRequestsPerApp),
	}
}

// session identifies the visitor, or answers the request itself (and reports done) when it
// cannot go on.
func (h *AppDataPublicHandler) begin(c fiber.Ctx) (sess appdata.Session, projectID string, release func(), done bool, err error) {
	if h.svc == nil {
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	projectID = c.Params("projectId")
	if len(c.Body()) > maxVisitorRequestBytes {
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request is too large"})
	}
	visitor, presented := h.visitors.resolve(c, projectID)
	if presented && visitor == nil {
		// Credentials that do not check out are an error, not an anonymous request: treating an
		// expired token as "signed out" would make rows silently vanish from the site.
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusUnauthorized, fiber.Map{"error": "Your session is not valid. Please sign in again."})
	}
	if visitor != nil {
		sess = appdata.Session{UserID: visitor.UserID, Roles: visitor.Roles}
	}
	rel, ok := h.limiter.Acquire(projectID)
	if !ok {
		c.Set("Retry-After", "1")
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "This site is busy, please try again in a moment"})
	}
	return sess, projectID, rel, false, nil
}

func (h *AppDataPublicHandler) Query(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	var q appdata.Query
	if err := c.Bind().Body(&q); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	res, err := h.svc.Query(c.RequestCtx(), projectID, sess, q)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"rows": res.Rows, "total": res.Total})
}

func (h *AppDataPublicHandler) InsertRow(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	var values map[string]any
	if err := c.Bind().Body(&values); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	row, err := h.svc.Insert(c.RequestCtx(), projectID, sess, c.Params("table"), values)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, row)
}

func (h *AppDataPublicHandler) UpdateRow(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	var values map[string]any
	if err := c.Bind().Body(&values); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	row, err := h.svc.Update(c.RequestCtx(), projectID, sess, c.Params("table"), c.Params("id"), values)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, row)
}

func (h *AppDataPublicHandler) DeleteRow(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	if err := h.svc.Delete(c.RequestCtx(), projectID, sess, c.Params("table"), c.Params("id")); err != nil {
		return appDataError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *AppDataPublicHandler) PlaceOrder(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	var input appdata.PlaceOrderInput
	if err := c.Bind().Body(&input); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	res, err := h.svc.PlaceOrder(c.RequestCtx(), projectID, sess, input)
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, res)
}

func (h *AppDataPublicHandler) PayOSWebhook(c fiber.Ctx) error {
	if h.svc == nil {
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	projectID := c.Params("projectId")
	if len(c.Body()) > maxVisitorRequestBytes {
		return utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request is too large"})
	}
	release, ok := h.limiter.Acquire(projectID)
	if !ok {
		c.Set("Retry-After", "1")
		return utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "This site is busy, please try again in a moment"})
	}
	defer release()

	res, err := h.svc.HandlePayOSWebhook(c.RequestCtx(), projectID, c.Body())
	if err != nil {
		return appDataError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, res)
}
