package dto

import "my-go-app/internal/models"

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
