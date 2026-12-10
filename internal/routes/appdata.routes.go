package routes

import (
	"my-go-app/internal/authz"
	"my-go-app/internal/handlers"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"

	"github.com/gofiber/fiber/v3"
)

// RegisterAppData mounts the builder routes of the app data layer. svc may be nil, in which case
// the routes answer 503, so the editor can tell the feature is off rather than missing.
func RegisterAppData(privateGroup fiber.Router, repos *repositories.Repositories, svc handlers.AppDataService) {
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
}
