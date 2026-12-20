package projects

import (
	"encoding/json"

	"my-go-app/internal/models"
)

// CreateProjectRequest is the JSON payload for POST /projects.
type CreateProjectRequest struct {
	// Id lets the client choose the project id; generated when empty.
	Id          string  `json:"id"          validate:"omitempty,uuid"`
	Styles      any     `json:"styles"      validate:"omitempty"`
	Header      any     `json:"header"      validate:"omitempty"`
	Name        string  `json:"name"        validate:"required,min=1,max=255"`
	Description *string `json:"description" validate:"omitempty,min=1,max=1000"`
	Subdomain   *string `json:"subdomain"   validate:"omitempty,max=63"`
	Published   bool    `json:"published"`
}

// UpdateProjectRequest is the JSON payload for PATCH /projects/:projectid.
type UpdateProjectRequest struct {
	Styles      any             `json:"styles"      validate:"omitempty"`
	Header      any             `json:"header"      validate:"omitempty"`
	AuthConfig  json.RawMessage `json:"authConfig"  validate:"omitempty"`
	Name        *string         `json:"name"        validate:"omitempty,min=1,max=255"`
	Description *string         `json:"description" validate:"omitempty,min=1,max=1000"`
	Subdomain   *string         `json:"subdomain"   validate:"omitempty,max=63"`
	Published   *bool           `json:"published"`
}

// TransferOwnershipRequest is the JSON payload for POST /projects/:projectid/transfer-ownership.
type TransferOwnershipRequest struct {
	NewOwnerID string `json:"newOwnerId" validate:"required,min=1"`
}

// PublishProjectRequest is the optional JSON payload for POST /projects/:projectid/publish.
type PublishProjectRequest struct {
	Note string `json:"note" validate:"omitempty,max=280"`
}

// UpdateDomainRequest is the JSON payload for PATCH /projects/:projectid/domain.
type UpdateDomainRequest struct {
	CustomDomain string `json:"customDomain" validate:"omitempty,max=253"`
}

// CreateCollaboratorRequest is the JSON payload for POST /collaborators.
type CreateCollaboratorRequest struct {
	ProjectID string                  `json:"projectId" validate:"required,min=1"`
	UserID    string                  `json:"userId" validate:"required,min=1"`
	Role      models.CollaboratorRole `json:"role" validate:"required,oneof=editor viewer"`
}

// UpdateCollaboratorRoleRequest is the JSON payload for PATCH /collaborators/:collaboratorid.
type UpdateCollaboratorRoleRequest struct {
	Role models.CollaboratorRole `json:"role" validate:"required,oneof=editor viewer"`
}

// CreateInvitationRequest defines the invitation creation DTO shape.
type CreateInvitationRequest struct {
	ProjectID string                  `json:"projectId" validate:"required,min=1"`
	Email     string                  `json:"email" validate:"required,email,max=255"`
	Role      models.CollaboratorRole `json:"role" validate:"required,oneof=editor viewer"`
}

// AcceptInvitationRequest defines the invitation acceptance DTO shape.
type AcceptInvitationRequest struct {
	Token string `json:"token" validate:"required,min=1,max=255"`
}

// UpdateInvitationStatusRequest is the JSON payload for PATCH /invitations/:invitationid/status.
type UpdateInvitationStatusRequest struct {
	Status models.InvitationStatus `json:"status" validate:"required,oneof=pending accepted expired cancelled"`
}

// CollectionSchemaField is one field of a collection as preview and sites see it.
type CollectionSchemaField = models.CollectionSchemaField

// CollectionSchema names a collection and lists its fields.
type CollectionSchema = models.CollectionSchema

// collectionSchemaOf describes a collection's fields in their stored order.
func collectionSchemaOf(ct *models.ContentType) CollectionSchema {
	return models.CollectionSchemaOf(ct)
}
