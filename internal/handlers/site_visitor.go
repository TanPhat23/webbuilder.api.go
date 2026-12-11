package handlers

import (
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/repositories"
	"my-go-app/internal/siteauth"
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// siteVisitorResolver delegates to platform/httpx.SiteVisitorResolver for legacy CMS public handlers.
type siteVisitorResolver struct {
	projectRepo repositories.ProjectRepositoryInterface
	httpClient  *http.Client
}

func (r siteVisitorResolver) resolve(c fiber.Ctx, projectID string) (visitor *siteauth.SiteVisitor, presented bool) {
	return httpx.SiteVisitorResolver{
		Projects:   r.projectRepo,
		HTTPClient: r.httpClient,
	}.Resolve(c, projectID)
}
