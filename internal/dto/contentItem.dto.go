package dto

import "my-go-app/internal/models"

type CreateContentItemRequest struct {
	FieldValues []models.ContentFieldValue `json:"fieldValues" validate:"omitempty"`
	Data        map[string]any             `json:"data"        validate:"omitempty"`
	Slug        string                     `json:"slug"        validate:"omitempty,max=255"`
	Title       string                     `json:"title"       validate:"omitempty,max=255"`
	Status      *string                    `json:"status"      validate:"omitempty,oneof=draft published archived"`
	Published   *bool                      `json:"published"`
}

type UpdateContentItemRequest struct {
	FieldValues []models.ContentFieldValue `json:"fieldValues" validate:"omitempty"`
	Data        map[string]any             `json:"data"        validate:"omitempty"`
	Slug        *string                    `json:"slug"        validate:"omitempty,min=1,max=255"`
	Title       *string                    `json:"title"       validate:"omitempty,min=1,max=255"`
	Status      *string                    `json:"status"      validate:"omitempty,oneof=draft published archived"`
	Published   *bool                      `json:"published"`
}

type BulkContentItemsRequest struct {
	Action string   `json:"action" validate:"required,oneof=publish unpublish archive delete"`
	IDs    []string `json:"ids"    validate:"required,min=1,max=200"`
}
