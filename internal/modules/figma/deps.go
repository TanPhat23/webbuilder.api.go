package figma

import (
	"context"
	"encoding/json"

	"my-go-app/internal/models"
)

// Store persists per-user encrypted Figma integration credentials.
type Store interface {
	Get(ctx context.Context, userID, provider string) (*models.UserIntegration, error)
	Upsert(ctx context.Context, in *models.UserIntegration) error
	Delete(ctx context.Context, userID, provider string) error
}

// API defines the Figma REST API operations required by the import service.
type API interface {
	Me(ctx context.Context, token string) (Me, error)
	Nodes(ctx context.Context, token, fileKey, nodeID string) (json.RawMessage, error)
	ImageFills(ctx context.Context, token, fileKey string) (map[string]string, error)
	RenderPNG(ctx context.Context, token, fileKey string, ids []string) (map[string]string, error)
}

// ImageUploader rehosts downloaded Figma assets into the platform's object storage.
type ImageUploader interface {
	UploadBytes(ctx context.Context, userID string, imageName *string, data []byte) (*models.ImageUploadResponse, error)
}
