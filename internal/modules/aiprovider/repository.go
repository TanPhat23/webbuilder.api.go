package aiprovider

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"my-go-app/internal/models"
)

const providerDBPrefix = "ai:"

// Store persists encrypted per-user AI provider credentials in public."UserIntegration".
type Store interface {
	Get(ctx context.Context, userID, provider string) (*models.UserIntegration, error)
	ListByPrefix(ctx context.Context, userID, prefix string) ([]models.UserIntegration, error)
	Upsert(ctx context.Context, in *models.UserIntegration) error
	Delete(ctx context.Context, userID, provider string) error
}

// Repository is the GORM-backed Store implementation.
type Repository struct{ db *gorm.DB }

// NewRepository constructs an aiprovider Repository backed by db.
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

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

func (r *Repository) ListByPrefix(ctx context.Context, userID, prefix string) ([]models.UserIntegration, error) {
	var out []models.UserIntegration
	err := r.db.WithContext(ctx).
		Where(`"UserId" = ? AND "Provider" LIKE ?`, userID, prefix+"%").
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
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
