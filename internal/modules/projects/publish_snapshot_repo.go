package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"my-go-app/internal/models"
	"my-go-app/pkg/ids"
)

var (
	ErrCustomDomainTaken       = errors.New("this custom domain is already in use")
	ErrInvalidCustomDomain     = errors.New("invalid custom domain")
	ErrSnapshotNotFound        = errors.New("publish snapshot not found")
	ErrDomainNotConfigured     = errors.New("no custom domain is configured on this project")
	ErrDomainVerificationFailed = errors.New("DNS verification did not find matching TXT or CNAME record")
)

// GetActivePublishSnapshot returns the active PublishSnapshot for projectID, or nil if none is set.
func (r *GormProjectRepository) GetActivePublishSnapshot(ctx context.Context, projectID string) (*models.PublishSnapshot, error) {
	if projectID == "" {
		return nil, nil
	}
	project, err := gorm.G[models.Project](r.db).
		Select(`"Id"`, `"ActiveSnapshotId"`).
		Where(`"Id" = ? AND "Published" = true AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("failed to load project active snapshot id: %w", err)
	}
	if project.ActiveSnapshotId == nil || *project.ActiveSnapshotId == "" {
		return nil, nil
	}
	snap, err := gorm.G[models.PublishSnapshot](r.db).
		Where(`"Id" = ? AND "ProjectId" = ?`, *project.ActiveSnapshotId, projectID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to load active publish snapshot: %w", err)
	}
	return &snap, nil
}

func (r *GormProjectRepository) applyActiveSnapshotToProject(ctx context.Context, project *models.Project) error {
	if project == nil || project.ActiveSnapshotId == nil || *project.ActiveSnapshotId == "" {
		return nil
	}
	snap, err := gorm.G[models.PublishSnapshot](r.db).
		Where(`"Id" = ? AND "ProjectId" = ?`, *project.ActiveSnapshotId, project.ID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return fmt.Errorf("failed to load active snapshot for project: %w", err)
	}
	project.Styles = snap.Styles
	project.Header = snap.Header
	if len(snap.Logic) > 0 {
		project.Logic = snap.Logic
	}
	return nil
}

func (r *GormProjectRepository) GetPublicByDomain(ctx context.Context, domain string) (*models.Project, error) {
	cleaned, ok, err := models.NormalizeCustomDomain(domain)
	if err != nil || !ok {
		return nil, ErrProjectNotFound
	}
	project, err := gorm.G[models.Project](r.db).
		Where(`LOWER("CustomDomain") = ? AND "CustomDomainVerified" = true AND "Published" = true AND "DeletedAt" IS NULL`, cleaned).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("failed to get public project by domain: %w", err)
	}
	if err := r.applyActiveSnapshotToProject(ctx, &project); err != nil {
		return nil, err
	}
	project.ComputeHasUnpublishedChanges()
	return &project, nil
}

func (r *GormProjectRepository) CreatePublishSnapshot(ctx context.Context, projectID, userID, note string) (*models.PublishSnapshot, *models.Project, error) {
	if projectID == "" {
		return nil, nil, errors.New("projectID is required")
	}

	var createdSnap models.PublishSnapshot
	var updatedProject models.Project

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		project, err := gorm.G[models.Project](tx, clause.Locking{Strength: "UPDATE"}).
			Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
			First(ctx)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProjectNotFound
			}
			return fmt.Errorf("failed to lock project for publish: %w", err)
		}

		pages, err := gorm.G[models.Page](tx).
			Where(`"ProjectId" = ? AND "DeletedAt" IS NULL`, projectID).
			Order(`"CreatedAt" ASC`).
			Find(ctx)
		if err != nil {
			return fmt.Errorf("failed to load pages for publish snapshot: %w", err)
		}

		elements, err := gorm.G[models.Element](tx).
			Where(`"PageId" IN (SELECT "Id" FROM "Page" WHERE "ProjectId" = ? AND "DeletedAt" IS NULL)`, projectID).
			Order(`"OrderKey" COLLATE "C" ASC, "Order" ASC, "Id" ASC`).
			Find(ctx)
		if err != nil {
			return fmt.Errorf("failed to load elements for publish snapshot: %w", err)
		}

		pagesJSON, err := json.Marshal(pages)
		if err != nil {
			return fmt.Errorf("failed to marshal snapshot pages: %w", err)
		}
		elementsJSON, err := json.Marshal(elements)
		if err != nil {
			return fmt.Errorf("failed to marshal snapshot elements: %w", err)
		}

		var maxVer int
		if err := tx.WithContext(ctx).
			Model(&models.PublishSnapshot{}).
			Select(`COALESCE(MAX("Version"), 0)`).
			Where(`"ProjectId" = ?`, projectID).
			Scan(&maxVer).Error; err != nil {
			return fmt.Errorf("failed to compute next snapshot version: %w", err)
		}

		now := time.Now().UTC()
		snapID, err := ids.NewV7()
		if err != nil {
			return fmt.Errorf("failed to generate snapshot id: %w", err)
		}
		createdSnap = models.PublishSnapshot{
			ID:          snapID,
			ProjectId:   projectID,
			Version:     maxVer + 1,
			Note:        note,
			PublishedBy: userID,
			Pages:       pagesJSON,
			Elements:    elementsJSON,
			Styles:      project.Styles,
			Header:      project.Header,
			Logic:       project.Logic,
			CreatedAt:   now,
		}
		if err := gorm.G[models.PublishSnapshot](tx).Create(ctx, &createdSnap); err != nil {
			return fmt.Errorf("failed to create publish snapshot: %w", err)
		}

		if err := tx.WithContext(ctx).
			Model(&models.Project{}).
			Where(`"Id" = ?`, projectID).
			Updates(map[string]any{
				"Published":        true,
				"ActiveSnapshotId": snapID,
				"PublishedAt":      now,
				"UpdatedAt":        now,
			}).Error; err != nil {
			return fmt.Errorf("failed to update project publish state: %w", err)
		}

		updatedProject = project
		updatedProject.Published = true
		updatedProject.ActiveSnapshotId = &snapID
		updatedProject.PublishedAt = &now
		if updatedProject.AuditFields == nil {
			updatedProject.AuditFields = &models.AuditFields{}
		}
		updatedProject.AuditFields.UpdatedAt = now
		updatedProject.ComputeHasUnpublishedChanges()
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &createdSnap, &updatedProject, nil
}

func (r *GormProjectRepository) Unpublish(ctx context.Context, projectID string) (*models.Project, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	res := r.db.WithContext(ctx).
		Model(&models.Project{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		Updates(map[string]any{"Published": false, "UpdatedAt": time.Now().UTC()})
	if res.Error != nil {
		return nil, fmt.Errorf("failed to unpublish project: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrProjectNotFound
	}
	project, err := gorm.G[models.Project](r.db).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to reload unpublished project: %w", err)
	}
	project.ComputeHasUnpublishedChanges()
	return &project, nil
}

func (r *GormProjectRepository) ListPublishSnapshots(ctx context.Context, projectID string) ([]models.PublishSnapshotSummary, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	project, err := gorm.G[models.Project](r.db).
		Select(`"Id"`, `"ActiveSnapshotId"`).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("failed to load project: %w", err)
	}
	var snaps []models.PublishSnapshot
	if err := r.db.WithContext(ctx).
		Select(`"Id"`, `"ProjectId"`, `"Version"`, `"Note"`, `"PublishedBy"`, `"CreatedAt"`).
		Where(`"ProjectId" = ?`, projectID).
		Order(`"Version" DESC`).
		Limit(25).
		Find(&snaps).Error; err != nil {
		return nil, fmt.Errorf("failed to list publish snapshots: %w", err)
	}
	activeID := ""
	if project.ActiveSnapshotId != nil {
		activeID = *project.ActiveSnapshotId
	}
	out := make([]models.PublishSnapshotSummary, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, models.PublishSnapshotSummary{
			ID:          s.ID,
			ProjectId:   s.ProjectId,
			Version:     s.Version,
			Note:        s.Note,
			PublishedBy: s.PublishedBy,
			CreatedAt:   s.CreatedAt,
			IsActive:    s.ID == activeID,
		})
	}
	return out, nil
}

func (r *GormProjectRepository) RollbackPublishSnapshot(ctx context.Context, projectID, snapshotID string) (*models.Project, error) {
	if projectID == "" || snapshotID == "" {
		return nil, errors.New("projectID and snapshotID are required")
	}
	snap, err := gorm.G[models.PublishSnapshot](r.db).
		Select(`"Id"`, `"ProjectId"`).
		Where(`"Id" = ? AND "ProjectId" = ?`, snapshotID, projectID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSnapshotNotFound
		}
		return nil, fmt.Errorf("failed to find snapshot: %w", err)
	}
	now := time.Now().UTC()
	res := r.db.WithContext(ctx).
		Model(&models.Project{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		Updates(map[string]any{
			"Published":        true,
			"ActiveSnapshotId": snap.ID,
			"PublishedAt":      now,
			"UpdatedAt":        now,
		})
	if res.Error != nil {
		return nil, fmt.Errorf("failed to rollback publish snapshot: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrProjectNotFound
	}
	project, err := gorm.G[models.Project](r.db).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to reload project: %w", err)
	}
	project.ComputeHasUnpublishedChanges()
	return &project, nil
}

func (r *GormProjectRepository) UpdateCustomDomain(ctx context.Context, projectID string, domain *string, token *string) (*models.Project, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	updates := map[string]any{
		"CustomDomain":         domain,
		"CustomDomainVerified": false,
		"CustomDomainToken":    token,
		"UpdatedAt":            time.Now().UTC(),
	}
	res := r.db.WithContext(ctx).
		Model(&models.Project{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		Updates(updates)
	if res.Error != nil {
		if mapped := mapProjectConstraintError(res.Error); mapped != nil {
			return nil, mapped
		}
		return nil, fmt.Errorf("failed to update custom domain: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrProjectNotFound
	}
	project, err := gorm.G[models.Project](r.db).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to reload project: %w", err)
	}
	project.ComputeHasUnpublishedChanges()
	return &project, nil
}

func (r *GormProjectRepository) MarkCustomDomainVerified(ctx context.Context, projectID string) (*models.Project, error) {
	if projectID == "" {
		return nil, errors.New("projectID is required")
	}
	res := r.db.WithContext(ctx).
		Model(&models.Project{}).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		Updates(map[string]any{
			"CustomDomainVerified": true,
			"UpdatedAt":            time.Now().UTC(),
		})
	if res.Error != nil {
		return nil, fmt.Errorf("failed to mark domain verified: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrProjectNotFound
	}
	project, err := gorm.G[models.Project](r.db).
		Where(`"Id" = ? AND "DeletedAt" IS NULL`, projectID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to reload project: %w", err)
	}
	project.ComputeHasUnpublishedChanges()
	return &project, nil
}
