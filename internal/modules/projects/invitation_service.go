package projects

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lucsky/cuid"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/events"
)

// InvitationServiceContract defines the business operations exposed to invitation HTTP handlers.
type InvitationServiceContract interface {
	Create(ctx context.Context, projectID, email string, role models.CollaboratorRole, invitedBy string) (*models.Invitation, error)
	Accept(ctx context.Context, token, userID string) error
	ListByProject(ctx context.Context, projectID, userID string) ([]models.Invitation, error)
	GetByID(ctx context.Context, id string) (*models.Invitation, error)
	Delete(ctx context.Context, id string) error
	RequireProjectOwnership(ctx context.Context, projectID, userID string) error
	Cancel(ctx context.Context, id string) error
	UpdateStatus(ctx context.Context, id string, status models.InvitationStatus) error
	ListPendingByProject(ctx context.Context, projectID, userID string) ([]models.Invitation, error)
}

func generateInvitationToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// InvitationService implements project invitation lifecycle and email dispatch.
type InvitationService struct {
	invitationRepo   InvitationRepository
	collaboratorRepo CollaboratorRepository
	projectRepo      ProjectRepository
	userRepo         UserGetter
	emailService     InvitationEmailSender
	baseURL          string
	bus              *events.Bus
	onAccessChanged  func(projectID, userID string)
}

// NewInvitationService constructs an InvitationService.
func NewInvitationService(
	invitationRepo InvitationRepository,
	collaboratorRepo CollaboratorRepository,
	projectRepo ProjectRepository,
	userRepo UserGetter,
	emailService InvitationEmailSender,
	baseURL string,
) *InvitationService {
	return &InvitationService{
		invitationRepo:   invitationRepo,
		collaboratorRepo: collaboratorRepo,
		projectRepo:      projectRepo,
		userRepo:         userRepo,
		emailService:     emailService,
		baseURL:          baseURL,
	}
}

// SetAccessChangedHook registers a callback invoked after an invitation is accepted.
func (s *InvitationService) SetAccessChangedHook(fn func(projectID, userID string)) {
	s.onAccessChanged = fn
}

// SetEventBus attaches an in-process event bus to publish AccessChanged events.
func (s *InvitationService) SetEventBus(bus *events.Bus) {
	s.bus = bus
}

func (s *InvitationService) Create(ctx context.Context, projectID, email string, role models.CollaboratorRole, invitedBy string) (*models.Invitation, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if email == "" {
		return nil, errors.New("email is required")
	}
	if invitedBy == "" {
		return nil, errors.New("invitedBy is required")
	}
	if role == "" {
		role = models.RoleEditor
	}
	if !authz.IsAssignableCollaboratorRole(authz.Role(role)) {
		return nil, fmt.Errorf("%w: role %q cannot be assigned in an invitation", authz.ErrForbidden, role)
	}

	project, err := s.projectRepo.GetByID(ctx, projectID, invitedBy)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, errors.New("project does not exist")
	}

	if s.userRepo == nil {
		return nil, errors.New("user lookup is not configured")
	}
	inviter, err := s.userRepo.GetByID(ctx, invitedBy)
	if err != nil {
		return nil, fmt.Errorf("failed to get inviter details: %w", err)
	}
	if inviter == nil {
		return nil, errors.New("inviter does not exist")
	}

	if inviter.Email == email {
		return nil, errors.New("cannot invite yourself")
	}

	existing, err := s.invitationRepo.ListByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, inv := range existing {
		if inv.Email == email && inv.AcceptedAt == nil {
			return nil, errors.New("invitation already sent to this email")
		}
	}

	token, err := generateInvitationToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate invitation token: %w", err)
	}

	invitation := &models.Invitation{
		Id:        cuid.New(),
		Email:     email,
		ProjectId: projectID,
		Role:      role,
		Token:     token,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
		CreatedAt: time.Now(),
	}

	created, err := s.invitationRepo.Create(ctx, invitation)
	if err != nil {
		return nil, err
	}

	if s.emailService != nil {
		inviteLink := fmt.Sprintf("%s/accept-invitation?token=%s", s.baseURL, invitation.Token)
		if err := s.emailService.SendInvitationEmail(email, project.Name, inviteLink); err != nil {
			fmt.Printf("Failed to send invitation email: %v\n", err)
		}
	}

	return created, nil
}

func (s *InvitationService) RequireProjectOwnership(ctx context.Context, projectID, userID string) error {
	if projectID == "" {
		return errors.New("projectId is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}

	project, err := s.projectRepo.GetByID(ctx, projectID, userID)
	if err != nil {
		return err
	}
	if project == nil {
		return errors.New("project does not exist")
	}
	if project.OwnerId != userID {
		return fmt.Errorf("%w: user is not the owner of this project", authz.ErrForbidden)
	}

	return nil
}

func (s *InvitationService) GetByID(ctx context.Context, id string) (*models.Invitation, error) {
	if id == "" {
		return nil, errors.New("invitation id is required")
	}
	return s.invitationRepo.GetByID(ctx, id)
}

func (s *InvitationService) Accept(ctx context.Context, token, userID string) error {
	if token == "" {
		return errors.New("token is required")
	}
	if userID == "" {
		return errors.New("userId is required")
	}

	invitation, err := s.invitationRepo.GetByToken(ctx, token)
	if err != nil {
		return err
	}
	if invitation == nil {
		return errors.New("invitation does not exist")
	}
	if !authz.IsAssignableCollaboratorRole(authz.Role(invitation.Role)) {
		return fmt.Errorf("%w: role %q cannot be assigned in an invitation", authz.ErrForbidden, invitation.Role)
	}

	if s.userRepo == nil {
		return errors.New("user lookup is not configured")
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to verify user: %w", err)
	}
	if user == nil {
		return authz.ErrUnauthorized
	}
	if !strings.EqualFold(user.Email, invitation.Email) {
		return fmt.Errorf("%w: invitation belongs to a different email", authz.ErrForbidden)
	}
	if s.projectRepo != nil {
		if access, err := s.projectRepo.GetAccess(ctx, invitation.ProjectId, userID); err == nil && access != nil {
			return errors.New("user already has access to this project")
		}
	}

	if err := s.invitationRepo.Accept(ctx, token, userID); err != nil {
		return err
	}
	emitAccessChanged(ctx, s.bus, s.onAccessChanged, invitation.ProjectId, userID)
	return nil
}

func (s *InvitationService) ListByProject(ctx context.Context, projectID, userID string) ([]models.Invitation, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if err := s.RequireProjectOwnership(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return s.invitationRepo.ListByProject(ctx, projectID)
}

func (s *InvitationService) requireInvitation(ctx context.Context, id string) (*models.Invitation, error) {
	if id == "" {
		return nil, errors.New("invitation id is required")
	}
	invitation, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if invitation == nil {
		return nil, errors.New("invitation does not exist")
	}
	return invitation, nil
}

func (s *InvitationService) Delete(ctx context.Context, id string) error {
	if _, err := s.requireInvitation(ctx, id); err != nil {
		return err
	}
	return s.invitationRepo.Delete(ctx, id)
}

func (s *InvitationService) Cancel(ctx context.Context, id string) error {
	if _, err := s.requireInvitation(ctx, id); err != nil {
		return err
	}
	return s.invitationRepo.Cancel(ctx, id)
}

func (s *InvitationService) UpdateStatus(ctx context.Context, id string, status models.InvitationStatus) error {
	if status == "" {
		return errors.New("status is required")
	}
	if _, err := s.requireInvitation(ctx, id); err != nil {
		return err
	}
	return s.invitationRepo.UpdateStatus(ctx, id, status)
}

func (s *InvitationService) ListPendingByProject(ctx context.Context, projectID, userID string) ([]models.Invitation, error) {
	if projectID == "" {
		return nil, errors.New("projectId is required")
	}
	if err := s.RequireProjectOwnership(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return s.invitationRepo.ListPendingByProject(ctx, projectID)
}
