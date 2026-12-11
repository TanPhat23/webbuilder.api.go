package cms

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrContentTypeNotFound is returned when a content type is not found.
	ErrContentTypeNotFound = errors.New("content type not found")
	// ErrContentTypeDuplicate is returned when a content type with the same name or slug already exists.
	ErrContentTypeDuplicate = errors.New("content type with this name already exists")

	// ErrContentFieldNotFound is returned when a content field is not found.
	ErrContentFieldNotFound = errors.New("content field not found")
	// ErrContentFieldDuplicate is returned when a content field with the same name already exists for this content type.
	ErrContentFieldDuplicate = errors.New("content field with this name already exists for this content type")

	// ErrContentItemNotFound is returned when a content item is not found.
	ErrContentItemNotFound = errors.New("content item not found")
	// ErrContentItemDuplicate is returned when a content item with the same slug already exists.
	ErrContentItemDuplicate = errors.New("content item with this slug already exists")

	// ErrContentFieldValueNotFound is returned when a content field value is not found.
	ErrContentFieldValueNotFound = errors.New("content field value not found")

	// Public collection access and validation errors.
	ErrCollectionPublicReadDisabled   = errors.New("public read is disabled for this collection")
	ErrCollectionPublicCreateDisabled = errors.New("public form submissions are disabled for this collection")
	ErrCollectionRateLimited          = errors.New("rate limit exceeded")
	ErrCollectionAuthRequired         = errors.New("authentication is required for this collection")
	ErrCollectionForbidden            = errors.New("you do not have the required role for this collection")
)

// ValidationError holds per-field validation errors for public collection submissions.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	return "validation failed"
}

// FieldValidationErrors maps field name -> human-readable error message.
type FieldValidationErrors map[string]string

func (e FieldValidationErrors) Error() string {
	if len(e) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e))
	for k, v := range e {
		parts = append(parts, fmt.Sprintf("%s: %s", k, v))
	}
	return "validation failed: " + strings.Join(parts, "; ")
}
