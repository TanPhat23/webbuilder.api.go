package editor

import "encoding/json"

// CreatePageRequest is the JSON payload for creating a page.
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

// UpdatePageRequest is the JSON payload for updating a page.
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

// CreateCustomElementRequest is the JSON payload for creating a custom element.
type CreateCustomElementRequest struct {
	Structure    json.RawMessage `json:"structure"    validate:"required"`
	DefaultProps json.RawMessage `json:"defaultProps" validate:"omitempty"`
	Name         string          `json:"name"         validate:"required,min=1,max=255"`
	Version      string          `json:"version"      validate:"omitempty,min=1,max=50"`
	TypeId       *string         `json:"typeId"       validate:"omitempty,min=1,max=255"`
	Description  *string         `json:"description"  validate:"omitempty,min=1,max=1000"`
	Category     *string         `json:"category"     validate:"omitempty,min=1,max=100"`
	Icon         *string         `json:"icon"         validate:"omitempty,min=1,max=255"`
	Thumbnail    *string         `json:"thumbnail"    validate:"omitempty,min=1,max=255"`
	Tags         *string         `json:"tags"         validate:"omitempty,min=1,max=500"`
	IsPublic     bool            `json:"isPublic"`
}

// UpdateCustomElementRequest is the JSON payload for updating a custom element.
type UpdateCustomElementRequest struct {
	Structure    json.RawMessage `json:"structure"    validate:"omitempty"`
	DefaultProps json.RawMessage `json:"defaultProps" validate:"omitempty"`
	Name         *string         `json:"name"         validate:"omitempty,min=1,max=255"`
	TypeId       *string         `json:"typeId"       validate:"omitempty,min=1,max=255"`
	Description  *string         `json:"description"  validate:"omitempty,min=1,max=1000"`
	Category     *string         `json:"category"     validate:"omitempty,min=1,max=100"`
	Icon         *string         `json:"icon"         validate:"omitempty,min=1,max=255"`
	Thumbnail    *string         `json:"thumbnail"    validate:"omitempty,min=1,max=255"`
	Tags         *string         `json:"tags"         validate:"omitempty,min=1,max=500"`
	IsPublic     *bool           `json:"isPublic"`
	Version      *string         `json:"version"      validate:"omitempty,min=1,max=50"`
}

// DuplicateCustomElementRequest is the JSON payload for duplicating a custom element.
type DuplicateCustomElementRequest struct {
	NewName string `json:"newName" validate:"required,min=1,max=255"`
}

// CreateCustomElementTypeRequest is the JSON payload for creating a custom element type.
type CreateCustomElementTypeRequest struct {
	Name        string  `json:"name"        validate:"required,min=1,max=255"`
	Description *string `json:"description" validate:"omitempty,min=1,max=1000"`
	Category    *string `json:"category"    validate:"omitempty,min=1,max=100"`
	Icon        *string `json:"icon"        validate:"omitempty,min=1,max=255"`
}

// UpdateCustomElementTypeRequest is the JSON payload for updating a custom element type.
type UpdateCustomElementTypeRequest struct {
	Name        *string `json:"name"        validate:"omitempty,min=1,max=255"`
	Description *string `json:"description" validate:"omitempty,min=1,max=1000"`
	Category    *string `json:"category"    validate:"omitempty,min=1,max=100"`
	Icon        *string `json:"icon"        validate:"omitempty,min=1,max=255"`
}

// SaveSnapshotRequest is the JSON payload for saving a snapshot.
type SaveSnapshotRequest struct {
	Elements  []any  `json:"elements"  validate:"required,min=1"`
	Name      string `json:"name"      validate:"required,min=1,max=255"`
	Type      string `json:"type"      validate:"omitempty,min=1,max=100"`
	Id        string `json:"id"        validate:"required,min=1,max=255"`
	Timestamp int64  `json:"timestamp"`
}

// CreateEventWorkflowRequest is the JSON payload for creating an event workflow.
type CreateEventWorkflowRequest struct {
	CanvasData  json.RawMessage `json:"canvasData"  validate:"omitempty"`
	Handlers    json.RawMessage `json:"handlers"    validate:"omitempty"`
	ProjectID   string          `json:"projectId"   validate:"required,min=1"`
	Name        string          `json:"name"        validate:"required,min=1,max=255"`
	Description *string         `json:"description" validate:"omitempty,min=1,max=1000"`
	Enabled     *bool           `json:"enabled"`
}

// UpdateEventWorkflowRequest is the JSON payload for updating an event workflow.
type UpdateEventWorkflowRequest struct {
	CanvasData  json.RawMessage `json:"canvasData"  validate:"omitempty"`
	Handlers    json.RawMessage `json:"handlers"    validate:"omitempty"`
	Name        *string         `json:"name"        validate:"omitempty,min=1,max=255"`
	Description *string         `json:"description" validate:"omitempty,min=1,max=1000"`
	Enabled     *bool           `json:"enabled"`
}

// UpdateEventWorkflowEnabledRequest is the JSON payload for toggling workflow enabled status.
type UpdateEventWorkflowEnabledRequest struct {
	Enabled *bool `json:"enabled"`
}

// CreateElementEventWorkflowRequest is the JSON payload for linking an element to a workflow.
type CreateElementEventWorkflowRequest struct {
	ElementID  string `json:"elementId"  validate:"required,min=1,max=255"`
	WorkflowID string `json:"workflowId" validate:"required,min=1,max=255"`
	EventName  string `json:"eventName"  validate:"required,min=1,max=255"`
}

// UpdateElementEventWorkflowRequest is the JSON payload for updating an element event workflow link.
type UpdateElementEventWorkflowRequest struct {
	EventName string `json:"eventName" validate:"required,min=1,max=255"`
}
