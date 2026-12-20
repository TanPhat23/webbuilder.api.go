package users

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

const (
	maxNameRunes    = 100
	maxBioRunes     = 1000
	maxAddressRunes = 500
	maxImageURLLen  = 2048
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,20}$`)

// InputError represents a client validation failure on profile update input.
type InputError struct {
	Message string
}

func (e *InputError) Error() string {
	return e.Message
}

// ProfileResponse is the JSON payload returned by GET/PATCH /api/v1/users/me.
type ProfileResponse struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Username  string `json:"username"`
	Bio       string `json:"bio"`
	Address   string `json:"address"`
	ImageUrl  string `json:"imageUrl"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// ToProfileResponse converts a User model to its canonical /users/me JSON shape.
func ToProfileResponse(u *models.User) ProfileResponse {
	if u == nil {
		return ProfileResponse{}
	}
	var createdAt, updatedAt string
	if !u.CreatedAt.IsZero() {
		createdAt = u.CreatedAt.UTC().Format(time.RFC3339)
	}
	if !u.UpdatedAt.IsZero() {
		updatedAt = u.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return ProfileResponse{
		ID:        u.Id,
		Email:     u.Email,
		FirstName: derefString(u.FirstName),
		LastName:  derefString(u.LastName),
		Username:  derefString(u.Username),
		Bio:       derefString(u.Bio),
		Address:   derefString(u.Address),
		ImageUrl:  derefString(u.ImageUrl),
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// UserService is the contract used by users HTTP handlers.
type UserService interface {
	GetByID(ctx context.Context, userID string) (*models.User, error)
	GetByEmail(ctx context.Context, email string) (*models.User, error)
	GetByUsername(ctx context.Context, username string) (*models.User, error)
	Search(ctx context.Context, query string) ([]models.User, error)
	UpdateProfile(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error)
}

// Service implements user profile lookups, search, JIT provisioning, and profile updates.
type Service struct {
	repo Repository
}

// NewService constructs a users Service.
func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

func (s *Service) GetByID(ctx context.Context, userID string) (*models.User, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, errors.New("userId is required")
	}

	user, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errors.New("user does not exist")
	}

	return user, nil
}

func (s *Service) GetByEmail(ctx context.Context, email string) (*models.User, error) {
	if strings.TrimSpace(email) == "" {
		return nil, errors.New("email is required")
	}

	user, err := s.repo.GetByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errors.New("user does not exist")
	}

	return user, nil
}

func (s *Service) GetByUsername(ctx context.Context, username string) (*models.User, error) {
	if strings.TrimSpace(username) == "" {
		return nil, errors.New("username is required")
	}

	user, err := s.repo.GetByUsername(ctx, username)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errors.New("user does not exist")
	}

	return user, nil
}

func (s *Service) Search(ctx context.Context, query string) ([]models.User, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query is required")
	}

	return s.repo.Search(ctx, query)
}

// ResolveIdentity resolves verified Zitadel claims into an internal auth.Identity.
// It looks up by AuthSub first (fast path) and calls fetchUserInfo only when the
// user is not yet provisioned and the JWT omits email or email_verified.
func (s *Service) ResolveIdentity(
	ctx context.Context,
	claims *auth.Claims,
	fetchUserInfo func(context.Context) (*auth.UserInfo, error),
) (auth.Identity, error) {
	if claims == nil || strings.TrimSpace(claims.Subject) == "" {
		return auth.Identity{}, auth.ErrInvalidToken
	}

	sub := strings.TrimSpace(claims.Subject)
	existing, err := s.repo.GetByAuthSub(ctx, sub)
	if err == nil && existing != nil {
		return auth.Identity{
			UserID:     existing.Id,
			Email:      existing.Email,
			AuthMethod: "zitadel",
		}, nil
	}
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return auth.Identity{}, err
	}

	firstName := strings.TrimSpace(claims.GivenName)
	lastName := strings.TrimSpace(claims.FamilyName)
	if firstName == "" && lastName == "" && strings.TrimSpace(claims.Name) != "" {
		firstName, lastName = splitDisplayName(claims.Name)
	}

	in := ProvisionInput{
		AuthSub:       sub,
		Email:         strings.TrimSpace(claims.Email),
		EmailVerified: claims.HasEmailVerified && claims.EmailVerified,
		FirstName:     firstName,
		LastName:      lastName,
		ImageURL:      strings.TrimSpace(claims.Picture),
	}

	if (in.Email == "" || !claims.HasEmailVerified) && fetchUserInfo != nil {
		info, uiErr := fetchUserInfo(ctx)
		if uiErr != nil {
			if in.Email == "" || !claims.HasEmailVerified {
				return auth.Identity{}, fmt.Errorf("%w: %v", auth.ErrUserInfoUnavailable, uiErr)
			}
		} else if info != nil {
			infoEmail := strings.TrimSpace(info.Email)
			if in.Email == "" {
				in.Email = infoEmail
				if !claims.HasEmailVerified {
					in.EmailVerified = info.EmailVerified
				}
			} else if !claims.HasEmailVerified && infoEmail != "" && strings.EqualFold(in.Email, infoEmail) {
				in.EmailVerified = info.EmailVerified
			}
			if in.FirstName == "" {
				in.FirstName = strings.TrimSpace(info.GivenName)
			}
			if in.LastName == "" {
				in.LastName = strings.TrimSpace(info.FamilyName)
			}
			if in.FirstName == "" && in.LastName == "" && strings.TrimSpace(info.Name) != "" {
				in.FirstName, in.LastName = splitDisplayName(info.Name)
			}
			if in.ImageURL == "" {
				in.ImageURL = strings.TrimSpace(info.Picture)
			}
		}
	}

	user, err := s.repo.ProvisionOrLinkByAuthSub(ctx, in)
	if err != nil {
		return auth.Identity{}, err
	}
	if user == nil {
		return auth.Identity{}, errors.New("failed to provision user")
	}
	return auth.Identity{
		UserID:     user.Id,
		Email:      user.Email,
		AuthMethod: "zitadel",
	}, nil
}

// UpdateProfile validates profile fields and persists the requested updates for userID.
func (s *Service) UpdateProfile(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, &InputError{Message: "userId is required"}
	}

	var sanitized ProfileUpdate
	var err error

	if sanitized.FirstName, err = normalizeLengthField("firstName", in.FirstName, maxNameRunes); err != nil {
		return nil, err
	}
	if sanitized.LastName, err = normalizeLengthField("lastName", in.LastName, maxNameRunes); err != nil {
		return nil, err
	}
	if sanitized.Username, err = normalizeUsername(in.Username); err != nil {
		return nil, err
	}
	if sanitized.Bio, err = normalizeLengthField("bio", in.Bio, maxBioRunes); err != nil {
		return nil, err
	}
	if sanitized.Address, err = normalizeLengthField("address", in.Address, maxAddressRunes); err != nil {
		return nil, err
	}
	if sanitized.ImageUrl, err = normalizeImageURL(in.ImageUrl); err != nil {
		return nil, err
	}

	return s.repo.UpdateProfile(ctx, userID, sanitized)
}

func normalizeLengthField(name string, in OptionalString, maxRunes int) (OptionalString, error) {
	if !in.Set {
		return OptionalString{}, nil
	}
	if in.Value == nil {
		return OptionalString{Set: true, Value: nil}, nil
	}
	trimmed := strings.TrimSpace(*in.Value)
	if trimmed == "" {
		return OptionalString{Set: true, Value: nil}, nil
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return OptionalString{}, &InputError{Message: fmt.Sprintf("%s must be at most %d characters", name, maxRunes)}
	}
	return OptionalString{Set: true, Value: &trimmed}, nil
}

func normalizeUsername(in OptionalString) (OptionalString, error) {
	if !in.Set {
		return OptionalString{}, nil
	}
	if in.Value == nil {
		return OptionalString{Set: true, Value: nil}, nil
	}
	trimmed := strings.TrimSpace(*in.Value)
	if trimmed == "" {
		return OptionalString{Set: true, Value: nil}, nil
	}
	if !usernamePattern.MatchString(trimmed) {
		return OptionalString{}, &InputError{Message: "username must be 3-20 characters containing only letters, numbers, and underscores"}
	}
	return OptionalString{Set: true, Value: &trimmed}, nil
}

func normalizeImageURL(in OptionalString) (OptionalString, error) {
	if !in.Set {
		return OptionalString{}, nil
	}
	if in.Value == nil {
		return OptionalString{Set: true, Value: nil}, nil
	}
	trimmed := strings.TrimSpace(*in.Value)
	if trimmed == "" {
		return OptionalString{Set: true, Value: nil}, nil
	}
	if len(trimmed) > maxImageURLLen {
		return OptionalString{}, &InputError{Message: fmt.Sprintf("imageUrl must be at most %d characters", maxImageURLLen)}
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return OptionalString{}, &InputError{Message: "imageUrl must be a valid http or https URL"}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return OptionalString{}, &InputError{Message: "imageUrl must be a valid http or https URL"}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return OptionalString{}, &InputError{Message: "imageUrl must use http or https scheme"}
	}
	return OptionalString{Set: true, Value: &trimmed}, nil
}

func splitDisplayName(displayName string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(displayName))
	if len(parts) == 0 {
		return "", ""
	}
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[0], strings.Join(parts[1:], " ")
}
