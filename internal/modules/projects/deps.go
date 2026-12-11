package projects

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"my-go-app/internal/models"
)

// UserGetter looks up a user record by ID for invitation creation and acceptance.
type UserGetter interface {
	GetByID(ctx context.Context, userID string) (*models.User, error)
}

// InvitationEmailSender sends project collaborator invitation emails.
type InvitationEmailSender interface {
	SendInvitationEmail(to, projectName, inviteLink string) error
}

// PreviewElementGetter reads draft project elements for an active preview session.
type PreviewElementGetter interface {
	List(ctx context.Context, projectID string, pageID ...string) ([]models.EditorElement, error)
}

// PreviewContentTypeGetter resolves CMS content types belonging to a previewed project.
type PreviewContentTypeGetter interface {
	GetByID(ctx context.Context, id string) (*models.ContentType, error)
	ListByProject(ctx context.Context, projectID string) ([]models.ContentType, error)
}

// PreviewContentItemGetter reads draft CMS items belonging to a previewed project.
type PreviewContentItemGetter interface {
	ListByContentType(ctx context.Context, contentTypeID string) ([]models.ContentItem, error)
	GetBySlug(ctx context.Context, contentTypeID, slug string) (*models.ContentItem, error)
}

type gormUserGetter struct {
	db *gorm.DB
}

func (g *gormUserGetter) GetByID(ctx context.Context, userID string) (*models.User, error) {
	if userID == "" {
		return nil, errors.New("userID is required")
	}
	user, err := gorm.G[models.User](g.db).
		Where(`"Id" = ?`, userID).
		First(ctx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("user not found")
		}
		return nil, fmt.Errorf("failed to get user by ID: %w", err)
	}
	return &user, nil
}
