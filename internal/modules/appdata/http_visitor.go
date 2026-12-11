package appdata

import (
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/utils"
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// maxVisitorRequestBytes bounds a visitor's request body; an app's own rows are small.
const maxVisitorRequestBytes = 256 << 10

// maxVisitorRequestsPerApp is how many requests one app may have in flight at once.
const maxVisitorRequestsPerApp = 25

// VisitorHandler serves a published site's visitors. It never acts as a builder: what a
// visitor can do is decided by the row-level security policies generated from the table's access
// rules, whatever the request says.
type VisitorHandler struct {
	svc      DataService
	visitors httpx.SiteVisitorResolver
	limiter  *Limiter
}

// NewVisitorHandler constructs a VisitorHandler; svc may be nil to answer 503.
func NewVisitorHandler(svc DataService, projects httpx.PublicProjectGetter) *VisitorHandler {
	return &VisitorHandler{
		svc:      svc,
		visitors: httpx.SiteVisitorResolver{Projects: projects},
		limiter:  NewLimiter(maxVisitorRequestsPerApp),
	}
}

// RegisterRoutes mounts the public visitor app-data routes onto r.
func (h *VisitorHandler) RegisterRoutes(r *httpx.Router) {
	pub := "/public/projects/:projectId/app-data"
	r.Public(fiber.MethodPost, pub+"/query", h.Query)
	r.Public(fiber.MethodPost, pub+"/tables/:table/rows", h.InsertRow)
	r.Public(fiber.MethodPatch, pub+"/tables/:table/rows/:id", h.UpdateRow)
	r.Public(fiber.MethodDelete, pub+"/tables/:table/rows/:id", h.DeleteRow)
}

// begin identifies the visitor, enforces size & concurrency limits, or writes the rejection response.
func (h *VisitorHandler) begin(c fiber.Ctx) (sess Session, projectID string, release func(), done bool, err error) {
	if h.svc == nil {
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "App data is not enabled on this server"})
	}
	projectID = c.Params("projectId")
	if len(c.Body()) > maxVisitorRequestBytes {
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request is too large"})
	}
	visitor, presented := h.visitors.Resolve(c, projectID)
	if presented && visitor == nil {
		// Credentials that do not check out are an error, not an anonymous request: treating an
		// expired token as "signed out" would make rows silently vanish from the site.
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusUnauthorized, fiber.Map{"error": "Your session is not valid. Please sign in again."})
	}
	if visitor != nil {
		sess = Session{UserID: visitor.UserID, Roles: visitor.Roles}
	}
	rel, ok := h.limiter.Acquire(projectID)
	if !ok {
		c.Set("Retry-After", "1")
		return sess, "", nil, true, utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "This site is busy, please try again in a moment"})
	}
	return sess, projectID, rel, false, nil
}

func (h *VisitorHandler) Query(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	var q Query
	if err := c.Bind().Body(&q); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	res, err := h.svc.Query(c.RequestCtx(), projectID, sess, q)
	if err != nil {
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"rows": res.Rows, "total": res.Total})
}

func (h *VisitorHandler) InsertRow(c fiber.Ctx) error {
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
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, row)
}

func (h *VisitorHandler) UpdateRow(c fiber.Ctx) error {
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
		return WriteError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, row)
}

func (h *VisitorHandler) DeleteRow(c fiber.Ctx) error {
	sess, projectID, release, done, err := h.begin(c)
	if done {
		return err
	}
	defer release()
	if err := h.svc.Delete(c.RequestCtx(), projectID, sess, c.Params("table"), c.Params("id")); err != nil {
		return WriteError(c, err)
	}
	return utils.SendNoContent(c)
}
