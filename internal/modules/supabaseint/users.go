package supabaseint

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"my-go-app/internal/models"
)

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
		}
	}
	normalized, err := models.NormalizeAllowedRoles(candidates)
	if err != nil || len(normalized) == 0 {
		return []string{"customer"}
	}
	return []string(normalized)
}

func parseSupabaseUserRow(row map[string]any) SupabaseUserSummary {
	str := func(k string) string {
		if v, ok := row[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	verified, _ := row["email_verified"].(bool)
	return SupabaseUserSummary{
		ID:            str("id"),
		Email:         str("email"),
		Name:          str("name"),
		Roles:         extractRolesFromAppMetadata(row["app_metadata"]),
		EmailVerified: verified,
		CreatedAt:     str("created_at"),
	}
}

// ListSupabaseUsers lists up to 200 users from auth.users in the linked Supabase project.
func (s *Service) ListSupabaseUsers(ctx context.Context, userID, projectID, explicitRef string) ([]SupabaseUserSummary, error) {
	_, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return nil, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	const query = `SELECT
  id::text AS id,
  COALESCE(email, '') AS email,
  COALESCE(raw_user_meta_data->>'full_name', raw_user_meta_data->>'name', '') AS name,
  COALESCE(raw_app_meta_data, '{}'::jsonb) AS app_metadata,
  email_confirmed_at IS NOT NULL AS email_verified,
  created_at::text AS created_at
FROM auth.users
ORDER BY created_at DESC
LIMIT 200;`
	rows, err := s.api.RunSQL(ctx, accessToken, ref, query)
	if err != nil {
		return nil, err
	}
	out := make([]SupabaseUserSummary, 0, len(rows))
	for _, row := range rows {
		u := parseSupabaseUserRow(row)
		if u.ID != "" {
			out = append(out, u)
		}
	}
	return out, nil
}

// UpdateSupabaseUserRoles updates raw_app_meta_data.roles and raw_app_meta_data.role for a user in auth.users.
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
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	primaryRole := roles[0]

	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	// Both parsedUID (strict UUID) and roles (strict ^[a-z0-9_:-]{1,64}$) cannot contain quotes or SQL metacharacters.
	query := fmt.Sprintf(`UPDATE auth.users
SET raw_app_meta_data = COALESCE(raw_app_meta_data, '{}'::jsonb)
  || jsonb_build_object('roles', '%s'::jsonb, 'role', '%s'::text),
    updated_at = NOW()
WHERE id = '%s'::uuid
RETURNING
  id::text AS id,
  COALESCE(email, '') AS email,
  COALESCE(raw_user_meta_data->>'full_name', raw_user_meta_data->>'name', '') AS name,
  COALESCE(raw_app_meta_data, '{}'::jsonb) AS app_metadata,
  email_confirmed_at IS NOT NULL AS email_verified,
  created_at::text AS created_at;`, string(rolesJSON), primaryRole, parsedUID.String())

	rows, err := s.api.RunSQL(ctx, accessToken, ref, query)
	if err != nil {
		return SupabaseUserSummary{}, err
	}
	if len(rows) == 0 {
		return SupabaseUserSummary{}, &CodedError{
			Status: 404,
			Code:   "user_not_found",
			Detail: "Supabase user not found.",
		}
	}
	return parseSupabaseUserRow(rows[0]), nil
}
