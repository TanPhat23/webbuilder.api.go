package aiprovider

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/security"
	"my-go-app/pkg/utils"
)

// Handler serves BYO AI API-key management and SSE streaming endpoints.
type Handler struct {
	store  Store
	sealer security.Sealer
	client *http.Client
}

// NewHandler constructs an aiprovider Handler.
func NewHandler(store Store, sealer security.Sealer, client *http.Client) *Handler {
	if client == nil {
		client = NewSafeHTTPClient(5 * time.Minute)
	}
	return &Handler{store: store, sealer: sealer, client: client}
}

// RegisterRoutes mounts /ai/* routes under /api/v1.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Private(fiber.MethodGet, "/ai/providers", h.List)
	r.Private(fiber.MethodPut, "/ai/providers/:provider", h.Save)
	r.Private(fiber.MethodDelete, "/ai/providers/:provider", h.Delete)
	r.Private(fiber.MethodPost, "/ai/providers/:provider/test", h.Test)
	r.Private(fiber.MethodPost, "/ai/chat/stream", h.ChatStream)
}

func requireInteractiveUser(c fiber.Ctx) (string, bool, error) {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return "", false, err
	}
	if id, ok := auth.FromFiber(c); ok && id.AuthMethod == "agent_token" {
		return "", false, c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "agent tokens cannot manage or invoke AI provider keys",
		})
	}
	return userID, true, nil
}

func (h *Handler) ensureReady(c fiber.Ctx) bool {
	if h.store == nil || h.sealer == nil {
		_ = c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "AI provider storage is not configured",
		})
		return false
	}
	return true
}

func (h *Handler) List(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if !h.ensureReady(c) {
		return nil
	}
	rows, err := h.store.ListByPrefix(c.Context(), userID, providerDBPrefix)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not list AI providers"})
	}
	byDBKey := make(map[string]models.UserIntegration, len(rows))
	for _, row := range rows {
		byDBKey[row.Provider] = row
	}
	out := make([]fiber.Map, 0, len(providerSpecs))
	for _, spec := range providerSpecs {
		item := fiber.Map{
			"provider":   spec.slug,
			"label":      spec.label,
			"configured": false,
		}
		if row, found := byDBKey[providerDBPrefix+spec.slug]; found {
			item["configured"] = true
			if row.AccountHandle != nil {
				item["accountHandle"] = *row.AccountHandle
			}
			item["updatedAt"] = row.UpdatedAt
		}
		out = append(out, item)
	}
	return c.JSON(fiber.Map{"providers": out})
}

func (h *Handler) Save(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if !h.ensureReady(c) {
		return nil
	}
	spec, valid := lookupSpec(c.Params("provider"))
	if !valid {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unsupported AI provider"})
	}
	var body struct {
		APIKey       string `json:"apiKey"`
		BaseURL      string `json:"baseUrl"`
		DefaultModel string `json:"defaultModel"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
	}
	apiKey := strings.TrimSpace(body.APIKey)
	if len(apiKey) < 8 || len(apiKey) > 512 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "apiKey must be between 8 and 512 characters"})
	}
	var validatedBase string
	if spec.requiresBaseURL {
		validatedBase, err = ValidateBaseURL(body.BaseURL)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
	}
	model := strings.TrimSpace(body.DefaultModel)
	if model == "" {
		model = spec.defaultModel
	}
	secretPayload, err := json.Marshal(storedSecret{
		APIKey:       apiKey,
		BaseURL:      validatedBase,
		DefaultModel: model,
	})
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not encode secret"})
	}
	dbProvider := providerDBPrefix + spec.slug
	aad := []byte(userID + ":" + dbProvider)
	sealed, err := h.sealer.Seal(secretPayload, aad)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not encrypt API key"})
	}
	handle := model
	if validatedBase != "" {
		if u, perr := url.Parse(validatedBase); perr == nil && u.Host != "" {
			handle = u.Host + " · " + model
		}
	}
	now := time.Now().UTC()
	row := &models.UserIntegration{
		Id:            uuid.NewString(),
		UserId:        userID,
		Provider:      dbProvider,
		SecretCipher:  sealed,
		AccountHandle: &handle,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := h.store.Upsert(c.Context(), row); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not save API key"})
	}
	return c.JSON(fiber.Map{
		"provider":      spec.slug,
		"label":         spec.label,
		"configured":    true,
		"accountHandle": handle,
		"updatedAt":     now,
	})
}

func (h *Handler) Delete(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if !h.ensureReady(c) {
		return nil
	}
	spec, valid := lookupSpec(c.Params("provider"))
	if !valid {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unsupported AI provider"})
	}
	if err := h.store.Delete(c.Context(), userID, providerDBPrefix+spec.slug); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "could not remove API key"})
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) loadSecret(ctx context.Context, userID, slug string) (providerSpec, storedSecret, error) {
	spec, valid := lookupSpec(slug)
	if !valid {
		return providerSpec{}, storedSecret{}, fmt.Errorf("unsupported AI provider")
	}
	dbProvider := providerDBPrefix + spec.slug
	row, err := h.store.Get(ctx, userID, dbProvider)
	if err != nil {
		return spec, storedSecret{}, err
	}
	if row == nil {
		return spec, storedSecret{}, fmt.Errorf("provider %s is not configured", spec.slug)
	}
	plain, err := h.sealer.Open(row.SecretCipher, []byte(userID+":"+dbProvider))
	if err != nil {
		return spec, storedSecret{}, err
	}
	var sec storedSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		return spec, storedSecret{}, err
	}
	return spec, sec, nil
}

func (h *Handler) Test(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if !h.ensureReady(c) {
		return nil
	}
	spec, sec, err := h.loadSecret(c.Context(), userID, c.Params("provider"))
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
	}
	if err := probeProvider(c.Context(), h.client, spec, sec); err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"ok": true})
}

func (h *Handler) ChatStream(c fiber.Ctx) error {
	userID, ok, err := requireInteractiveUser(c)
	if !ok {
		return err
	}
	if !h.ensureReady(c) {
		return nil
	}
	var body struct {
		ProviderID    string `json:"providerId"`
		Prompt        string `json:"prompt"`
		SystemContext string `json:"systemContext"`
		Model         string `json:"model"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "prompt is required"})
	}
	slug := strings.TrimPrefix(body.ProviderID, "api:")
	spec, sec, err := h.loadSecret(c.Context(), userID, slug)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
	}
	model := effectiveModel(spec, sec, body.Model)

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no")

	c.RequestCtx().SetBodyStreamWriter(func(w *bufio.Writer) {
		emit := func(eventType string, payload any) error {
			raw, merr := json.Marshal(payload)
			if merr != nil {
				return merr
			}
			if _, werr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, raw); werr != nil {
				return werr
			}
			return w.Flush()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		if serr := streamTurn(ctx, h.client, spec, sec, model, body.SystemContext, body.Prompt, emit); serr != nil {
			_ = emit("error", map[string]string{
				"code":    "provider_error",
				"message": serr.Error(),
			})
			return
		}
		_ = emit("done", map[string]string{})
	})
	return nil
}
