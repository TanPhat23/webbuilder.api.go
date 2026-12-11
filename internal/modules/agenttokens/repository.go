package agenttokens

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"my-go-app/internal/models"
)

// Repository persists and queries personal agent tokens in PostgreSQL.
// It satisfies both Store and middleware.AgentTokenLookup.
type Repository struct{ db *gorm.DB }

// NewRepository constructs an agent token Repository backed by db.
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(ctx context.Context, t *models.AgentToken) error {
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *Repository) ListActiveByUser(ctx context.Context, userID string) ([]models.AgentToken, error) {
	var out []models.AgentToken
	err := r.db.WithContext(ctx).
		Where(`"UserId" = ? AND "RevokedAt" IS NULL`, userID).
		Order(`"CreatedAt" DESC`).
		Find(&out).Error
	return out, err
}

// Revoke marks the user's token revoked. It reports false when there is no such
// active token for that user.
func (r *Repository) Revoke(ctx context.Context, userID, id string) (bool, error) {
	res := r.db.WithContext(ctx).Model(&models.AgentToken{}).
		Where(`"Id" = ? AND "UserId" = ? AND "RevokedAt" IS NULL`, id, userID).
		Update("RevokedAt", time.Now())
	return res.RowsAffected > 0, res.Error
}

func (r *Repository) GetActiveByHash(ctx context.Context, hash string) (*models.AgentToken, error) {
	var out models.AgentToken
	err := r.db.WithContext(ctx).
		Where(`"TokenHash" = ? AND "RevokedAt" IS NULL`, hash).
		First(&out).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

func (r *Repository) Touch(ctx context.Context, id string, at time.Time) error {
	return r.db.WithContext(ctx).
		Model(&models.AgentToken{}).
		Where(`"Id" = ?`, id).
		Update("LastUsedAt", at).Error
}
