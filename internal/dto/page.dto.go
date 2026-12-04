package dto

import "encoding/json"

type CreatePageRequest struct {
	// Id lets the client choose the page id (for optimistic UI); generated when empty.
	Id            string          `json:"id"            validate:"omitempty,uuid"`
	Styles        json.RawMessage `json:"styles"        validate:"omitempty"`
	Name          string          `json:"name"          validate:"required,min=1,max=255"`
	Slug          *string         `json:"slug"          validate:"omitempty,max=255"`
	Type          string          `json:"type"          validate:"required,min=1,max=100"`
	ContentTypeId *string         `json:"contentTypeId" validate:"omitempty,max=255"`
	RequireAuth   *bool           `json:"requireAuth"`
	AllowedRoles  []string        `json:"allowedRoles"`
	CodePreamble  json.RawMessage `json:"codePreamble,omitempty"`
}

type UpdatePageRequest struct {
	Styles        json.RawMessage `json:"styles"        validate:"omitempty"`
	Name          *string         `json:"name"          validate:"omitempty,min=1,max=255"`
	Slug          *string         `json:"slug"          validate:"omitempty,max=255"`
	Type          *string         `json:"type"          validate:"omitempty,min=1,max=100"`
	ContentTypeId *string         `json:"contentTypeId" validate:"omitempty,max=255"`
	RequireAuth   *bool           `json:"requireAuth"`
	AllowedRoles  []string        `json:"allowedRoles"`
	CodePreamble  json.RawMessage `json:"codePreamble,omitempty"`
}
