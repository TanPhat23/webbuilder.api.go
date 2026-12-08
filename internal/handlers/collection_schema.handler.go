package handlers

import (
	"my-go-app/internal/models"
	"my-go-app/internal/repositories"

	"github.com/gofiber/fiber/v3"
)

// CollectionSchemaField is one field of a collection as sites and page code see it.
type CollectionSchemaField struct {
	Name     string              `json:"name"`
	Slug     string              `json:"slug,omitempty"`
	Type     string              `json:"type"`
	Required bool                `json:"required"`
	Position int                 `json:"position,omitempty"`
	Config   *models.FieldConfig `json:"config,omitempty"`
}

// CollectionSchema names a collection and lists its fields, so sites can type item values.
type CollectionSchema struct {
	ID           string                     `json:"id"`
	Slug         string                     `json:"slug"`
	Name         string                     `json:"name"`
	Kind         models.CollectionKind      `json:"kind,omitempty"`
	SlugField    *string                    `json:"slugField,omitempty"`
	AccessPolicy models.ContentAccessPolicy `json:"accessPolicy"`
	Fields       []CollectionSchemaField    `json:"fields"`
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
