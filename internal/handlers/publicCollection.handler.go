package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/models"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"
)

type PublicCollectionHandler struct {
	service     *services.PublicCollectionService
	projectRepo repositories.ProjectRepositoryInterface
	httpClient  *http.Client
}

func NewPublicCollectionHandler(service *services.PublicCollectionService) *PublicCollectionHandler {
	return &PublicCollectionHandler{service: service}
}

func (h *PublicCollectionHandler) WithProjectRepo(projectRepo repositories.ProjectRepositoryInterface) *PublicCollectionHandler {
	h.projectRepo = projectRepo
	return h
}

func (h *PublicCollectionHandler) resolveSiteVisitor(c fiber.Ctx, projectID string) *siteauth.SiteVisitor {
	if assertion := strings.TrimSpace(c.Get(siteauth.HeaderSiteUserAssertion)); assertion != "" {
		if secret := siteauth.ResolveInternalSecret(); secret != "" {
			if visitor, ok := siteauth.VerifyAssertion(assertion, projectID, secret, time.Now()); ok {
				return visitor
			}
		}
		return nil
	}
	if token := strings.TrimSpace(c.Get(siteauth.HeaderSiteAuthToken)); token != "" && h.projectRepo != nil {
		proj, err := h.projectRepo.GetPublicByID(c.RequestCtx(), projectID)
		if err != nil || proj == nil || proj.AuthConfig == nil {
			return nil
		}
		var cfg models.ProjectAuthConfig
		if err := json.Unmarshal(*proj.AuthConfig, &cfg); err != nil {
			return nil
		}
		visitor, err := siteauth.VerifySupabaseToken(c.RequestCtx(), &cfg, token, projectID, h.httpClient)
		if err == nil {
			return visitor
		}
	}
	return nil
}

func (h *PublicCollectionHandler) ListPublicItems(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	if projectID == "" || collection == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId and collection are required"})
	}

	limit := utils.ParsePositiveIntQuery(c, "limit", 20)
	offset := utils.ParsePositiveIntQuery(c, "offset", 0)
	if c.Query("offset") == "" {
		offset = 0
	}
	sortBy := resolveContentItemSortBy(c.Query("sortBy", "createdAt"))
	sortOrder := c.Query("sortOrder", "desc")
	visitor := h.resolveSiteVisitor(c, projectID)

	page, err := h.service.ListItemsForVisitor(c.RequestCtx(), projectID, collection, limit, offset, sortBy, sortOrder, visitor)
	if err != nil {
		if errors.Is(err, services.ErrCollectionAuthRequired) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Authentication required"})
		}
		if errors.Is(err, services.ErrCollectionForbidden) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Insufficient role for this collection"})
		}
		if errors.Is(err, repositories.ErrContentTypeNotFound) || errors.Is(err, services.ErrCollectionPublicReadDisabled) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Collection not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to retrieve collection items"})
	}
	return utils.SendJSON(c, fiber.StatusOK, page)
}

func (h *PublicCollectionHandler) GetPublicItem(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	rawSlug := c.Params("*")
	if decoded, err := url.PathUnescape(rawSlug); err == nil {
		rawSlug = decoded
	}
	slug := strings.Trim(strings.TrimSpace(rawSlug), "/")
	if projectID == "" || collection == "" || slug == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId, collection, and slug are required"})
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	item, err := h.service.GetItemForVisitor(c.RequestCtx(), projectID, collection, slug, visitor)
	if err != nil {
		if errors.Is(err, services.ErrCollectionAuthRequired) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Authentication required"})
		}
		if errors.Is(err, services.ErrCollectionForbidden) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Insufficient role for this collection"})
		}
		if errors.Is(err, repositories.ErrContentTypeNotFound) || errors.Is(err, repositories.ErrContentItemNotFound) || errors.Is(err, services.ErrCollectionPublicReadDisabled) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Item not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to retrieve collection item"})
	}
	return utils.SendJSON(c, fiber.StatusOK, item)
}

func (h *PublicCollectionHandler) SubmitPublicItem(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	if projectID == "" || collection == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId and collection are required"})
	}

	var payload map[string]any
	if err := json.Unmarshal(c.Body(), &payload); err != nil || payload == nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Request body must be a JSON object"})
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	result, err := h.service.SubmitItemForVisitor(c.RequestCtx(), projectID, collection, c.IP(), payload, visitor)
	if err != nil {
		if errors.Is(err, repositories.ErrContentTypeNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Collection not found"})
		}
		if errors.Is(err, services.ErrCollectionAuthRequired) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Please sign in to submit this form"})
		}
		if errors.Is(err, services.ErrCollectionForbidden) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Insufficient role to submit to this collection"})
		}
		if errors.Is(err, services.ErrCollectionPublicCreateDisabled) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Public submissions are disabled for this collection"})
		}
		if errors.Is(err, services.ErrCollectionRateLimited) {
			c.Set("Retry-After", "60")
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": "Too many submissions, please try again later"})
		}
		var valErr *services.ValidationError
		if errors.As(err, &valErr) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error":  "validation_failed",
				"fields": valErr.Fields,
			})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to submit form"})
	}

	return utils.SendJSON(c, fiber.StatusCreated, result)
}

func (h *PublicCollectionHandler) DeletePublicItem(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	itemID := c.Params("itemId")
	if projectID == "" || collection == "" || itemID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId, collection, and itemId are required"})
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	err := h.service.DeleteItemForVisitor(c.RequestCtx(), projectID, collection, itemID, visitor)
	if err != nil {
		if errors.Is(err, services.ErrCollectionAuthRequired) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Authentication required"})
		}
		if errors.Is(err, services.ErrCollectionForbidden) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Deleting items is disabled for this collection"})
		}
		if errors.Is(err, repositories.ErrContentTypeNotFound) || errors.Is(err, repositories.ErrContentItemNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Item not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete item"})
	}
	return c.SendStatus(fiber.StatusNoContent)
}
