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

// NewAuthorizer creates an *Authorizer backed by projects.
func NewAuthorizer(projects ProjectAccessReader) *Authorizer {
	return httpx.NewProjectAccessAuthorizer(projects, func(err error) error {
		if errors.Is(err, ErrProjectNotFound) {
			return authz.ErrNotFound
		}
		if errors.Is(err, ErrProjectUnauthorized) {
			return authz.ErrForbidden
		}
		return err
	})
}

func authorizeProjectPerm(ctx context.Context, projects ProjectAccessReader, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return NewAuthorizer(projects).Authorize(ctx, projectID, userID, perm)
}
