package media

import (
	"context"
	"errors"
	"strings"
	"time"

	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/platform/storage"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
)

// Handler serves media HTTP endpoints.
type Handler struct {
	svc ImageService
}

// NewHandler constructs a media Handler; svc may be nil to answer 503.
func NewHandler(svc ImageService) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts public and private image routes onto r.
func (h *Handler) RegisterRoutes(r *httpx.Router) {
	r.Public(fiber.MethodGet, "/public/images/:imageid", h.ServePublic)

	r.Private(fiber.MethodPost, "/images", h.Upload)
	r.Private(fiber.MethodGet, "/images", h.ListByUser)
	r.Private(fiber.MethodGet, "/images/:imageid", h.GetByID)
	r.Private(fiber.MethodDelete, "/images/:imageid", h.Delete)
}

func (h *Handler) ready(c fiber.Ctx) (bool, error) {
	if h.svc == nil {
		return false, utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Image service is not configured"})
	}
	return true, nil
}

// Upload handles multipart image uploads for the authenticated user.
func (h *Handler) Upload(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	fileHeader, err := c.FormFile("image")
	if err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, "No file uploaded", err)
	}

	if err := storage.ValidateImageFile(fileHeader); err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, "Invalid image file", err)
	}

	file, err := fileHeader.Open()
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to open uploaded file", err)
	}
	defer file.Close()

	if err := storage.ValidateImageContent(file); err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, "Invalid image file", err)
	}

	var imageNamePtr *string
	if imageName := c.FormValue("imageName"); imageName != "" {
		imageNamePtr = &imageName
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uploadResponse, err := h.svc.Upload(ctx, userID, imageNamePtr, file)
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to save image metadata", err)
	}

	return utils.SendJSON(c, fiber.StatusCreated, uploadResponse)
}

// UploadBase64 handles base64-encoded JSON image uploads for the authenticated user.
func (h *Handler) UploadBase64(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	req := new(UploadBase64ImageRequest)
	if err := c.Bind().Body(req); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uploadResponse, err := h.svc.UploadBase64(ctx, userID, req.ImageData, req.ImageName)
	if err != nil {
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to save image metadata", err)
	}

	return utils.SendJSON(c, fiber.StatusCreated, uploadResponse)
}

// ListByUser returns all active images uploaded by the authenticated user.
func (h *Handler) ListByUser(c fiber.Ctx) error {
	userID, err := utils.RequireUserID(c)
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	images, err := h.svc.ListByUser(c.RequestCtx(), userID)
	if err != nil {
		return utils.RespondError(c, err, "", "Failed to retrieve images")
	}

	return utils.SendJSON(c, fiber.StatusOK, images)
}

// GetByID returns a single active image owned by the authenticated user.
func (h *Handler) GetByID(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "imageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	imageID := ids[0]

	image, err := h.svc.GetByID(c.RequestCtx(), imageID, userID)
	if err != nil {
		if errors.Is(err, ErrImageNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "Image not found")
		}
		return utils.RespondError(c, err, "Image not found", "Failed to retrieve image")
	}

	return utils.SendJSON(c, fiber.StatusOK, image)
}

// ServePublic issues a short-lived 302 redirect to a presigned storage URL.
func (h *Handler) ServePublic(c fiber.Ctx) error {
	imageID := c.Params("imageid")
	if imageID == "" || len(imageID) > 128 || strings.ContainsAny(imageID, "/\\") {
		return fiber.NewError(fiber.StatusBadRequest, "invalid imageid")
	}
	if ok, err := h.ready(c); !ok {
		return err
	}

	targetURL, err := h.svc.PublicURL(c.RequestCtx(), imageID)
	if err != nil {
		if errors.Is(err, ErrImageNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "Image not found")
		}
		return utils.SendError(c, fiber.StatusInternalServerError, "Failed to resolve image URL", err)
	}

	c.Set("Cross-Origin-Resource-Policy", "cross-origin")
	c.Set("Cache-Control", "private, max-age=240")
	return c.Redirect().Status(fiber.StatusFound).To(targetURL)
}

// Delete removes an image owned by the authenticated user.
func (h *Handler) Delete(c fiber.Ctx) error {
	userID, ids, err := utils.RequireUserAndParams(c, "imageid")
	if err != nil {
		return err
	}
	if ok, err := h.ready(c); !ok {
		return err
	}
	imageID := ids[0]

	if err := h.svc.Delete(c.RequestCtx(), imageID, userID); err != nil {
		if errors.Is(err, ErrImageNotFound) {
			return fiber.NewError(fiber.StatusNotFound, "Image not found")
		}
		return utils.RespondError(c, err, "", "Failed to delete image")
	}

	return utils.SendNoContent(c)
}
