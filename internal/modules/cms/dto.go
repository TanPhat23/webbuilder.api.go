package cms

import "my-go-app/internal/models"

// CreateContentTypeRequest is the request payload for creating a content type.
type CreateContentTypeRequest struct {
	ProjectID          *string                     `json:"projectId"        validate:"omitempty,min=1"`
	Name               string                      `json:"name"             validate:"required,min=1,max=255"`
	Slug               *string                     `json:"slug"             validate:"omitempty,min=1,max=255"`
	Description        *string                     `json:"description"      validate:"omitempty,min=1,max=1000"`
	Kind               *string                     `json:"kind"             validate:"omitempty,oneof=collection singleton"`
	SlugField          *string                     `json:"slugField"        validate:"omitempty,max=255"`
	AccessPolicy       *models.ContentAccessPolicy `json:"accessPolicy"`
	PublicRead         *bool                       `json:"publicRead"`
	PublicCreate       *bool                       `json:"publicCreate"`
	DefaultPublished   *bool                       `json:"defaultPublished"`
	RateLimitPerMin    *int                        `json:"rateLimitPerMin"  validate:"omitempty,min=1,max=1000"`
	AuthRead           *bool                       `json:"authRead"`
	AuthCreate         *bool                       `json:"authCreate"`
	OwnerScoped        *bool                       `json:"ownerScoped"`
	AllowedReadRoles   []string                    `json:"allowedReadRoles"`
	AllowedCreateRoles []string                    `json:"allowedCreateRoles"`
}

// UpdateContentTypeRequest is the request payload for patching a content type.
type UpdateContentTypeRequest struct {
	Name               *string                     `json:"name"             validate:"omitempty,min=1,max=255"`
	Slug               *string                     `json:"slug"             validate:"omitempty,min=1,max=255"`
	Description        *string                     `json:"description"      validate:"omitempty,min=1,max=1000"`
	Kind               *string                     `json:"kind"             validate:"omitempty,oneof=collection singleton"`
	SlugField          *string                     `json:"slugField"        validate:"omitempty,max=255"`
	AccessPolicy       *models.ContentAccessPolicy `json:"accessPolicy"`
	PublicRead         *bool                       `json:"publicRead"`
	PublicCreate       *bool                       `json:"publicCreate"`
	DefaultPublished   *bool                       `json:"defaultPublished"`
	RateLimitPerMin    *int                        `json:"rateLimitPerMin"  validate:"omitempty,min=1,max=1000"`
	AuthRead           *bool                       `json:"authRead"`
	AuthCreate         *bool                       `json:"authCreate"`
	OwnerScoped        *bool                       `json:"ownerScoped"`
	AllowedReadRoles   []string                    `json:"allowedReadRoles"`
	AllowedCreateRoles []string                    `json:"allowedCreateRoles"`
}

// CreateContentFieldRequest contains the required fields to create a new content field.
type CreateContentFieldRequest struct {
	Name     string              `json:"name"     validate:"required,min=1,max=255"`
	Slug     *string             `json:"slug"     validate:"omitempty,max=255"`
	Type     string              `json:"type"     validate:"required,min=1,max=100"`
	Required bool                `json:"required"`
	Position *int                `json:"position"`
	Config   *models.FieldConfig `json:"config"`
}

// UpdateContentFieldRequest contains the patchable fields on a content field.
type UpdateContentFieldRequest struct {
	Name     *string             `json:"name"     validate:"omitempty,min=1,max=255"`
	Slug     *string             `json:"slug"     validate:"omitempty,max=255"`
	Type     *string             `json:"type"     validate:"omitempty,min=1,max=100"`
	Required *bool               `json:"required"`
	Position *int                `json:"position"`
	Config   *models.FieldConfig `json:"config"`
}

// ReorderContentFieldsRequest sets explicit field display ordering.
type ReorderContentFieldsRequest struct {
	FieldIDs []string `json:"fieldIds" validate:"required,min=1"`
}

// CreateContentItemRequest is the request payload for creating a content item.
type CreateContentItemRequest struct {
	FieldValues []models.ContentFieldValue `json:"fieldValues" validate:"omitempty"`
	Data        map[string]any             `json:"data"        validate:"omitempty"`
	Slug        string                     `json:"slug"        validate:"omitempty,max=255"`
	Title       string                     `json:"title"       validate:"omitempty,max=255"`
	Status      *string                    `json:"status"      validate:"omitempty,oneof=draft published archived"`
	Published   *bool                      `json:"published"`
}

// UpdateContentItemRequest is the request payload for patching a content item.
type UpdateContentItemRequest struct {
	FieldValues []models.ContentFieldValue `json:"fieldValues" validate:"omitempty"`
	Data        map[string]any             `json:"data"        validate:"omitempty"`
	Slug        *string                    `json:"slug"        validate:"omitempty,min=1,max=255"`
	Title       *string                    `json:"title"       validate:"omitempty,min=1,max=255"`
	Status      *string                    `json:"status"      validate:"omitempty,oneof=draft published archived"`
	Published   *bool                      `json:"published"`
}

// BulkContentItemsRequest is the request payload for bulk content item operations.
type BulkContentItemsRequest struct {
	Action string   `json:"action" validate:"required,oneof=publish unpublish archive delete"`
	IDs    []string `json:"ids"    validate:"required,min=1,max=200"`
}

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
