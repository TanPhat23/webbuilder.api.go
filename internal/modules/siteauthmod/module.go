package siteauthmod

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

const (
	maxAuthBodyBytes          = 16 << 10
	maxPasswordBytes          = 72 // bcrypt hard limit
	maxNameChars              = 160
	emailVerificationTokenTTL = 24 * time.Hour
)

var (
	emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	rolePattern  = regexp.MustCompile(`^[a-z][a-z0-9_:-]{0,40}$`)
)

// SiteEmailSender sends white-labeled transactional auth emails for a site.
type SiteEmailSender interface {
	SendSiteConfirmationEmail(to, siteName, confirmLink string) error
}

// SiteUserView is the public JSON representation of a site user (never includes PasswordHash).
type SiteUserView struct {
	ID            string    `json:"id"`
	Email         string    `json:"email"`
	Name          string    `json:"name,omitempty"`
	Role          string    `json:"role,omitempty"`
	Roles         []string  `json:"roles"`
	EmailVerified bool      `json:"emailVerified"`
	CreatedAt     time.Time `json:"createdAt"`
}

// AuthResult is returned by signup/login/verify-email.
type AuthResult struct {
	User                 SiteUserView `json:"user"`
	AccessToken          string       `json:"accessToken,omitempty"`
	ExpiresIn            int          `json:"expiresIn,omitempty"`
	ConfirmationRequired bool         `json:"confirmationRequired,omitempty"`
}

// Module provides built-in site-visitor authentication and user management.
type Module struct {
	db       *gorm.DB
	projects httpx.PublicProjectGetter
	visitors httpx.SiteVisitorResolver
	limiter  *authRateLimiter
	mailer   SiteEmailSender
}

// New constructs the native site-auth module.
func New(db *gorm.DB, projects httpx.PublicProjectGetter) *Module {
	m := &Module{
		db:       db,
		projects: projects,
		limiter:  newAuthRateLimiter(),
	}
	m.visitors = httpx.SiteVisitorResolver{
		Projects:       projects,
		NativeVerifier: m.VerifyNativeUser,
	}
	return m
}

// WithMailer configures the transactional email sender used for email confirmation.
func (m *Module) WithMailer(mailer SiteEmailSender) *Module {
	m.mailer = mailer
	return m
}

// VerifyNativeUser checks that a native site user still exists, matches tokenVersion,
// and returns the user's live roles from Postgres.
func (m *Module) VerifyNativeUser(ctx context.Context, projectID, userID string, tokenVersion int) (*siteauth.SiteVisitor, bool) {
	if m.db == nil || projectID == "" || userID == "" {
		return nil, false
	}
	if tokenVersion <= 0 {
		tokenVersion = 1
	}
	var user models.SiteUser
	if err := m.db.WithContext(ctx).
		Select(`"Id"`, `"ProjectId"`, `"Roles"`, `"TokenVersion"`).
		Where(`"ProjectId" = ? AND "Id" = ?`, projectID, userID).
		First(&user).Error; err != nil {
		return nil, false
	}
	if user.TokenVersion != tokenVersion {
		return nil, false
	}
	return &siteauth.SiteVisitor{
		UserID:    user.ID,
		ProjectID: user.ProjectID,
		Roles:     user.ParseRoles(),
	}, true
}

// RegisterRoutes mounts public visitor auth routes and builder user-management routes.
func (m *Module) RegisterRoutes(r *httpx.Router) {
	pub := "/public/projects/:projectId/site-auth"
	r.Public(fiber.MethodPost, pub+"/signup", m.Signup)
	r.Public(fiber.MethodPost, pub+"/login", m.Login)
	r.Public(fiber.MethodPost, pub+"/verify-email", m.VerifyEmail)
	r.Public(fiber.MethodPost, pub+"/resend-verification", m.ResendVerification)
	r.Public(fiber.MethodGet, pub+"/me", m.Me)
	r.Public(fiber.MethodPatch, pub+"/me", m.UpdateMe)
	r.Public(fiber.MethodPost, pub+"/change-password", m.ChangePassword)

	base := "/projects/:projectid/site-users"
	r.Project(fiber.MethodGet, base, "projectid", authz.PermCMSView, m.ListUsers)
	r.Project(fiber.MethodPost, base, "projectid", authz.PermCMSEdit, m.CreateUser)
	r.Project(fiber.MethodPatch, base+"/:userId", "projectid", authz.PermCMSEdit, m.UpdateUser)
	r.Project(fiber.MethodPost, base+"/:userId/revoke-sessions", "projectid", authz.PermCMSEdit, m.RevokeUserSessions)
	r.Project(fiber.MethodDelete, base+"/:userId", "projectid", authz.PermCMSEdit, m.DeleteUser)
}

func (m *Module) requireDB(c fiber.Ctx) bool {
	if m.db == nil {
		_ = utils.SendJSON(c, fiber.StatusServiceUnavailable, fiber.Map{"error": "Site authentication is unavailable"})
		return false
	}
	return true
}

func (m *Module) checkBodyAndRateLimit(c fiber.Ctx, projectID, action string) bool {
	if len(c.Body()) > maxAuthBodyBytes {
		_ = utils.SendJSON(c, fiber.StatusRequestEntityTooLarge, fiber.Map{"error": "Request body is too large"})
		return false
	}
	if !m.limiter.allow(c.IP()+"|"+projectID+"|"+action, time.Now()) {
		c.Set("Retry-After", "60")
		_ = utils.SendJSON(c, fiber.StatusTooManyRequests, fiber.Map{"error": "Too many attempts. Please try again shortly."})
		return false
	}
	return true
}

var errNativeAuthDisabled = errors.New("built-in authentication is not enabled for this site")

func (m *Module) loadNativeAuthProject(ctx context.Context, projectID string) (models.Project, models.ProjectAuthConfig, error) {
	var proj models.Project
	if err := m.db.WithContext(ctx).
		Select(`"Id"`, `"Name"`, `"AuthConfig"`, `"Subdomain"`, `"CustomDomain"`).
		Where(`"Id" = ?`, projectID).
		First(&proj).Error; err != nil {
		return models.Project{}, models.ProjectAuthConfig{}, err
	}
	if proj.AuthConfig == nil {
		return models.Project{}, models.ProjectAuthConfig{}, errNativeAuthDisabled
	}
	var cfg models.ProjectAuthConfig
	if err := json.Unmarshal(*proj.AuthConfig, &cfg); err != nil {
		return models.Project{}, models.ProjectAuthConfig{}, errNativeAuthDisabled
	}
	if strings.ToLower(strings.TrimSpace(cfg.Provider)) != "webbuilder" {
		return models.Project{}, models.ProjectAuthConfig{}, errNativeAuthDisabled
	}
	return proj, cfg, nil
}

func toSiteUserView(u models.SiteUser) SiteUserView {
	roles := u.ParseRoles()
	primaryRole := ""
	if len(roles) > 0 {
		primaryRole = roles[0]
	}
	return SiteUserView{
		ID:            u.ID,
		Email:         u.Email,
		Name:          u.Name,
		Role:          primaryRole,
		Roles:         roles,
		EmailVerified: u.EmailVerifiedAt != nil,
		CreatedAt:     u.CreatedAt,
	}
}

func normalizeRoles(raw []string, fallback []string) ([]string, error) {
	if len(raw) == 0 {
		return fallback, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		clean := strings.ToLower(strings.TrimSpace(r))
		if clean == "" {
			continue
		}
		if !rolePattern.MatchString(clean) {
			return nil, errors.New("invalid role name: " + clean)
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return fallback, nil
	}
	return out, nil
}

func validatePassword(password string) string {
	if len(password) < 6 {
		return "Password must be at least 6 characters"
	}
	if len(password) > maxPasswordBytes {
		return "Password must be 72 bytes or fewer"
	}
	return ""
}
