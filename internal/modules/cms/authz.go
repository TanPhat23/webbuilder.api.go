package cms

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
)

// ProjectAccessGetter resolves a user's role and permissions on a project.
type ProjectAccessGetter interface {
	GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

// ProjectGetter resolves project RBAC access and loads published project metadata.
type ProjectGetter interface {
	ProjectAccessGetter
	httpx.PublicProjectGetter
}

func isProjectNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, authz.ErrNotFound) ||
		errors.Is(err, gorm.ErrRecordNotFound) ||
		strings.Contains(err.Error(), "project not found")
}

func authorizeProjectPerm(ctx context.Context, projects ProjectAccessGetter, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return httpx.NewProjectAccessAuthorizer(projects, nil).Authorize(ctx, projectID, userID, perm)
}
