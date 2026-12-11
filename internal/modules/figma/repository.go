package figma

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"my-go-app/internal/models"
)

// Repository persists per-user third-party credentials in PostgreSQL.
type Repository struct{ db *gorm.DB }

// NewRepository constructs a Figma integration Repository backed by db.
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Get returns nil, nil when the user has no integration for provider.
func (r *Repository) Get(ctx context.Context, userID, provider string) (*models.UserIntegration, error) {
	var out models.UserIntegration
	err := r.db.WithContext(ctx).
		Where(`"UserId" = ? AND "Provider" = ?`, userID, provider).
		First(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Repository) Upsert(ctx context.Context, in *models.UserIntegration) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "UserId"}, {Name: "Provider"}},
		DoUpdates: clause.AssignmentColumns([]string{"SecretCipher", "AccountHandle", "UpdatedAt"}),
	}).Create(in).Error
}

func (r *Repository) Delete(ctx context.Context, userID, provider string) error {
	return r.db.WithContext(ctx).
		Where(`"UserId" = ? AND "Provider" = ?`, userID, provider).
		Delete(&models.UserIntegration{}).Error
}
