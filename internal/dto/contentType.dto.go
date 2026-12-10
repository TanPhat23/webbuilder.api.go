package dto

import "my-go-app/internal/models"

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
