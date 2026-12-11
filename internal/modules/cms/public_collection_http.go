package cms

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"
)

const maxPublicSubmitBodyBytes = 1 << 20

// PublicCollectionHandler serves published-site collection item endpoints.
type PublicCollectionHandler struct {
	service    *PublicCollectionService
	projects   httpx.PublicProjectGetter
	httpClient *http.Client
}

// NewPublicCollectionHandler constructs a PublicCollectionHandler; service may be nil to answer 503.
func NewPublicCollectionHandler(service *PublicCollectionService) *PublicCollectionHandler {
	return &PublicCollectionHandler{service: service}
}

// WithProjectRepo configures published project lookup for visitor Supabase token verification.
func (h *PublicCollectionHandler) WithProjectRepo(projects httpx.PublicProjectGetter) *PublicCollectionHandler {
	h.projects = projects
	return h
}

func (h *PublicCollectionHandler) ready(c fiber.Ctx) (bool, error) {
	if h.service == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "CMS service is not configured"})
	}
	return true, nil
}

func (h *PublicCollectionHandler) resolveSiteVisitor(c fiber.Ctx, projectID string) *siteauth.SiteVisitor {
	visitor, _ := httpx.SiteVisitorResolver{
		Projects:   h.projects,
		HTTPClient: h.httpClient,
	}.Resolve(c, projectID)
	return visitor
}

func respondPublicCollectionError(
	c fiber.Ctx,
	err error,
	authRequiredMsg, forbiddenMsg, notFoundMsg, fallbackMsg string,
) error {
	if errors.Is(err, ErrCollectionAuthRequired) {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": authRequiredMsg})
	}
	if errors.Is(err, ErrCollectionForbidden) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": forbiddenMsg})
	}
	if errors.Is(err, ErrCollectionPublicCreateDisabled) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Public submissions are disabled for this collection"})
	}
	if errors.Is(err, ErrCollectionRateLimited) {
		c.Set("Retry-After", "60")
		return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": "Too many submissions, please try again later"})
	}
	var valErr *ValidationError
	if errors.As(err, &valErr) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error":  "validation_failed",
			"fields": valErr.Fields,
		})
	}
	if errors.Is(err, ErrContentItemDuplicate) {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "An item with this slug already exists"})
	}
	if errors.Is(err, ErrContentTypeNotFound) ||
		errors.Is(err, ErrContentItemNotFound) ||
		errors.Is(err, ErrCollectionPublicReadDisabled) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": notFoundMsg})
	}
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": fallbackMsg})
}

func (h *PublicCollectionHandler) ListPublicItems(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	if projectID == "" || collection == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId and collection are required"})
	}
	if ok, err := h.ready(c); !ok {
		return err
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
		return respondPublicCollectionError(c, err, "Authentication required", "Insufficient role for this collection", "Collection not found", "Failed to retrieve collection items")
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
	if ok, err := h.ready(c); !ok {
		return err
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	item, err := h.service.GetItemForVisitor(c.RequestCtx(), projectID, collection, slug, visitor)
	if err != nil {
		return respondPublicCollectionError(c, err, "Authentication required", "Insufficient role for this collection", "Item not found", "Failed to retrieve collection item")
	}
	return utils.SendJSON(c, fiber.StatusOK, item)
}

func (h *PublicCollectionHandler) SubmitPublicItem(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	if projectID == "" || collection == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId and collection are required"})
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	if len(c.Body()) > maxPublicSubmitBodyBytes {
		return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "Request body exceeds maximum allowed size"})
	}

	var payload map[string]any
	if err := json.Unmarshal(c.Body(), &payload); err != nil || payload == nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Request body must be a JSON object"})
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	result, err := h.service.SubmitItemForVisitor(c.RequestCtx(), projectID, collection, c.IP(), payload, visitor)
	if err != nil {
		return respondPublicCollectionError(c, err, "Please sign in to submit this form", "Insufficient role to submit to this collection", "Collection not found", "Failed to submit form")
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
	if ok, err := h.ready(c); !ok {
		return err
	}

	visitor := h.resolveSiteVisitor(c, projectID)
	err := h.service.DeleteItemForVisitor(c.RequestCtx(), projectID, collection, itemID, visitor)
	if err != nil {
		return respondPublicCollectionError(c, err, "Authentication required", "Deleting items is disabled for this collection", "Item not found", "Failed to delete item")
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func isEmptyFieldConfig(c models.FieldConfig) bool {
	return len(c.Options) == 0 &&
		c.TargetCollectionID == "" &&
		!c.Multiple &&
		c.Min == nil &&
		c.Max == nil &&
		c.DefaultValue == nil &&
		!c.Unique &&
		c.Placeholder == "" &&
		c.HelpText == ""
}

// CollectionSchemaOf describes a collection's fields, in their stored order.
func CollectionSchemaOf(ct *models.ContentType) CollectionSchema {
	fields := make([]CollectionSchemaField, 0, len(ct.Fields))
	for _, f := range ct.Fields {
		var cfg *models.FieldConfig
		if !isEmptyFieldConfig(f.Config) {
			c := f.Config
			cfg = &c
		}
		fields = append(fields, CollectionSchemaField{
			Name:     f.Name,
			Slug:     f.Slug,
			Type:     f.Type,
			Required: f.Required,
			Position: f.Position,
			Config:   cfg,
		})
	}
	return CollectionSchema{
		ID:           ct.Id,
		Slug:         ct.Slug,
		Name:         ct.Name,
		Kind:         ct.Kind,
		SlugField:    ct.SlugField,
		AccessPolicy: ct.EffectiveAccessPolicy(),
		Fields:       fields,
	}
}

// PublicCollectionSchemaHandler serves the schema of a published project's collection.
type PublicCollectionSchemaHandler struct {
	contentTypes ContentTypeRepository
}

// NewPublicCollectionSchemaHandler constructs a PublicCollectionSchemaHandler; contentTypes may be nil to answer 503.
func NewPublicCollectionSchemaHandler(contentTypes ContentTypeRepository) *PublicCollectionSchemaHandler {
	return &PublicCollectionSchemaHandler{contentTypes: contentTypes}
}

// Get returns the field names and types of a collection visitors can read or submit to.
// Collections closed to visitors answer 404, as if they did not exist.
func (h *PublicCollectionSchemaHandler) Get(c fiber.Ctx) error {
	projectID := c.Params("projectId")
	collection := c.Params("collection")
	if projectID == "" || collection == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "projectId and collection are required"})
	}
	if h.contentTypes == nil {
		return utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "CMS service is not configured"})
	}
	ct, err := h.contentTypes.GetByProjectAndSlugOrID(c.RequestCtx(), projectID, collection)
	if err != nil || ct == nil || !(ct.PublicRead || ct.AuthRead || ct.PublicCreate) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "collection not found"})
	}
	return c.Status(fiber.StatusOK).JSON(CollectionSchemaOf(ct))
}
