package users

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"my-go-app/internal/models"
)

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// ErrUserNotFound is returned when a user record does not exist.
var ErrUserNotFound = errors.New("user not found")

// Repository provides persistence operations for user lookups and search.
type Repository interface {
	GetByID(ctx context.Context, userID string) (*models.User, error)
	GetByEmail(ctx context.Context, email string) (*models.User, error)
	GetByUsername(ctx context.Context, username string) (*models.User, error)
	Search(ctx context.Context, query string) ([]models.User, error)
}

// GormRepository persists user lookups via GORM.
type GormRepository struct {
	db *gorm.DB
}

// NewRepository constructs a GORM-backed user Repository.
func NewRepository(db *gorm.DB) *GormRepository {
	return &GormRepository{db: db}
}

func (r *GormRepository) GetByID(ctx context.Context, userID string) (*models.User, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}

	user, err := gorm.G[models.User](r.db).
		Where(`"Id" = ?`, userID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to get user by ID: %w", err)
	}

	return &user, nil
}

func (r *GormRepository) GetByEmail(ctx context.Context, email string) (*models.User, error) {
	if email == "" {
		return nil, errors.New("email is required")
	}

	user, err := gorm.G[models.User](r.db).
		Where(`"Email" = ?`, email).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}

	return &user, nil
}

// GetByUsername searches by FirstName or LastName, returning the user whose
// first name or last name matches the provided value.
func (r *GormRepository) GetByUsername(ctx context.Context, username string) (*models.User, error) {
	if username == "" {
		return nil, errors.New("username is required")
	}

	escaped := escapeLikePattern(username)
	user, err := gorm.G[models.User](r.db).
		Where(`"FirstName" ILIKE ? ESCAPE '\' OR "LastName" ILIKE ? ESCAPE '\'`, "%"+escaped+"%", "%"+escaped+"%").
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to get user by username: %w", err)
	}

	return &user, nil
}

func (r *GormRepository) Search(ctx context.Context, query string) ([]models.User, error) {
	trimmed := strings.TrimSpace(query)
	if len([]rune(trimmed)) < 2 {
		return []models.User{}, nil
	}

	escaped := escapeLikePattern(trimmed)
	users, err := gorm.G[models.User](r.db).
		Select(`"Id", "Email", "FirstName", "LastName", "ImageUrl", "CreatedAt", "UpdatedAt"`).
		Where(
			`"Email" ILIKE ? ESCAPE '\' OR "FirstName" ILIKE ? ESCAPE '\' OR "LastName" ILIKE ? ESCAPE '\' OR "Id" ILIKE ? ESCAPE '\'`,
			escaped+"%", "%"+escaped+"%", "%"+escaped+"%", "%"+escaped+"%",
		).
		Limit(20).
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to search users: %w", err)
	}

	return users, nil
}
