package repositories

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"my-go-app/internal/models"
)

type UserIntegrationRepository struct{ db *gorm.DB }

func NewUserIntegrationRepository(db *gorm.DB) UserIntegrationRepositoryInterface {
	return &UserIntegrationRepository{db: db}
}

// Get returns nil, nil when the user has no integration for provider.
func (r *UserIntegrationRepository) Get(ctx context.Context, userID, provider string) (*models.UserIntegration, error) {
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

func (r *UserIntegrationRepository) Upsert(ctx context.Context, in *models.UserIntegration) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "UserId"}, {Name: "Provider"}},
		DoUpdates: clause.AssignmentColumns([]string{"SecretCipher", "AccountHandle", "UpdatedAt"}),
	}).Create(in).Error
}

func (r *UserIntegrationRepository) Delete(ctx context.Context, userID, provider string) error {
	return r.db.WithContext(ctx).
		Where(`"UserId" = ? AND "Provider" = ?`, userID, provider).
		Delete(&models.UserIntegration{}).Error
}
