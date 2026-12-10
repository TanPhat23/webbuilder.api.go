package handlers

import (
	"encoding/json"
	"my-go-app/internal/models"
	"my-go-app/internal/repositories"
	"my-go-app/internal/siteauth"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// siteVisitorResolver identifies the signed-in visitor of a published site. A request carries
// either an assertion signed by the sites app, or the visitor's own Supabase token, which is
// verified against the project's auth configuration.
type siteVisitorResolver struct {
	projectRepo repositories.ProjectRepositoryInterface
	httpClient  *http.Client
}

// resolve returns the visitor, or nil for an anonymous request. presented reports whether the
// request carried credentials at all, so a caller can tell "anonymous" from "credentials that
// did not check out" (an expired token, a forged assertion).
func (r siteVisitorResolver) resolve(c fiber.Ctx, projectID string) (visitor *siteauth.SiteVisitor, presented bool) {
	if assertion := strings.TrimSpace(c.Get(siteauth.HeaderSiteUserAssertion)); assertion != "" {
		if secret := siteauth.ResolveInternalSecret(); secret != "" {
			if v, ok := siteauth.VerifyAssertion(assertion, projectID, secret, time.Now()); ok {
				return v, true
			}
		}
		return nil, true
	}
	if token := strings.TrimSpace(c.Get(siteauth.HeaderSiteAuthToken)); token != "" {
		if r.projectRepo == nil {
			return nil, true
		}
		proj, err := r.projectRepo.GetPublicByID(c.RequestCtx(), projectID)
		if err != nil || proj == nil || proj.AuthConfig == nil {
			return nil, true
		}
		var cfg models.ProjectAuthConfig
		if err := json.Unmarshal(*proj.AuthConfig, &cfg); err != nil {
			return nil, true
		}
		if v, err := siteauth.VerifySupabaseToken(c.RequestCtx(), &cfg, token, projectID, r.httpClient); err == nil {
			return v, true
		}
		return nil, true
	}
	return nil, false
}
