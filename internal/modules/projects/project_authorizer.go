package projects

import (
	"context"
	"errors"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
)

// ProjectAccessReader resolves a user's membership on a project from persistence.
type ProjectAccessReader interface {
	GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

// Authorizer evaluates project-scoped RBAC permissions and implements httpx.ProjectAuthorizer.
type Authorizer = authz.Authorizer

var _ httpx.ProjectAuthorizer = (*Authorizer)(nil)

type projectAccessLookup struct {
	projects ProjectAccessReader
}

// NewAuthorizer creates an *Authorizer backed by projects.
func NewAuthorizer(projects ProjectAccessReader) *Authorizer {
	return authz.NewAuthorizer(&projectAccessLookup{projects: projects})
}

func (l *projectAccessLookup) LookupProjectAccess(ctx context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if l.projects == nil {
		return nil, errors.New("project repository is not configured")
	}
	access, err := l.projects.GetAccess(ctx, projectID, userID)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return nil, authz.ErrNotFound
		}
		if errors.Is(err, ErrProjectUnauthorized) {
			return nil, authz.ErrForbidden
		}
		return nil, err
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

func authorizeProjectPerm(ctx context.Context, projects ProjectAccessReader, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return NewAuthorizer(projects).Authorize(ctx, projectID, userID, perm)
}
