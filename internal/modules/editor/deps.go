package editor

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

const (
	defaultBatchSize = 500
	defaultPageSize  = 20
	maxPageSize      = 100
)

var (
	// ErrProjectNotFound indicates the target project does not exist or is not visible to the caller.
	ErrProjectNotFound = errors.New("project not found")
	// ErrProjectUnauthorized indicates the caller lacks access to the target project.
	ErrProjectUnauthorized = errors.New("unauthorized access to project")
)

// ProjectAccess defines the narrow project-domain operations required by the editor module.
type ProjectAccess interface {
	GetWithAccess(ctx context.Context, projectID, userID string) (*models.Project, error)
	GetPublicByID(ctx context.Context, projectID string) (*models.Project, error)
	GetAccess(ctx context.Context, projectID, userID string) (*models.ProjectAccess, error)
}

// ElementProjectAccess defines the project lookup operations needed by element HTTP endpoints.
type ElementProjectAccess interface {
	GetWithAccess(ctx context.Context, projectID, userID string) (*models.Project, error)
	GetPublicByID(ctx context.Context, projectID string) (*models.Project, error)
}

// ProjectAccessChecker verifies whether a user has access to a project.
type ProjectAccessChecker interface {
	GetWithAccess(ctx context.Context, projectID, userID string) (*models.Project, error)
}

func isProjectNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrProjectNotFound) ||
		errors.Is(err, authz.ErrNotFound) ||
		errors.Is(err, gorm.ErrRecordNotFound) ||
		strings.Contains(err.Error(), "project not found")
}

func isProjectUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrProjectUnauthorized) ||
		errors.Is(err, authz.ErrForbidden) ||
		strings.Contains(err.Error(), "unauthorized")
}

type projectAccessLookup struct {
	projects ProjectAccess
}

func newProjectAuthorizer(projects ProjectAccess) *authz.Authorizer {
	return authz.NewAuthorizer(&projectAccessLookup{projects: projects})
}

func (l *projectAccessLookup) LookupProjectAccess(ctx context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if l.projects == nil {
		return nil, errors.New("project repository is not configured")
	}
	access, err := l.projects.GetAccess(ctx, projectID, userID)
	if err != nil {
		if isProjectNotFound(err) {
			return nil, authz.ErrNotFound
		}
		if isProjectUnauthorized(err) {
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

func authorizeProjectPerm(ctx context.Context, projects ProjectAccess, projectID, userID string, perm authz.Permission) (*authz.SubjectAccess, error) {
	return newProjectAuthorizer(projects).Authorize(ctx, projectID, userID, perm)
}

// resolveProjectVisibility checks that projectID can be read by userID: the
// user owns or collaborates on it (published or not), or it is published. The
// bool reports member access (owner or collaborator).
func resolveProjectVisibility(ctx context.Context, projects ElementProjectAccess, projectID, userID string) (bool, error) {
	if projects == nil {
		return false, errors.New("project repository is not configured")
	}
	if userID != "" {
		project, err := projects.GetWithAccess(ctx, projectID, userID)
		if err == nil && project != nil {
			return true, nil
		}
		if err != nil && !isProjectNotFound(err) && !isProjectUnauthorized(err) {
			return false, err
		}
	}
	project, err := projects.GetPublicByID(ctx, projectID)
	if err != nil {
		return false, err
	}
	if project == nil {
		return false, ErrProjectNotFound
	}
	return false, nil
}

func ensureProjectVisible(ctx context.Context, projects ElementProjectAccess, projectID, userID string) error {
	_, err := resolveProjectVisibility(ctx, projects, projectID, userID)
	return err
}

func projectAccessFailure(err error) (status int, message string, ok bool) {
	switch {
	case errors.Is(err, authz.ErrUnauthorized):
		return http.StatusUnauthorized, "Unauthorized", true
	case isProjectUnauthorized(err):
		return http.StatusForbidden, "You do not have access to this project", true
	case isProjectNotFound(err):
		return http.StatusNotFound, "Project not found", true
	default:
		return 0, "", false
	}
}

func respondProjectError(c fiber.Ctx, err error, internalMsg string) error {
	if status, message, ok := projectAccessFailure(err); ok {
		return utils.SendError(c, status, message, err)
	}
	return utils.RespondError(c, err, "Project not found", internalMsg)
}

func projectAccessFiberError(err error, internalMsg string) error {
	if status, message, ok := projectAccessFailure(err); ok {
		return fiber.NewError(status, message)
	}
	return fiber.NewError(http.StatusInternalServerError, internalMsg)
}

// normalizeUpdateColumns maps JSON-style field names to model field names.
func normalizeUpdateColumns(updates map[string]any) {
	for key, value := range updates {
		if key == "" {
			continue
		}
		column := strings.ToUpper(key[:1]) + key[1:]
		if column != key {
			if _, exists := updates[column]; !exists {
				updates[column] = value
			}
			delete(updates, key)
		}
	}
}
