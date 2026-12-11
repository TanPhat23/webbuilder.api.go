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
type CollectionSchemaField struct {
	Name     string              `json:"name"`
	Slug     string              `json:"slug,omitempty"`
	Type     string              `json:"type"`
	Required bool                `json:"required"`
	Position int                 `json:"position,omitempty"`
	Config   *models.FieldConfig `json:"config,omitempty"`
}

// CollectionSchema names a collection and lists its fields.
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

// collectionSchemaOf describes a collection's fields in their stored order.
func collectionSchemaOf(ct *models.ContentType) CollectionSchema {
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
