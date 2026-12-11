package cms

import (
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/lucsky/cuid"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

var contentItemAllowedCols = map[string]string{
	"published":   "Published",
	"publishedAt": "PublishedAt",
	"status":      "Status",
	"data":        "Data",
	"slug":        "Slug",
	"title":       "Title",
	"updatedAt":   "UpdatedAt",
}

// ContentItemHandler serves private and legacy public CMS content item HTTP endpoints.
type ContentItemHandler struct {
	contentItemService ContentItemServiceInterface
}

// NewContentItemHandler constructs a ContentItemHandler; contentItemService may be nil to answer 503.
func NewContentItemHandler(contentItemService ContentItemServiceInterface) *ContentItemHandler {
	return &ContentItemHandler{
		contentItemService: contentItemService,
	}
}

func (h *ContentItemHandler) ready(c fiber.Ctx) (bool, error) {
	if h.contentItemService == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "CMS service is not configured"})
	}
	return true, nil
}

func (h *ContentItemHandler) ListByContentType(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "contentTypeId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	contentTypeID := ids[0]

	contentItems, err := h.contentItemService.ListByContentTypeForUser(c.RequestCtx(), contentTypeID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Content type not found", "Failed to retrieve content items")
	}

	return utils.SendJSON(c, fiber.StatusOK, contentItems)
}

func (h *ContentItemHandler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "itemId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	itemID := ids[0]

	contentItem, err := h.contentItemService.GetByIDForUser(c.RequestCtx(), itemID, userID)
	if err != nil {
		return utils.RespondError(c, err, "Content item not found", "Failed to retrieve content item")
	}

	return utils.SendJSON(c, fiber.StatusOK, contentItem)
}

func (h *ContentItemHandler) Create(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "contentTypeId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	contentTypeID := ids[0]

	req := new(CreateContentItemRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	published := false
	if req.Published != nil {
		published = *req.Published
	}
	statusStr := ""
	if req.Status != nil {
		statusStr = *req.Status
	}
	status, isPublished, statusErr := models.NormalizeContentStatus(statusStr, published)
	if statusErr != nil {
		return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": statusErr.Error()})
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		for _, v := range req.Data {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				title = strings.TrimSpace(s)
				if len(title) > 120 {
					title = title[:120]
				}
				break
			}
		}
		if title == "" {
			title = "Untitled"
		}
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = models.SlugifyCollectionName(title, cuid.New())
	}

	var publishedAt *time.Time
	if isPublished {
		now := time.Now()
		publishedAt = &now
	}

	data := models.JSONMap{}
	for k, v := range req.Data {
		data[k] = v
	}

	contentItem := &models.ContentItem{
		ContentTypeId: contentTypeID,
		Slug:          slug,
		Title:         title,
		Data:          data,
		Status:        status,
		Published:     isPublished,
		PublishedAt:   publishedAt,
	}

	created, err := h.contentItemService.CreateForUser(c.RequestCtx(), contentItem, req.FieldValues, userID)
	if err != nil {
		return utils.RespondError(c, err, "Content type not found", "Failed to create content item")
	}

	return utils.SendJSON(c, fiber.StatusCreated, created)
}

func (h *ContentItemHandler) Update(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "itemId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	itemID := ids[0]

	req := new(UpdateContentItemRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	rawBody := map[string]any{}
	if req.Status != nil {
		status, isPublished, statusErr := models.NormalizeContentStatus(*req.Status, false)
		if statusErr != nil {
			return utils.SendJSON(c, fiber.StatusBadRequest, fiber.Map{"error": statusErr.Error()})
		}
		rawBody["status"] = status
		rawBody["published"] = isPublished
		if isPublished {
			now := time.Now()
			rawBody["publishedAt"] = &now
		}
	} else if req.Published != nil {
		rawBody["published"] = *req.Published
	}
	if req.Data != nil {
		rawBody["data"] = models.JSONMap(req.Data)
	}
	utils.SetIfNotNil(rawBody, "slug", req.Slug)
	utils.SetIfNotNil(rawBody, "title", req.Title)

	columnUpdates, err := utils.BuildColumnUpdates(rawBody, contentItemAllowedCols)
	if err != nil {
		return err
	}

	if len(req.FieldValues) == 0 {
		if err := utils.RequireUpdates(columnUpdates); err != nil {
			return err
		}
	}

	updated, err := h.contentItemService.UpdateForUser(c.RequestCtx(), itemID, userID, columnUpdates, req.FieldValues)
	if err != nil {
		return utils.RespondError(c, err, "Content item not found", "Failed to update content item")
	}

	return utils.SendJSON(c, fiber.StatusOK, updated)
}

func (h *ContentItemHandler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "itemId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	itemID := ids[0]

	if err := h.contentItemService.DeleteForUser(c.RequestCtx(), itemID, userID); err != nil {
		return utils.RespondError(c, err, "Content item not found", "Failed to delete content item")
	}

	return utils.SendNoContent(c)
}

func (h *ContentItemHandler) Bulk(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "contentTypeId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	_ = ids[0]

	req := new(BulkContentItemsRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	now := time.Now()
	processed := 0
	for _, itemID := range req.IDs {
		switch req.Action {
		case "delete":
			if err := h.contentItemService.DeleteForUser(c.RequestCtx(), itemID, userID); err != nil {
				return utils.RespondError(c, err, "Content item not found", "Failed to bulk delete items")
			}
		case "publish":
			if _, err := h.contentItemService.UpdateForUser(c.RequestCtx(), itemID, userID, map[string]any{
				"Status":      models.ContentStatusPublished,
				"Published":   true,
				"PublishedAt": &now,
			}, nil); err != nil {
				return utils.RespondError(c, err, "Content item not found", "Failed to bulk publish items")
			}
		case "unpublish":
			if _, err := h.contentItemService.UpdateForUser(c.RequestCtx(), itemID, userID, map[string]any{
				"Status":    models.ContentStatusDraft,
				"Published": false,
			}, nil); err != nil {
				return utils.RespondError(c, err, "Content item not found", "Failed to bulk unpublish items")
			}
		case "archive":
			if _, err := h.contentItemService.UpdateForUser(c.RequestCtx(), itemID, userID, map[string]any{
				"Status":    models.ContentStatusArchived,
				"Published": false,
			}, nil); err != nil {
				return utils.RespondError(c, err, "Content item not found", "Failed to bulk archive items")
			}
		}
		processed++
	}
	return utils.SendJSON(c, fiber.StatusOK, fiber.Map{"action": req.Action, "processed": processed})
}

func (h *ContentItemHandler) ListPublic(c fiber.Ctx) error {
	if ok, err := h.ready(c); !ok {
		return err
	}
	contentTypeID := c.Query("contentTypeId")
	sortOrder := c.Query("sortOrder", "desc")
	sortBy := resolveContentItemSortBy(c.Query("sortBy", "createdAt"))
	limit := utils.ParsePositiveIntQuery(c, "limit", 10)

	contentItems, err := h.contentItemService.ListPublic(c.RequestCtx(), contentTypeID, limit, sortBy, sortOrder)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve content items")
	}

	return utils.SendJSON(c, fiber.StatusOK, h.flattenContentItems(contentItems))
}

func resolveContentItemSortBy(raw string) string {
	switch raw {
	case "updatedAt":
		return "UpdatedAt"
	case "title":
		return "Title"
	default:
		return "CreatedAt"
	}
}

func (h *ContentItemHandler) GetPublicBySlug(c fiber.Ctx) error {
	ids, err := utils.RequireParams(c, "contentTypeId")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	contentTypeID := ids[0]
	rawSlug := c.Params("slug")
	if rawSlug == "" {
		rawSlug = c.Params("*")
	}
	if decoded, err := url.PathUnescape(rawSlug); err == nil {
		rawSlug = decoded
	}
	slug := strings.Trim(strings.TrimSpace(rawSlug), "/")
	if slug == "" {
		return fiber.NewError(fiber.StatusBadRequest, "slug is required")
	}

	contentItem, err := h.contentItemService.GetBySlug(c.RequestCtx(), contentTypeID, slug)
	if err != nil {
		return utils.RespondError(c, err, "Content item not found", "Failed to retrieve content item")
	}

	if !contentItem.Published {
		return fiber.NewError(fiber.StatusNotFound, "Content item not found")
	}
	if contentItem.ContentType != nil && !contentItem.ContentType.PublicRead {
		return fiber.NewError(fiber.StatusNotFound, "Content item not found")
	}

	return utils.SendJSON(c, fiber.StatusOK, h.flattenContentItem(contentItem))
}

func (h *ContentItemHandler) flattenContentItem(item *models.ContentItem) map[string]any {
	flattened := map[string]any{
		"contentTypeId": item.ContentTypeId,
		"createdAt":     item.CreatedAt,
		"id":            item.Id,
		"published":     item.Published,
		"slug":          item.Slug,
		"title":         item.Title,
		"updatedAt":     item.UpdatedAt,
		"contentType":   item.ContentType,
	}
	for _, fv := range item.FieldValues {
		if fv.Field != nil && fv.Field.Name != "" {
			flattened[fv.Field.Name] = fv.Value
		}
	}
	return flattened
}

func (h *ContentItemHandler) flattenContentItems(items []models.ContentItem) []map[string]any {
	flattened := make([]map[string]any, 0, len(items))
	for _, item := range items {
		flattened = append(flattened, h.flattenContentItem(&item))
	}
	return flattened
}
