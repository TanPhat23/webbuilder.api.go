package routes

import (
	"my-go-app/internal/authz"
	"my-go-app/internal/handlers"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"

	"github.com/gofiber/fiber/v3"
)

// RegisterAppData mounts the routes of the app data layer: builder routes behind project
// permissions, and visitor routes for published sites. svc may be nil, in which case
// the routes answer 503, so the editor can tell the feature is off rather than missing.
func RegisterAppData(publicGroup, privateGroup fiber.Router, repos *repositories.Repositories, svc handlers.AppDataService) {
	h := handlers.NewAppDataHandler(svc)
	authorizer := services.NewProjectAuthorizer(repos.ProjectRepository)
	view := authorizer.RequireProjectPermission("projectid", authz.PermCMSView)
	edit := authorizer.RequireProjectPermission("projectid", authz.PermCMSEdit)

	base := "/projects/:projectid/app-data"
	privateGroup.Get(base+"/schema", view, h.GetSchema)
	privateGroup.Post(base+"/schema/plan", edit, h.PlanSchema)
	privateGroup.Put(base+"/schema", edit, h.ApplySchema)
	privateGroup.Post(base+"/query", view, h.Query)
	privateGroup.Post(base+"/tables/:table/rows", edit, h.InsertRow)
	privateGroup.Patch(base+"/tables/:table/rows/:id", edit, h.UpdateRow)
	privateGroup.Delete(base+"/tables/:table/rows/:id", edit, h.DeleteRow)
	privateGroup.Get(base+"/integrations/payos", view, h.GetPayOSConfig)
	privateGroup.Put(base+"/integrations/payos", edit, h.SavePayOSConfig)
	privateGroup.Delete(base+"/integrations/payos", edit, h.DeletePayOSConfig)

	// Visitors: who they are comes from the site's own sign-in, and what they may do from the
	// table's access rules, enforced by the database.
	public := handlers.NewAppDataPublicHandler(svc, repos.ProjectRepository)
	pub := "/public/projects/:projectId/app-data"
	publicGroup.Post(pub+"/query", public.Query)
	publicGroup.Post(pub+"/tables/:table/rows", public.InsertRow)
	publicGroup.Patch(pub+"/tables/:table/rows/:id", public.UpdateRow)
	publicGroup.Delete(pub+"/tables/:table/rows/:id", public.DeleteRow)
	publicGroup.Post(pub+"/actions/place-order", public.PlaceOrder)
	publicGroup.Post(pub+"/webhooks/payos", public.PayOSWebhook)
}
