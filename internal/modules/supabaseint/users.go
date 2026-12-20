package supabaseint

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"my-go-app/internal/models"
)

const (
	maxSupabasePasswordBytes = 72
	maxSupabaseNameChars     = 160
)

var supabaseEmailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// CreateSupabaseUserInput describes an admin-created user in a linked Supabase project.
type CreateSupabaseUserInput struct {
	ProjectRef    string   `json:"projectRef"`
	Email         string   `json:"email"`
	Password      string   `json:"password"`
	Name          string   `json:"name"`
	Roles         []string `json:"roles"`
	EmailVerified *bool    `json:"emailVerified"`
}

// UpdateSupabaseUserInput describes editable fields for an existing Supabase user.
type UpdateSupabaseUserInput struct {
	ProjectRef    string   `json:"projectRef"`
	Name          *string  `json:"name"`
	Password      *string  `json:"password"`
	Roles         []string `json:"roles"`
	EmailVerified *bool    `json:"emailVerified"`
}

func validateSupabasePassword(password string) string {
	if len(password) < 6 {
		return "Password must be at least 6 characters."
	}
	if len(password) > maxSupabasePasswordBytes {
		return "Password must be 72 bytes or fewer."
	}
	return ""
}

func toSupabaseUserSummary(u *AuthAdminUser) SupabaseUserSummary {
	if u == nil {
		return SupabaseUserSummary{Roles: []string{"customer"}}
	}
	name := ""
	if u.UserMetadata != nil {
		if full, ok := u.UserMetadata["full_name"].(string); ok && strings.TrimSpace(full) != "" {
			name = strings.TrimSpace(full)
		} else if n, ok := u.UserMetadata["name"].(string); ok && strings.TrimSpace(n) != "" {
			name = strings.TrimSpace(n)
		}
	}
	return SupabaseUserSummary{
		ID:            strings.TrimSpace(u.ID),
		Email:         strings.TrimSpace(u.Email),
		Name:          name,
		Roles:         extractRolesFromAppMetadata(u.AppMetadata),
		EmailVerified: strings.TrimSpace(u.EmailConfirmedAt) != "",
		CreatedAt:     strings.TrimSpace(u.CreatedAt),
	}
}

func (s *Service) resolveAdminKey(ctx context.Context, accessToken, ref string) (string, error) {
	keys, err := s.api.GetAPIKeys(ctx, accessToken, ref)
	if err != nil {
		return "", err
	}
	adminKey := pickAdminAPIKey(keys)
	if adminKey == "" {
		return "", &CodedError{
			Status: 400,
			Code:   "missing_admin_key",
			Detail: "Could not retrieve a service_role or secret key from Supabase. Reconnect Supabase with API key access.",
		}
	}
	return adminKey, nil
}

func extractRolesFromAppMetadata(raw any) []string {
	var meta map[string]any
	switch v := raw.(type) {
	case map[string]any:
		meta = v
	case string:
		if strings.TrimSpace(v) != "" {
			_ = json.Unmarshal([]byte(v), &meta)
		}
	}
	var candidates []string
	if meta != nil {
		if r, ok := meta["role"].(string); ok && strings.TrimSpace(r) != "" {
			candidates = append(candidates, r)
		}
		if list, ok := meta["roles"].([]any); ok {
			for _, item := range list {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					candidates = append(candidates, s)
				}
			}
		} else if list, ok := meta["roles"].([]string); ok {
			for _, s := range list {
				if strings.TrimSpace(s) != "" {
					candidates = append(candidates, s)
				}
			}
		}
	}
	normalized, err := models.NormalizeAllowedRoles(candidates)
	if err != nil || len(normalized) == 0 {
		return []string{"customer"}
	}
	return []string(normalized)
}

// ListSupabaseUsers lists up to 200 users via GoTrue Auth Admin API (requires only API Keys Read, not database_read).
func (s *Service) ListSupabaseUsers(ctx context.Context, userID, projectID, explicitRef string) ([]SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return nil, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	adminKey, err := s.resolveAdminKey(ctx, accessToken, ref)
	if err != nil {
		return nil, err
	}
	users, err := s.api.ListAuthUsers(ctx, adminKey, ref, 200)
	if err != nil {
		return nil, err
	}
	out := make([]SupabaseUserSummary, 0, len(users))
	for i := range users {
		u := toSupabaseUserSummary(&users[i])
		if u.ID != "" {
			out = append(out, u)
		}
	}
	return out, nil
}

// UpdateSupabaseUserRoles updates app_metadata.roles and app_metadata.role via GoTrue Auth Admin API.
func (s *Service) UpdateSupabaseUserRoles(
	ctx context.Context,
	userID, projectID, explicitRef, targetUserID string,
	rawRoles []string,
) (SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	parsedUID, err := uuid.Parse(strings.TrimSpace(targetUserID))
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_user_id",
			Detail: "Invalid Supabase user ID.",
		}
	}
	normalized, err := models.NormalizeAllowedRoles(rawRoles)
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_roles",
			Detail: err.Error(),
		}
	}
	roles := []string(normalized)
	if len(roles) == 0 {
		roles = []string{"customer"}
	}

	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	adminKey, err := s.resolveAdminKey(ctx, accessToken, ref)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	updated, err := s.api.UpdateAuthUser(ctx, adminKey, ref, parsedUID.String(), UpdateAuthUserRequest{
		AppMetadata: map[string]any{
			"roles": roles,
			"role":  roles[0],
		},
	})
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	return toSupabaseUserSummary(updated), nil
}

// CreateSupabaseUser creates a new user in the linked Supabase project via GoTrue Auth Admin API.
func (s *Service) CreateSupabaseUser(
	ctx context.Context,
	userID, projectID string,
	in CreateSupabaseUserInput,
) (SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, in.ProjectRef)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !supabaseEmailPattern.MatchString(email) || len(email) > 320 {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_email",
			Detail: "Please enter a valid email address.",
		}
	}
	if msg := validateSupabasePassword(in.Password); msg != "" {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_password",
			Detail: msg,
		}
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > maxSupabaseNameChars {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_name",
			Detail: "Name must be 160 characters or fewer.",
		}
	}
	normalized, err := models.NormalizeAllowedRoles(in.Roles)
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_roles",
			Detail: err.Error(),
		}
	}
	roles := []string(normalized)
	if len(roles) == 0 {
		roles = []string{"customer"}
	}
	emailConfirm := true
	if in.EmailVerified != nil {
		emailConfirm = *in.EmailVerified
	}

	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	adminKey, err := s.resolveAdminKey(ctx, accessToken, ref)
	if err != nil {
		return SupabaseUserSummary{}, err
	}

	req := CreateAuthUserRequest{
		Email:        email,
		Password:     in.Password,
		EmailConfirm: emailConfirm,
		AppMetadata: map[string]any{
			"roles": roles,
			"role":  roles[0],
		},
	}
	if name != "" {
		req.UserMetadata = map[string]any{
			"full_name": name,
			"name":      name,
		}
	}
	created, err := s.api.CreateAuthUser(ctx, adminKey, ref, req)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	return toSupabaseUserSummary(created), nil
}

// UpdateSupabaseUser updates a user's name, password, roles, or email confirmation status via GoTrue Auth Admin API.
func (s *Service) UpdateSupabaseUser(
	ctx context.Context,
	userID, projectID, targetUserID string,
	in UpdateSupabaseUserInput,
) (SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, in.ProjectRef)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	parsedUID, err := uuid.Parse(strings.TrimSpace(targetUserID))
	if err != nil {
		return SupabaseUserSummary{}, &CodedError{
			Status: 400,
			Code:   "invalid_user_id",
			Detail: "Invalid Supabase user ID.",
		}
	}
	req := UpdateAuthUserRequest{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if len(name) > maxSupabaseNameChars {
			return SupabaseUserSummary{}, &CodedError{
				Status: 400,
				Code:   "invalid_name",
				Detail: "Name must be 160 characters or fewer.",
			}
		}
		req.UserMetadata = map[string]any{
			"full_name": name,
			"name":      name,
		}
	}
	if in.Password != nil {
		if msg := validateSupabasePassword(*in.Password); msg != "" {
			return SupabaseUserSummary{}, &CodedError{
				Status: 400,
				Code:   "invalid_password",
				Detail: msg,
			}
		}
		req.Password = in.Password
	}
	if in.Roles != nil {
		normalized, err := models.NormalizeAllowedRoles(in.Roles)
		if err != nil {
			return SupabaseUserSummary{}, &CodedError{
				Status: 400,
				Code:   "invalid_roles",
				Detail: err.Error(),
			}
		}
		roles := []string(normalized)
		if len(roles) == 0 {
			roles = []string{"customer"}
		}
		req.AppMetadata = map[string]any{
			"roles": roles,
			"role":  roles[0],
		}
	}
	if in.EmailVerified != nil {
		req.EmailConfirm = in.EmailVerified
	}

	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	adminKey, err := s.resolveAdminKey(ctx, accessToken, ref)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	updated, err := s.api.UpdateAuthUser(ctx, adminKey, ref, parsedUID.String(), req)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	return toSupabaseUserSummary(updated), nil
}

// DeleteSupabaseUser deletes a user from the linked Supabase project via GoTrue Auth Admin API.
func (s *Service) DeleteSupabaseUser(
	ctx context.Context,
	userID, projectID, explicitRef, targetUserID string,
) error {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return err
	}
	parsedUID, err := uuid.Parse(strings.TrimSpace(targetUserID))
	if err != nil {
		return &CodedError{
			Status: 400,
			Code:   "invalid_user_id",
			Detail: "Invalid Supabase user ID.",
		}
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return err
	}
	adminKey, err := s.resolveAdminKey(ctx, accessToken, ref)
	if err != nil {
		return err
	}
	return s.api.DeleteAuthUser(ctx, adminKey, ref, parsedUID.String())
}
