package supabaseint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"
	"my-go-app/pkg/utils"
)

// Manager is the service contract consumed by HTTP handlers.
type Manager interface {
	Status(ctx context.Context, userID string) (Status, error)
	AuthorizeURL(userID, returnOrigin string) (string, error)
	ParseStateOrigin(state string) string
	CompleteCallback(ctx context.Context, code, state string) (CallbackOutcome, error)
	Disconnect(ctx context.Context, userID string) error
	ListProjects(ctx context.Context, userID string) ([]ProjectSummary, error)
	LinkProject(ctx context.Context, userID, projectID, projectRef string, configureRedirects bool) (LinkResult, error)
	GetEmailBranding(ctx context.Context, userID, projectID, explicitRef string) (EmailBrandingConfig, error)
	UpdateEmailBranding(ctx context.Context, userID, projectID string, in UpdateEmailBrandingInput) (EmailBrandingConfig, error)
	ListSupabaseUsers(ctx context.Context, userID, projectID, explicitRef string) ([]SupabaseUserSummary, error)
	UpdateSupabaseUserRoles(ctx context.Context, userID, projectID, explicitRef, targetUserID string, rawRoles []string) (SupabaseUserSummary, error)
	CreateSupabaseUser(ctx context.Context, userID, projectID string, in CreateSupabaseUserInput) (SupabaseUserSummary, error)
	UpdateSupabaseUser(ctx context.Context, userID, projectID, targetUserID string, in UpdateSupabaseUserInput) (SupabaseUserSummary, error)
	DeleteSupabaseUser(ctx context.Context, userID, projectID, explicitRef, targetUserID string) error
}

// Handler serves Supabase OAuth & project-linking routes.
type Handler struct {
	manager        Manager
	allowedOrigins func() ([]string, error)
}

// NewHandler constructs a Supabase integration HTTP Handler.
func NewHandler(manager Manager) *Handler {
	return &Handler{
		manager:        manager,
		allowedOrigins: configs.AllowedOrigins,
	}
}

// RegisterRoutes mounts the Supabase integration endpoints onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/integrations/supabase", h.Status)
	r.Private(fiber.MethodPost, "/integrations/supabase/authorize", h.Authorize)
	r.Public(fiber.MethodGet, "/integrations/supabase/callback", h.Callback)
	r.Private(fiber.MethodDelete, "/integrations/supabase", h.Disconnect)
	r.Private(fiber.MethodGet, "/integrations/supabase/projects", h.ListProjects)
	r.Project(
		fiber.MethodPost,
		"/projects/:projectid/integrations/supabase/link",
		"projectid",
		authz.PermProjectSettings,
		h.LinkProject,
	)
	r.Project(
		fiber.MethodGet,
		"/projects/:projectid/integrations/supabase/email-config",
		"projectid",
		authz.PermProjectSettings,
		h.GetEmailConfig,
	)
	r.Project(
		fiber.MethodPatch,
		"/projects/:projectid/integrations/supabase/email-config",
		"projectid",
		authz.PermProjectSettings,
		h.UpdateEmailConfig,
	)
	r.Project(
		fiber.MethodGet,
		"/projects/:projectid/integrations/supabase/users",
		"projectid",
		authz.PermProjectSettings,
		h.ListUsers,
	)
	r.Project(
		fiber.MethodPost,
		"/projects/:projectid/integrations/supabase/users",
		"projectid",
		authz.PermProjectSettings,
		h.CreateUser,
	)
	r.Project(
		fiber.MethodPatch,
		"/projects/:projectid/integrations/supabase/users/:userId",
		"projectid",
		authz.PermProjectSettings,
		h.UpdateUser,
	)
	r.Project(
		fiber.MethodPatch,
		"/projects/:projectid/integrations/supabase/users/:userId/roles",
		"projectid",
		authz.PermProjectSettings,
		h.UpdateUserRoles,
	)
	r.Project(
		fiber.MethodDelete,
		"/projects/:projectid/integrations/supabase/users/:userId",
		"projectid",
		authz.PermProjectSettings,
		h.DeleteUser,
	)
}

type authorizeRequest struct {
	ReturnOrigin string `json:"returnOrigin"`
}

type linkProjectRequest struct {
	ProjectRef            string `json:"projectRef"`
	ConfigureRedirectURLs *bool  `json:"configureRedirectUrls"`
}

func (h *Handler) ready(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if h.manager == nil {
		return "", false, utils.SendError(c, ErrUnavailable.Status, ErrUnavailable.Code, nil)
	}
	return userID, true, nil
}

func sendSupabaseError(c fiber.Ctx, err error) error {
	var coded *CodedError
	if errors.As(err, &coded) {
		msg := coded.Code
		if coded.Detail != "" {
			msg = coded.Detail
		}
		return utils.SendError(c, coded.Status, msg, nil)
	}
	return utils.SendError(c, fiber.StatusInternalServerError, "supabase_integration_failed", err)
}

func (h *Handler) validateReturnOrigin(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return ""
	}
	normalized := parsed.Scheme + "://" + parsed.Host
	if h.allowedOrigins == nil {
		return ""
	}
	allowed, err := h.allowedOrigins()
	if err != nil {
		return ""
	}
	for _, candidate := range allowed {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(candidate), "/"), normalized) {
			return normalized
		}
	}
	return ""
}

func (h *Handler) Status(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := h.manager.Status(ctx, userID)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, st)
}

func (h *Handler) Authorize(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	req := new(authorizeRequest)
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(req); err != nil {
			return err
		}
	}
	returnOrigin := h.validateReturnOrigin(req.ReturnOrigin)
	if returnOrigin == "" {
		returnOrigin = h.validateReturnOrigin(c.Get("Origin"))
	}
	authorizeURL, err := h.manager.AuthorizeURL(userID, returnOrigin)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"authorizeUrl": authorizeURL,
	})
}

func (h *Handler) Callback(c fiber.Ctx) error {
	if h.manager == nil {
		return h.renderCallbackHTML(c, fiber.StatusServiceUnavailable, "", false, "Supabase integration is not configured on this server.")
	}
	state := c.Query("state")
	if errParam := strings.TrimSpace(c.Query("error")); errParam != "" {
		desc := strings.TrimSpace(c.Query("error_description"))
		if desc == "" {
			desc = "Supabase authorization was cancelled."
		}
		origin := h.manager.ParseStateOrigin(state)
		return h.renderCallbackHTML(c, fiber.StatusOK, origin, false, desc)
	}

	code := c.Query("code")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	outcome, err := h.manager.CompleteCallback(ctx, code, state)
	if err != nil {
		msg := "Failed to connect your Supabase account. Please try again."
		var coded *CodedError
		if errors.As(err, &coded) && coded.Detail != "" {
			msg = coded.Detail
		}
		return h.renderCallbackHTML(c, fiber.StatusOK, outcome.ReturnOrigin, false, msg)
	}
	return h.renderCallbackHTML(c, fiber.StatusOK, outcome.ReturnOrigin, true, "Supabase account connected.")
}

func (h *Handler) renderCallbackHTML(c fiber.Ctx, status int, targetOrigin string, ok bool, message string) error {
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		OK      bool   `json:"ok"`
		Message string `json:"message,omitempty"`
	}{
		Type:    "webbuilder:supabase-oauth",
		OK:      ok,
		Message: message,
	})
	originJSON, _ := json.Marshal(targetOrigin)

	title := "Supabase Connected"
	if !ok {
		title = "Supabase Connection Failed"
	}

	body := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>%s</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; display: grid; place-items: center; min-height: 100vh; margin: 0; background: #09090b; color: #fafafa; }
    .card { max-width: 360px; padding: 24px; border-radius: 12px; border: 1px solid #27272a; background: #18181b; text-align: center; }
    h1 { font-size: 16px; margin: 0 0 8px; }
    p { font-size: 13px; color: #a1a1aa; margin: 0; }
  </style>
</head>
<body>
  <div class="card">
    <h1>%s</h1>
    <p>%s You can close this window.</p>
  </div>
  <script>
    (function () {
      var targetOrigin = %s;
      var payload = %s;
      if (window.opener && targetOrigin) {
        try { window.opener.postMessage(payload, targetOrigin); } catch (_) {}
        window.close();
      }
    })();
  </script>
</body>
</html>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(message), string(originJSON), string(payload))

	c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
	c.Set("Cache-Control", "no-store")
	return c.Status(status).SendString(body)
}

func (h *Handler) Disconnect(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.manager.Disconnect(ctx, userID); err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendNoContent(c)
}

func (h *Handler) ListProjects(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	projects, err := h.manager.ListProjects(ctx, userID)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{
		"projects": projects,
	})
}

func (h *Handler) LinkProject(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	req := new(linkProjectRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}
	configureRedirects := true
	if req.ConfigureRedirectURLs != nil {
		configureRedirects = *req.ConfigureRedirectURLs
	}
	projectID := c.Params("projectid")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	res, err := h.manager.LinkProject(ctx, userID, projectID, req.ProjectRef, configureRedirects)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, res)
}

func (h *Handler) GetEmailConfig(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	projectID := c.Params("projectid")
	projectRef := strings.TrimSpace(c.Query("projectRef"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := h.manager.GetEmailBranding(ctx, userID, projectID, projectRef)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, cfg)
}

func (h *Handler) UpdateEmailConfig(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req UpdateEmailBrandingInput
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	projectID := c.Params("projectid")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cfg, err := h.manager.UpdateEmailBranding(ctx, userID, projectID, req)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, cfg)
}

func (h *Handler) ListUsers(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	projectID := c.Params("projectid")
	projectRef := strings.TrimSpace(c.Query("projectRef"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	users, err := h.manager.ListSupabaseUsers(ctx, userID, projectID, projectRef)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"users": users})
}

func (h *Handler) UpdateUserRoles(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req struct {
		ProjectRef string   `json:"projectRef"`
		Roles      []string `json:"roles"`
	}
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	projectID := c.Params("projectid")
	targetUserID := c.Params("userId")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	updated, err := h.manager.UpdateSupabaseUserRoles(ctx, userID, projectID, req.ProjectRef, targetUserID, req.Roles)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"user": updated})
}

func (h *Handler) CreateUser(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req CreateSupabaseUserInput
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	projectID := c.Params("projectid")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	created, err := h.manager.CreateSupabaseUser(ctx, userID, projectID, req)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusCreated, fiber.Map{"user": created})
}

func (h *Handler) UpdateUser(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	var req UpdateSupabaseUserInput
	if err := c.Bind().Body(&req); err != nil {
		return err
	}
	projectID := c.Params("projectid")
	targetUserID := c.Params("userId")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	updated, err := h.manager.UpdateSupabaseUser(ctx, userID, projectID, targetUserID, req)
	if err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"user": updated})
}

func (h *Handler) DeleteUser(c fiber.Ctx) error {
	userID, ok, err := h.ready(c)
	if !ok {
		return err
	}
	projectID := c.Params("projectid")
	targetUserID := c.Params("userId")
	projectRef := strings.TrimSpace(c.Query("projectRef"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := h.manager.DeleteSupabaseUser(ctx, userID, projectID, projectRef, targetUserID); err != nil {
		return sendSupabaseError(c, err)
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"ok": true})
}
