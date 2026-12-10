package services

import (
	"context"
	"errors"
	"testing"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

func TestProjectService_AuthConfigRequiresOwnerSettingsPermission(t *testing.T) {
	ctx := context.Background()
	rawCfg := []byte(`{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123"}`)

	for _, role := range []models.CollaboratorRole{models.RoleViewer, models.RoleEditor} {
		updateCalled := false
		projRepo := &fkProjectRepo{
			OnGetAccess: func(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
				return &models.ProjectAccess{
					UserId:         userID,
					ProjectId:      projectID,
					Role:           role,
					IsCollaborator: true,
				}, nil
			},
			OnUpdateFields: func(context.Context, string, string, map[string]any) (*models.Project, error) {
				updateCalled = true
				return &models.Project{}, nil
			},
		}
		svc := NewProjectService(projRepo, nil, nil)
		_, err := svc.UpdateFieldsForUser(ctx, "proj-1", "collab-1", map[string]any{
			"AuthConfig": rawCfg,
		})
		if !errors.Is(err, authz.ErrForbidden) {
			t.Fatalf("role %s: expected authz.ErrForbidden on AuthConfig update, got %v", role, err)
		}
		if updateCalled {
			t.Fatalf("role %s: repo UpdateFields must not be called on forbidden AuthConfig update", role)
		}
	}

	ownerUpdated := false
	ownerRepo := &fkProjectRepo{
		OnGetAccess: func(_ context.Context, projectID, userID string) (*models.ProjectAccess, error) {
			return &models.ProjectAccess{
				UserId:    userID,
				ProjectId: projectID,
				Role:      models.RoleOwner,
				IsOwner:   true,
			}, nil
		},
		OnUpdateFields: func(context.Context, string, string, map[string]any) (*models.Project, error) {
			ownerUpdated = true
			return &models.Project{ID: "proj-1"}, nil
		},
	}
	ownerSvc := NewProjectService(ownerRepo, nil, nil)
	if _, err := ownerSvc.UpdateFieldsForUser(ctx, "proj-1", "owner-1", map[string]any{
		"AuthConfig": rawCfg,
	}); err != nil {
		t.Fatalf("owner expected nil error on AuthConfig update, got %v", err)
	}
	if !ownerUpdated {
		t.Fatal("expected owner AuthConfig update to persist")
	}
}
