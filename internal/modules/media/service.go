package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"strings"
	"time"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/storage"

	"github.com/lucsky/cuid"
)

const presignedImageURLTTL = 5 * time.Minute

// ImageService defines the business contract used by media HTTP handlers.
type ImageService interface {
	Create(ctx context.Context, image models.Image) (*models.Image, error)
	Upload(ctx context.Context, userID string, imageName *string, file multipart.File) (*models.ImageUploadResponse, error)
	UploadBase64(ctx context.Context, userID string, imageData string, imageName *string) (*models.ImageUploadResponse, error)
	UploadBytes(ctx context.Context, userID string, imageName *string, data []byte) (*models.ImageUploadResponse, error)
	ListByUser(ctx context.Context, userID string) ([]models.Image, error)
	GetByID(ctx context.Context, imageID, userID string) (*models.Image, error)
	PublicURL(ctx context.Context, imageID string) (string, error)
	Delete(ctx context.Context, imageID, userID string) error
	SoftDelete(ctx context.Context, imageID, userID string) error
	ListAll(ctx context.Context, limit, offset int) ([]models.Image, error)
}

// Service manages uploaded image metadata and backing object storage.
type Service struct {
	imageRepo     Repository
	storage       storage.ObjectStorage
	publicBaseURL string
}

// NewService constructs a Service using storage.PublicAPIURL() as the public base URL.
func NewService(imageRepo Repository, store storage.ObjectStorage) *Service {
	return NewServiceWithBaseURL(imageRepo, store, storage.PublicAPIURL())
}

// NewServiceWithBaseURL constructs a Service with an explicit public base URL.
func NewServiceWithBaseURL(imageRepo Repository, store storage.ObjectStorage, publicBaseURL string) *Service {
	return &Service{
		imageRepo:     imageRepo,
		storage:       store,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
	}
}

// ImageObjectKey returns the deterministic storage object key for a user image.
func ImageObjectKey(userID, imageID string) string {
	return "images/" + userID + "/" + imageID
}

func (s *Service) publicImageURL(imageID string) string {
	return s.publicBaseURL + "/api/v1/public/images/" + imageID
}

// Create validates and persists an image metadata record.
func (s *Service) Create(ctx context.Context, image models.Image) (*models.Image, error) {
	if image.ImageId == "" {
		image.ImageId = cuid.New()
	}
	if image.CreatedAt.IsZero() {
		image.CreatedAt = time.Now()
	}
	if image.UpdatedAt.IsZero() {
		image.UpdatedAt = image.CreatedAt
	}
	if image.UserId == "" {
		return nil, errors.New("userId is required")
	}
	if image.ImageLink == "" {
		return nil, errors.New("image link is required")
	}

	return s.imageRepo.Create(ctx, image)
}

func (s *Service) persistUploadedObject(
	ctx context.Context,
	userID string,
	imageName *string,
	r io.Reader,
	size int64,
	contentType string,
) (*models.ImageUploadResponse, error) {
	imageID := cuid.New()
	key := ImageObjectKey(userID, imageID)

	if err := s.storage.PutObject(ctx, key, r, size, contentType); err != nil {
		return nil, fmt.Errorf("failed to upload image to object storage: %w", err)
	}

	now := time.Now()
	image := models.Image{
		ImageId:   imageID,
		ImageLink: s.publicImageURL(imageID),
		ImageName: imageName,
		UserId:    userID,
		AuditFields: models.AuditFields{
			CreatedAt: now,
			UpdatedAt: now,
		},
	}

	created, err := s.Create(ctx, image)
	if err != nil {
		_ = s.storage.DeleteObject(ctx, key)
		return nil, err
	}

	return &models.ImageUploadResponse{
		ImageId:   created.ImageId,
		ImageLink: created.ImageLink,
		ImageName: created.ImageName,
		CreatedAt: created.CreatedAt,
	}, nil
}

func seekerSize(r io.Seeker) (int64, error) {
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	return size, nil
}

// Upload validates and stores a multipart image upload.
func (s *Service) Upload(ctx context.Context, userID string, imageName *string, file multipart.File) (*models.ImageUploadResponse, error) {
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	if file == nil {
		return nil, errors.New("image file is required")
	}
	if s.storage == nil {
		return nil, errors.New("image upload service is not configured")
	}

	contentType, err := storage.DetectImageContentType(file)
	if err != nil {
		return nil, err
	}
	size, err := seekerSize(file)
	if err != nil {
		return nil, fmt.Errorf("failed to determine image size: %w", err)
	}

	return s.persistUploadedObject(ctx, userID, imageName, file, size, contentType)
}

func decodeBase64Image(raw string) ([]byte, string, error) {
	payload := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(payload), "data:") {
		comma := strings.IndexByte(payload, ',')
		if comma < 0 || !strings.HasSuffix(strings.ToLower(payload[:comma]), ";base64") {
			return nil, "", errors.New("invalid base64 image data URI")
		}
		payload = payload[comma+1:]
	}

	if base64.StdEncoding.DecodedLen(len(payload)) > int(storage.MaxImageUploadBytes)+3 {
		return nil, "", errors.New("image exceeds maximum allowed size of 10MB")
	}

	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, "", fmt.Errorf("invalid base64 image encoding: %w", err)
	}
	if int64(len(decoded)) > storage.MaxImageUploadBytes {
		return nil, "", errors.New("image exceeds maximum allowed size of 10MB")
	}

	contentType, err := storage.DetectImageContentType(bytes.NewReader(decoded))
	if err != nil {
		return nil, "", err
	}
	return decoded, contentType, nil
}

// UploadBase64 decodes, validates, and stores a base64-encoded image upload.
func (s *Service) UploadBase64(ctx context.Context, userID string, imageData string, imageName *string) (*models.ImageUploadResponse, error) {
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	if imageData == "" {
		return nil, errors.New("image data is required")
	}
	if s.storage == nil {
		return nil, errors.New("image upload service is not configured")
	}

	decoded, contentType, err := decodeBase64Image(imageData)
	if err != nil {
		return nil, err
	}

	return s.persistUploadedObject(ctx, userID, imageName, bytes.NewReader(decoded), int64(len(decoded)), contentType)
}

// UploadBytes stores raw image bytes fetched server-side (e.g. Figma assets).
// The content type comes from the magic bytes, as for uploads.
func (s *Service) UploadBytes(ctx context.Context, userID string, imageName *string, data []byte) (*models.ImageUploadResponse, error) {
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	if len(data) == 0 {
		return nil, errors.New("image data is required")
	}
	if int64(len(data)) > storage.MaxImageUploadBytes {
		return nil, errors.New("image exceeds maximum allowed size of 10MB")
	}
	if s.storage == nil {
		return nil, errors.New("image upload service is not configured")
	}
	contentType, err := storage.DetectImageContentType(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return s.persistUploadedObject(ctx, userID, imageName, bytes.NewReader(data), int64(len(data)), contentType)
}

// ListByUser returns all non-deleted images belonging to userID.
func (s *Service) ListByUser(ctx context.Context, userID string) ([]models.Image, error) {
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	return s.imageRepo.ListByUser(ctx, userID)
}

// GetByID returns a single non-deleted image owned by userID.
func (s *Service) GetByID(ctx context.Context, imageID, userID string) (*models.Image, error) {
	if imageID == "" {
		return nil, errors.New("image id is required")
	}
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	return s.imageRepo.GetByID(ctx, imageID, userID)
}

// PublicURL looks up an active image record and mints a short-lived presigned GET URL.
func (s *Service) PublicURL(ctx context.Context, imageID string) (string, error) {
	if imageID == "" {
		return "", errors.New("image id is required")
	}
	if s.storage == nil {
		return "", errors.New("image storage service is not configured")
	}
	img, err := s.imageRepo.GetPublicByID(ctx, imageID)
	if err != nil {
		return "", err
	}
	return s.storage.PresignedGetURL(ctx, ImageObjectKey(img.UserId, img.ImageId), presignedImageURLTTL)
}

// Delete removes the image metadata record and best-effort deletes the backing object.
func (s *Service) Delete(ctx context.Context, imageID, userID string) error {
	if imageID == "" {
		return errors.New("image id is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}
	if err := s.imageRepo.Delete(ctx, imageID, userID); err != nil {
		return err
	}
	if s.storage != nil {
		_ = s.storage.DeleteObject(ctx, ImageObjectKey(userID, imageID))
	}
	return nil
}

// SoftDelete marks an image record as deleted for userID.
func (s *Service) SoftDelete(ctx context.Context, imageID, userID string) error {
	if imageID == "" {
		return errors.New("image id is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}
	return s.imageRepo.SoftDelete(ctx, imageID, userID)
}

// ListAll returns non-deleted images across all users with optional pagination.
func (s *Service) ListAll(ctx context.Context, limit, offset int) ([]models.Image, error) {
	if limit < 0 {
		return nil, errors.New("limit cannot be negative")
	}
	if offset < 0 {
		return nil, errors.New("offset cannot be negative")
	}
	return s.imageRepo.ListAll(ctx, limit, offset)
}
