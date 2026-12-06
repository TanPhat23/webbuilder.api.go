package routes

import (
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/authz"
	"my-go-app/internal/figma"
	"my-go-app/internal/handlers"
	"my-go-app/internal/repositories"
	"my-go-app/internal/services"
)

func RegisterFigma(group fiber.Router, repos *repositories.Repositories, storage services.ObjectStorage) {
	box, err := figma.NewSecretBoxFromEnv()
	if err != nil {
		slog.Warn("figma import disabled", slog.String("reason", err.Error()))
		box = nil
	}
	service := figma.NewService(
		repos.UserIntegrationRepository,
		box,
		figma.NewClient(figma.DefaultBaseURL, nil),
		services.NewImageService(repos.ImageRepository, storage),
		figma.NewDownloader(&http.Client{}, figma.MaxAssetBytes, figma.AllowedAssetHost),
	)
	handler := handlers.NewFigmaHandler(service)
	authorizer := services.NewProjectAuthorizer(repos.ProjectRepository)

	group.Get("/integrations/figma", handler.Status)
	group.Put("/integrations/figma", handler.Connect)
	group.Delete("/integrations/figma", handler.Disconnect)
	group.Post("/projects/:projectid/figma/import", authorizer.RequireProjectPermission("projectid", authz.PermElementCreate), handler.Import)
}
