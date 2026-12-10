package services

import (
	"context"
	"errors"

	"my-go-app/internal/repositories"
)

// resolveProjectVisibility checks that projectID can be read by userID: the
// user owns or collaborates on it (published or not), or it is published. The
// bool reports member access (owner or collaborator). It returns
// repositories.ErrProjectNotFound otherwise, so unpublished projects are not
// revealed to strangers. An empty userID only passes for published projects.
func resolveProjectVisibility(ctx context.Context, projects repositories.ProjectRepositoryInterface, projectID, userID string) (bool, error) {
	if userID != "" {
		project, err := projects.GetWithAccess(ctx, projectID, userID)
		if err == nil && project != nil {
			return true, nil
		}
		if err != nil && !errors.Is(err, repositories.ErrProjectNotFound) && !errors.Is(err, repositories.ErrProjectUnauthorized) {
			return false, err
		}
	}
	project, err := projects.GetPublicByID(ctx, projectID)
	if err != nil {
		return false, err
	}
	if project == nil {
		return false, repositories.ErrProjectNotFound
	}
	return false, nil
}

// ensureProjectVisible is resolveProjectVisibility for callers that only need
// the error.
func ensureProjectVisible(ctx context.Context, projects repositories.ProjectRepositoryInterface, projectID, userID string) error {
	_, err := resolveProjectVisibility(ctx, projects, projectID, userID)
	return err
}
