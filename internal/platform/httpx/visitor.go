package httpx

import (
	"context"
	"encoding/json"
	"my-go-app/internal/models"
	"my-go-app/internal/siteauth"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// PublicProjectGetter loads a published project's public metadata (including auth configuration).
type PublicProjectGetter interface {
	GetPublicByID(ctx context.Context, projectID string) (*models.Project, error)
}

// SiteVisitorResolver identifies the signed-in visitor of a published site. A request carries
// either an assertion signed by the sites app, or the visitor's own Supabase token, which is
// verified against the project's auth configuration.
type SiteVisitorResolver struct {
	Projects   PublicProjectGetter
	HTTPClient *http.Client
}

// Resolve returns the visitor, or nil for an anonymous request. presented reports whether the
// request carried credentials at all, so a caller can tell "anonymous" from "credentials that
// did not check out" (an expired token, a forged assertion).
func (r SiteVisitorResolver) Resolve(c fiber.Ctx, projectID string) (visitor *siteauth.SiteVisitor, presented bool) {
	if assertion := strings.TrimSpace(c.Get(siteauth.HeaderSiteUserAssertion)); assertion != "" {
		if secret := siteauth.ResolveInternalSecret(); secret != "" {
			if v, ok := siteauth.VerifyAssertion(assertion, projectID, secret, time.Now()); ok {
				return v, true
			}
		}
		return nil, true
	}
	if token := strings.TrimSpace(c.Get(siteauth.HeaderSiteAuthToken)); token != "" {
		if r.Projects == nil {
			return nil, true
		}
		proj, err := r.Projects.GetPublicByID(c.RequestCtx(), projectID)
		if err != nil || proj == nil || proj.AuthConfig == nil {
			return nil, true
		}
		var cfg models.ProjectAuthConfig
		if err := json.Unmarshal(*proj.AuthConfig, &cfg); err != nil {
			return nil, true
		}
		if v, err := siteauth.VerifySupabaseToken(c.RequestCtx(), &cfg, token, projectID, r.HTTPClient); err == nil {
			return v, true
		}
		return nil, true
	}
	return nil, false
}
