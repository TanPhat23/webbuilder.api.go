package handlers

import (
	"my-go-app/internal/models"
	"my-go-app/internal/repositories"

	"github.com/gofiber/fiber/v3"
)

// CollectionSchemaField is one field of a collection as sites and page code see it.
type CollectionSchemaField struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

// CollectionSchema names a collection and lists its fields, so sites can type item values.
type CollectionSchema struct {
	ID     string                  `json:"id"`
	Slug   string                  `json:"slug"`
	Name   string                  `json:"name"`
	Fields []CollectionSchemaField `json:"fields"`
}

// CollectionSchemaOf describes a collection's fields, in their stored order.
func CollectionSchemaOf(ct *models.ContentType) CollectionSchema {
	fields := make([]CollectionSchemaField, 0, len(ct.Fields))
	for _, f := range ct.Fields {
		fields = append(fields, CollectionSchemaField{Name: f.Name, Type: f.Type, Required: f.Required})
	}
	return CollectionSchema{ID: ct.Id, Slug: ct.Slug, Name: ct.Name, Fields: fields}
}

// PublicCollectionSchemaHandler serves the schema of a published project's collection.
type PublicCollectionSchemaHandler struct {
	contentTypes repositories.ContentTypeRepositoryInterface
}

func NewPublicCollectionSchemaHandler(contentTypes repositories.ContentTypeRepositoryInterface) *PublicCollectionSchemaHandler {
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
	ct, err := h.contentTypes.GetByProjectAndSlugOrID(c.RequestCtx(), projectID, collection)
	if err != nil || ct == nil || !(ct.PublicRead || ct.AuthRead || ct.PublicCreate) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "collection not found"})
	}
	return c.Status(fiber.StatusOK).JSON(CollectionSchemaOf(ct))
}
