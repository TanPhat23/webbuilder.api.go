package users

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

var (
	// ErrUserNotFound is returned when a user record does not exist.
	ErrUserNotFound = errors.New("user not found")
	// ErrUsernameTaken is returned when a profile update collides with an existing username.
	ErrUsernameTaken = errors.New("username is already taken")

	errLinkRace = errors.New("concurrent account link conflict")
)

// OptionalString distinguishes an omitted JSON field from one explicitly set (including "" or null).
type OptionalString struct {
	Set   bool
	Value *string
}

// ProvisionInput contains the verified OIDC claims used to resolve, link, or create a User row.
type ProvisionInput struct {
	AuthSub       string
	Email         string
	EmailVerified bool
	FirstName     string
	LastName      string
	ImageURL      string
}

// ProfileUpdate contains optional profile field mutations for PATCH /users/me.
type ProfileUpdate struct {
	FirstName OptionalString
	LastName  OptionalString
	Username  OptionalString
	Bio       OptionalString
	Address   OptionalString
	ImageUrl  OptionalString
}

// Repository provides persistence operations for user lookups, search, provisioning, and profile updates.
type Repository interface {
	GetByID(ctx context.Context, userID string) (*models.User, error)
	GetByAuthSub(ctx context.Context, authSub string) (*models.User, error)
	GetByEmail(ctx context.Context, email string) (*models.User, error)
	GetByUsername(ctx context.Context, username string) (*models.User, error)
	Search(ctx context.Context, query string) ([]models.User, error)
	ProvisionOrLinkByAuthSub(ctx context.Context, in ProvisionInput) (*models.User, error)
	UpdateProfile(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error)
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

func (r *GormRepository) GetByAuthSub(ctx context.Context, authSub string) (*models.User, error) {
	sub := strings.TrimSpace(authSub)
	if sub == "" {
		return nil, errors.New("authSub is required")
	}

	user, err := gorm.G[models.User](r.db).
		Where(`"AuthSub" = ?`, sub).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to get user by auth sub: %w", err)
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
		Select(`"Id", "Email", "FirstName", "LastName", "Username", "ImageUrl", "CreatedAt", "UpdatedAt"`).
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

// ProvisionOrLinkByAuthSub resolves a user by AuthSub, links an existing unlinked row
// when EmailVerified is strictly true, or inserts a new User row with a fresh UUID Id.
// Unique-constraint races on AuthSub are resolved by re-selecting the winning row.
func (r *GormRepository) ProvisionOrLinkByAuthSub(ctx context.Context, in ProvisionInput) (*models.User, error) {
	sub := strings.TrimSpace(in.AuthSub)
	if sub == "" {
		return nil, errors.New("authSub is required")
	}
	email := strings.TrimSpace(in.Email)
	now := time.Now().UTC()

	var resolved *models.User
	txErr := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing models.User
		err := tx.Where(`"AuthSub" = ?`, sub).First(&existing).Error
		if err == nil {
			resolved = &existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("failed to lookup user by auth sub: %w", err)
		}

		if email == "" {
			return auth.ErrEmailRequired
		}

		var emailMatches []models.User
		err = tx.Where(`LOWER("Email") = LOWER(?)`, email).Limit(2).Find(&emailMatches).Error
		if err != nil {
			return fmt.Errorf("failed to lookup user by email: %w", err)
		}
		if len(emailMatches) > 1 {
			return fmt.Errorf("%w: ambiguous duplicate email records", auth.ErrIdentityConflict)
		}
		if len(emailMatches) == 1 {
			byEmail := emailMatches[0]
			if byEmail.AuthSub != nil && strings.TrimSpace(*byEmail.AuthSub) != "" {
				return auth.ErrIdentityConflict
			}
			if !in.EmailVerified {
				return auth.ErrEmailUnverifiedConflict
			}
			res := tx.Model(&models.User{}).
				Where(`"Id" = ? AND "AuthSub" IS NULL`, byEmail.Id).
				Updates(map[string]any{
					"AuthSub":   sub,
					"UpdatedAt": now,
				})
			if res.Error != nil {
				return fmt.Errorf("failed to link user by email: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return errLinkRace
			}
			subCopy := sub
			byEmail.AuthSub = &subCopy
			byEmail.UpdatedAt = now
			resolved = &byEmail
			return nil
		}

		subCopy := sub
		created := models.User{
			Id:        uuid.NewString(),
			AuthSub:   &subCopy,
			Email:     email,
			FirstName: truncatedOptional(in.FirstName, 100),
			LastName:  truncatedOptional(in.LastName, 100),
			ImageUrl:  safeImageURLOptional(in.ImageURL),
			BaseAuditFields: models.BaseAuditFields{
				CreatedAt: now,
				UpdatedAt: now,
			},
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		resolved = &created
		return nil
	})
	if txErr == nil {
		return resolved, nil
	}

	if errors.Is(txErr, auth.ErrEmailRequired) ||
		errors.Is(txErr, auth.ErrIdentityConflict) ||
		errors.Is(txErr, auth.ErrEmailUnverifiedConflict) {
		return nil, txErr
	}

	if errors.Is(txErr, errLinkRace) || isUniqueViolation(txErr) {
		if user, err := r.GetByAuthSub(ctx, sub); err == nil {
			return user, nil
		}
		if email != "" {
			var emailMatches []models.User
			if err := r.db.WithContext(ctx).Where(`LOWER("Email") = LOWER(?)`, email).Limit(2).Find(&emailMatches).Error; err == nil {
				if len(emailMatches) > 1 {
					return nil, fmt.Errorf("%w: ambiguous duplicate email records", auth.ErrIdentityConflict)
				}
				if len(emailMatches) == 1 {
					byEmail := emailMatches[0]
					if byEmail.AuthSub != nil && strings.TrimSpace(*byEmail.AuthSub) != "" {
						return nil, auth.ErrIdentityConflict
					}
					return nil, auth.ErrEmailUnverifiedConflict
				}
			}
		}
		if errors.Is(txErr, errLinkRace) {
			return nil, auth.ErrIdentityConflict
		}
	}

	return nil, fmt.Errorf("failed to provision user: %w", txErr)
}

// UpdateProfile updates the supplied profile columns for userID, mapping unique
// username conflicts to ErrUsernameTaken.
func (r *GormRepository) UpdateProfile(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, errors.New("userID is required")
	}

	updates := map[string]any{
		"UpdatedAt": time.Now().UTC(),
	}
	if in.FirstName.Set {
		updates["FirstName"] = in.FirstName.Value
	}
	if in.LastName.Set {
		updates["LastName"] = in.LastName.Value
	}
	if in.Username.Set {
		updates["Username"] = in.Username.Value
	}
	if in.Bio.Set {
		updates["Bio"] = in.Bio.Value
	}
	if in.Address.Set {
		updates["Address"] = in.Address.Value
	}
	if in.ImageUrl.Set {
		updates["ImageUrl"] = in.ImageUrl.Value
	}

	res := r.db.WithContext(ctx).
		Model(&models.User{}).
		Where(`"Id" = ?`, userID).
		Updates(updates)
	if res.Error != nil {
		if isUniqueViolation(res.Error) {
			return nil, ErrUsernameTaken
		}
		return nil, fmt.Errorf("failed to update user profile: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrUserNotFound
	}

	return r.GetByID(ctx, userID)
}

func isUniqueViolation(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func truncatedOptional(raw string, maxRunes int) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		runes := []rune(trimmed)
		trimmed = string(runes[:maxRunes])
	}
	return &trimmed
}

func safeImageURLOptional(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return nil
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil
	}
	return &trimmed
}
