package httpx

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

// ProjectAccessReader resolves a user's membership on a project from persistence.
type ProjectAccessReader interface {
	GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

type projectAccessLookup struct {
	projects ProjectAccessReader
	mapErr   func(error) error
}

// MapDefaultProjectAccessError maps standard repository errors (not found, unauthorized)
// to authz.ErrNotFound or authz.ErrForbidden.
func MapDefaultProjectAccessError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, authz.ErrNotFound) || errors.Is(err, gorm.ErrRecordNotFound) || strings.Contains(err.Error(), "project not found") {
		return authz.ErrNotFound
	}
	if errors.Is(err, authz.ErrForbidden) || strings.Contains(err.Error(), "unauthorized") {
		return authz.ErrForbidden
	}
	return err
}

// NewProjectAccessAuthorizer adapts a ProjectAccessReader into an *authz.Authorizer.
// If mapErr is nil, MapDefaultProjectAccessError is used.
func NewProjectAccessAuthorizer(projects ProjectAccessReader, mapErr func(error) error) *authz.Authorizer {
	if mapErr == nil {
		mapErr = MapDefaultProjectAccessError
	}
	return authz.NewAuthorizer(&projectAccessLookup{
		projects: projects,
		mapErr:   mapErr,
	})
}

func (l *projectAccessLookup) LookupProjectAccess(ctx context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if l.projects == nil {
		return nil, errors.New("project repository is not configured")
	}
	access, err := l.projects.GetAccess(ctx, projectID, userID)
	if err != nil {
		return nil, l.mapErr(err)
	}
	if access == nil {
		return nil, authz.ErrNotFound
	}
	role := authz.Role(access.Role)
	perms := access.Permissions
	if len(perms) == 0 {
		perms = authz.PermissionsForRole(role)
	}
	return &authz.SubjectAccess{
		UserID:         userID,
		ProjectID:      projectID,
		Role:           role,
		IsOwner:        access.IsOwner,
		IsCollaborator: access.IsCollaborator,
		Permissions:    perms,
	}, nil
}
