package supabaseint

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"my-go-app/internal/models"
)

// ListProjects returns the user's Supabase projects via the Management API.
func (s *Service) ListProjects(ctx context.Context, userID string) ([]ProjectSummary, error) {
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	projects, err := s.api.ListProjects(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectSummary, 0, len(projects))
	for _, p := range projects {
		out = append(out, ProjectSummary{
			ID:             p.ID,
			OrganizationID: p.OrganizationID,
			Name:           p.Name,
			Region:         p.Region,
			Status:         p.Status,
		})
	}
	return out, nil
}

func isSafePublicKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.HasPrefix(trimmed, "sb_secret_") || models.IsSupabaseServiceRoleJWT(trimmed) {
		return false
	}
	return true
}

func pickPublicAPIKey(keys []APIKey) string {
	// Prefer modern publishable key when available.
	for _, k := range keys {
		val := strings.TrimSpace(k.APIKey)
		if strings.HasPrefix(val, "sb_publishable_") && isSafePublicKey(val) {
			return val
		}
	}
	// Fall back to legacy anon key.
	for _, k := range keys {
		if strings.EqualFold(strings.TrimSpace(k.Name), "anon") && isSafePublicKey(k.APIKey) {
			return strings.TrimSpace(k.APIKey)
		}
	}
	return ""
}

func pickAdminAPIKey(keys []APIKey) string {
	// Prefer modern secret key when available.
	for _, k := range keys {
		val := strings.TrimSpace(k.APIKey)
		if val != "" && (strings.HasPrefix(val, "sb_secret_") || strings.EqualFold(strings.TrimSpace(k.Type), "secret")) {
			return val
		}
	}
	// Fall back to legacy service_role JWT.
	for _, k := range keys {
		val := strings.TrimSpace(k.APIKey)
		if val != "" && (strings.EqualFold(strings.TrimSpace(k.Name), "service_role") || models.IsSupabaseServiceRoleJWT(val)) {
			return val
		}
	}
	return ""
}

func (s *Service) primarySiteOrigin(project *models.Project) string {
	if project != nil {
		if project.CustomDomain != nil && strings.TrimSpace(*project.CustomDomain) != "" {
			return "https://" + strings.TrimSpace(*project.CustomDomain)
		}
		if project.Subdomain != nil && strings.TrimSpace(*project.Subdomain) != "" {
			root := strings.TrimPrefix(strings.TrimSpace(s.cfg.SiteRootDomain), ".")
			if root == "" && strings.TrimSpace(s.cfg.SitesBaseURL) != "" {
				if parsed, err := url.Parse(strings.TrimSpace(s.cfg.SitesBaseURL)); err == nil && parsed.Hostname() != "" {
					root = parsed.Hostname()
				}
			}
			if root != "" {
				return "https://" + strings.TrimSpace(*project.Subdomain) + "." + root
			}
		}
	}
	return strings.TrimRight(strings.TrimSpace(s.cfg.SitesBaseURL), "/")
}

func isDefaultLocalhostSiteURL(siteURL string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(siteURL))
	return trimmed == "" || strings.HasPrefix(trimmed, "http://localhost") || strings.HasPrefix(trimmed, "http://127.0.0.1")
}

func (s *Service) buildCallbackURLs(project *models.Project) []string {
	var urls []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		if _, exists := seen[u]; exists {
			return
		}
		seen[u] = struct{}{}
		urls = append(urls, u)
	}
	addOrigin := func(origin string) {
		clean := strings.TrimRight(strings.TrimSpace(origin), "/")
		if clean == "" {
			return
		}
		add(clean + "/api/site-auth/callback")
		add(clean + "/api/site-auth/callback**")
	}

	if base := strings.TrimRight(s.cfg.SitesBaseURL, "/"); base != "" {
		addOrigin(base)
	}
	if project != nil {
		if project.Subdomain != nil && strings.TrimSpace(*project.Subdomain) != "" {
			root := strings.TrimPrefix(strings.TrimSpace(s.cfg.SiteRootDomain), ".")
			if root == "" && strings.TrimSpace(s.cfg.SitesBaseURL) != "" {
				if parsed, err := url.Parse(strings.TrimSpace(s.cfg.SitesBaseURL)); err == nil && parsed.Hostname() != "" {
					root = parsed.Hostname()
				}
			}
			if root != "" {
				addOrigin("https://" + strings.TrimSpace(*project.Subdomain) + "." + root)
			}
		}
		if project.CustomDomain != nil && strings.TrimSpace(*project.CustomDomain) != "" {
			addOrigin("https://" + strings.TrimSpace(*project.CustomDomain))
		}
	}
	return urls
}

func mergeURIAllowList(existing string, additions []string) (string, bool) {
	seen := make(map[string]struct{})
	var items []string
	for _, part := range strings.Split(existing, ",") {
		clean := strings.TrimSpace(part)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		items = append(items, clean)
	}
	changed := false
	for _, add := range additions {
		clean := strings.TrimSpace(add)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		items = append(items, clean)
		changed = true
	}
	return strings.Join(items, ","), changed
}

// LinkProject fetches the public anon/publishable key for projectRef and optionally
// adds the WebBuilder site's auth callback URLs to Supabase's redirect allow-list.
func (s *Service) LinkProject(
	ctx context.Context,
	userID, projectID, projectRef string,
	configureRedirects bool,
) (LinkResult, error) {
	ref := strings.ToLower(strings.TrimSpace(projectRef))
	if !validProjectRefRe.MatchString(ref) {
		return LinkResult{}, ErrInvalidProjectRef
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return LinkResult{}, err
	}

	keys, err := s.api.GetAPIKeys(ctx, accessToken, ref)
	if err != nil {
		return LinkResult{}, err
	}
	publicKey := pickPublicAPIKey(keys)
	if publicKey == "" {
		return LinkResult{}, ErrNoPublicKey
	}

	result := LinkResult{
		ProjectRef:      ref,
		SupabaseURL:     "https://" + ref + ".supabase.co",
		SupabaseAnonKey: publicKey,
	}

	if configureRedirects {
		var project *models.Project
		if s.projects != nil && projectID != "" {
			if p, lookupErr := s.projects.GetByID(ctx, projectID, userID); lookupErr == nil {
				project = p
			}
		}
		callbackURLs := s.buildCallbackURLs(project)
		if len(callbackURLs) > 0 {
			authCfg, cfgErr := s.api.GetAuthConfig(ctx, accessToken, ref)
			if cfgErr != nil {
				result.RedirectURLWarning = "Linked project keys, but could not read Supabase Auth redirect URLs."
			} else {
				merged, changed := mergeURIAllowList(authCfg.URIAllowList, callbackURLs)
				patch := map[string]any{}
				if changed {
					patch["uri_allow_list"] = merged
				}
				if primaryOrigin := s.primarySiteOrigin(project); primaryOrigin != "" && isDefaultLocalhostSiteURL(authCfg.SiteURL) {
					patch["site_url"] = primaryOrigin
				}
				if len(patch) == 0 {
					result.RedirectURLsConfigured = callbackURLs
				} else if updErr := s.api.PatchAuthConfig(ctx, accessToken, ref, patch); updErr != nil {
					if errors.Is(updErr, ErrTokenExpired) {
						result.RedirectURLWarning = "Linked project keys, but token expired while updating redirect URLs."
					} else {
						result.RedirectURLWarning = "Linked project keys, but could not update Supabase Auth redirect URLs automatically."
					}
				} else {
					result.RedirectURLsConfigured = callbackURLs
				}
			}
		}
	}

	return result, nil
}

func extractSupabaseRefFromProject(project *models.Project) string {
	if project == nil || project.AuthConfig == nil {
		return ""
	}
	var cfg models.ProjectAuthConfig
	if err := json.Unmarshal(*project.AuthConfig, &cfg); err != nil {
		return ""
	}
	parsed, err := url.Parse(strings.TrimSpace(cfg.SupabaseURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	idx := strings.IndexByte(host, '.')
	if idx <= 0 {
		return ""
	}
	ref := host[:idx]
	if !validProjectRefRe.MatchString(ref) {
		return ""
	}
	return ref
}
