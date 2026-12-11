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

type projectAccessLookup struct {
	projects ProjectAccessGetter
}

func (l *projectAccessLookup) LookupProjectAccess(ctx context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if l.projects == nil {
		return nil, errors.New("project repository is not configured")
	}
	access, err := l.projects.GetAccess(ctx, projectID, userID)
	if err != nil {
		if isProjectNotFoundErr(err) {
			return nil, authz.ErrNotFound
		}
		if errors.Is(err, authz.ErrForbidden) || strings.Contains(err.Error(), "unauthorized") {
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

func isProjectNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, authz.ErrNotFound) ||
		errors.Is(err, gorm.ErrRecordNotFound) ||
		strings.Contains(err.Error(), "project not found")
}

func authorizeProjectPerm(ctx context.Context, projects ProjectAccessGetter, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return authz.NewAuthorizer(&projectAccessLookup{projects: projects}).Authorize(ctx, projectID, userID, perm)
}
