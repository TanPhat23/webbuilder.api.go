package siteauthmod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/internal/siteauth"
	"my-go-app/pkg/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	maxAuthBodyBytes  = 16 << 10
	maxPasswordBytes  = 72 // bcrypt hard limit
	maxNameChars      = 160
	rateLimitWindow   = time.Minute
	rateLimitMaxReqs  = 15
	rateLimitMaxKeys  = 10_000
)

var (
	emailPattern    = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	rolePattern     = regexp.MustCompile(`^[a-z][a-z0-9_:-]{0,40}$`)
	dummyBcryptHash = mustDummyHash()
)

func mustDummyHash() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("dummy-constant-time-password"), bcrypt.DefaultCost)
	if err != nil {
		return []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")
	}
	return h
}

type authRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newAuthRateLimiter() *authRateLimiter {
	return &authRateLimiter{buckets: make(map[string][]time.Time)}
}

func (l *authRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-rateLimitWindow)
	if len(l.buckets) > rateLimitMaxKeys {
		for k, times := range l.buckets {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	existing := l.buckets[key]
	kept := existing[:0]
	for _, ts := range existing {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rateLimitMaxReqs {
		l.buckets[key] = kept
		return false
	}
	l.buckets[key] = append(kept, now)
	return true
}

// SiteUserView is the public JSON representation of a site user (never includes PasswordHash).
type SiteUserView struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name,omitempty"`
	Role      string    `json:"role,omitempty"`
	Roles     []string  `json:"roles"`
	CreatedAt time.Time `json:"createdAt"`
}

// AuthResult is returned by signup/login.
type AuthResult struct {
	User        SiteUserView `json:"user"`
	AccessToken string       `json:"accessToken"`
	ExpiresIn   int          `json:"expiresIn"`
}

// Module provides built-in site-visitor authentication and user management.
type Module struct {
	db       *gorm.DB
	projects httpx.PublicProjectGetter
	visitors httpx.SiteVisitorResolver
	limiter  *authRateLimiter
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
	r.Public(fiber.MethodGet, pub+"/me", m.Me)
	r.Public(fiber.MethodPatch, pub+"/me", m.UpdateMe)
	r.Public(fiber.MethodPost, pub+"/change-password", m.ChangePassword)

	base := "/projects/:projectid/site-users"
	r.Project(fiber.MethodGet, base, "projectid", authz.PermCMSView, m.ListUsers)
	r.Project(fiber.MethodPost, base, "projectid", authz.PermCMSEdit, m.CreateUser)
	r.Project(fiber.MethodPatch, base+"/:userId", "projectid", authz.PermCMSEdit, m.UpdateUser)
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

func (m *Module) ensureNativeAuthEnabled(ctx context.Context, projectID string) error {
	var proj models.Project
	if err := m.db.WithContext(ctx).Select(`"Id"`, `"AuthConfig"`).Where(`"Id" = ?`, projectID).First(&proj).Error; err != nil {
		return err
	}
	if proj.AuthConfig == nil {
		return errNativeAuthDisabled
	}
	var cfg models.ProjectAuthConfig
	if err := json.Unmarshal(*proj.AuthConfig, &cfg); err != nil {
		return errNativeAuthDisabled
	}
	if strings.ToLower(strings.TrimSpace(cfg.Provider)) != "webbuilder" {
		return errNativeAuthDisabled
	}
	return nil
}

func toSiteUserView(u models.SiteUser) SiteUserView {
	roles := u.ParseRoles()
	primaryRole := ""
	if len(roles) > 0 {
		primaryRole = roles[0]
	}
	return SiteUserView{
		ID:        u.ID,
		Email:     u.Email,
		Name:      u.Name,
		Role:      primaryRole,
		Roles:     roles,
		CreatedAt: u.CreatedAt,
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

func issueTokenForUser(u models.SiteUser) (AuthResult, error) {
	secret := siteauth.ResolveNativeTokenSecret()
	if secret == "" {
		return AuthResult{}, errors.New("site auth signing secret is not configured")
	}
	roles := u.ParseRoles()
	tv := u.TokenVersion
	if tv <= 0 {
		tv = 1
	}
	token, err := siteauth.SignNativeToken(
		siteauth.SiteVisitor{UserID: u.ID, ProjectID: u.ProjectID, Roles: roles},
		u.Email,
		u.Name,
		tv,
		secret,
		siteauth.DefaultNativeTokenTTL,
		time.Now(),
	)
	if err != nil {
		return AuthResult{}, err
	}
	return AuthResult{
		User:        toSiteUserView(u),
		AccessToken: token,
		ExpiresIn:   int(siteauth.DefaultNativeTokenTTL.Seconds()),
	}, nil
}

func (m *Module) Signup(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "signup") {
		return nil
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !emailPattern.MatchString(email) || len(email) > 320 {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Please enter a valid email address"})
	}
	if msg := validatePassword(body.Password); msg != "" {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": msg})
	}
	name := strings.TrimSpace(body.Name)
	if len(name) > maxNameChars {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Name must be 160 characters or fewer"})
	}
	if err := m.ensureNativeAuthEnabled(c.RequestCtx(), projectID); err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Built-in authentication is not enabled for this site"})
		}
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "Project not found"})
	}

	var existing int64
	if err := m.db.WithContext(c.RequestCtx()).Model(&models.SiteUser{}).
		Where(`"ProjectId" = ? AND LOWER("Email") = ?`, projectID, email).
		Count(&existing).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create account"})
	}
	if existing > 0 {
		return utils.SendJSON(c, http.StatusConflict, fiber.Map{"error": "Unable to create account with this email"})
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create account"})
	}
	rolesJSON, _ := json.Marshal([]string{"customer"})
	user := models.SiteUser{
		ID:           uuid.Must(uuid.NewV7()).String(),
		ProjectID:    projectID,
		Email:        email,
		Name:         name,
		PasswordHash: string(hash),
		Roles:        rolesJSON,
		TokenVersion: 1,
	}
	if err := m.db.WithContext(c.RequestCtx()).Create(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "23505") {
			return utils.SendJSON(c, http.StatusConflict, fiber.Map{"error": "Unable to create account with this email"})
		}
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create account"})
	}
	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to initialize session"})
	}
	return utils.SendJSON(c, http.StatusCreated, res)
}

func (m *Module) Login(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "login") {
		return nil
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || body.Password == "" || len(body.Password) > maxPasswordBytes {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Invalid email or password"})
	}
	if err := m.ensureNativeAuthEnabled(c.RequestCtx(), projectID); err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Built-in authentication is not enabled for this site"})
		}
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "Project not found"})
	}

	var user models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ? AND LOWER("Email") = ?`, projectID, email).
		First(&user).Error; err != nil {
		_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(body.Password))
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Invalid email or password"})
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(body.Password)); err != nil {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Invalid email or password"})
	}

	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to initialize session"})
	}
	return utils.SendJSON(c, http.StatusOK, res)
}

func (m *Module) resolveCurrentSiteUser(c fiber.Ctx) (models.SiteUser, bool) {
	projectID := strings.TrimSpace(c.Params("projectId"))
	visitor, _ := m.visitors.Resolve(c, projectID)
	if visitor == nil {
		_ = utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Sign in required"})
		return models.SiteUser{}, false
	}
	var user models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ? AND "Id" = ?`, projectID, visitor.UserID).
		First(&user).Error; err != nil {
		_ = utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Account not found"})
		return models.SiteUser{}, false
	}
	return user, true
}

func (m *Module) Me(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	user, ok := m.resolveCurrentSiteUser(c)
	if !ok {
		return nil
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"user": toSiteUserView(user)})
}

func (m *Module) UpdateMe(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "update-me") {
		return nil
	}
	user, ok := m.resolveCurrentSiteUser(c)
	if !ok {
		return nil
	}
	var body struct {
		Name  *string `json:"name"`
		Email *string `json:"email"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	if body.Email != nil && strings.ToLower(strings.TrimSpace(*body.Email)) != strings.ToLower(user.Email) {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Email changes require verification and are not supported directly"})
	}
	updates := map[string]any{}
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if len(name) > maxNameChars {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Name must be 160 characters or fewer"})
		}
		updates["Name"] = name
	}
	if len(updates) > 0 {
		if err := m.db.WithContext(c.RequestCtx()).Model(&user).Updates(updates).Error; err != nil {
			return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Unable to update profile"})
		}
	}
	_ = m.db.WithContext(c.RequestCtx()).Where(`"Id" = ?`, user.ID).First(&user).Error
	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to refresh session"})
	}
	return utils.SendJSON(c, http.StatusOK, res)
}

func (m *Module) ChangePassword(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "change-password") {
		return nil
	}
	user, ok := m.resolveCurrentSiteUser(c)
	if !ok {
		return nil
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	if len(body.CurrentPassword) > maxPasswordBytes {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Current password is incorrect"})
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(body.CurrentPassword)); err != nil {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Current password is incorrect"})
	}
	if msg := validatePassword(body.NewPassword); msg != "" {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": msg})
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to update password"})
	}
	if err := m.db.WithContext(c.RequestCtx()).Model(&user).Updates(map[string]any{
		"PasswordHash": string(hash),
		"TokenVersion": gorm.Expr(`"TokenVersion" + 1`),
	}).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to update password"})
	}
	_ = m.db.WithContext(c.RequestCtx()).Where(`"Id" = ?`, user.ID).First(&user).Error
	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
	}
	return utils.SendJSON(c, http.StatusOK, res)
}

func (m *Module) ListUsers(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	var users []models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ?`, projectID).
		Order(`"CreatedAt" DESC`).
		Limit(200).
		Find(&users).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to list site users"})
	}
	out := make([]SiteUserView, 0, len(users))
	for _, u := range users {
		out = append(out, toSiteUserView(u))
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"users": out})
}

func (m *Module) CreateUser(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	var body struct {
		Email    string   `json:"email"`
		Password string   `json:"password"`
		Name     string   `json:"name"`
		Roles    []string `json:"roles"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !emailPattern.MatchString(email) || len(email) > 320 {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Please enter a valid email address"})
	}
	if msg := validatePassword(body.Password); msg != "" {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": msg})
	}
	name := strings.TrimSpace(body.Name)
	if len(name) > maxNameChars {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Name must be 160 characters or fewer"})
	}
	roles, err := normalizeRoles(body.Roles, []string{"customer"})
	if err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": err.Error()})
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create user"})
	}
	rolesJSON, _ := json.Marshal(roles)
	user := models.SiteUser{
		ID:           uuid.Must(uuid.NewV7()).String(),
		ProjectID:    projectID,
		Email:        email,
		Name:         name,
		PasswordHash: string(hash),
		Roles:        rolesJSON,
		TokenVersion: 1,
	}
	if err := m.db.WithContext(c.RequestCtx()).Create(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "23505") {
			return utils.SendJSON(c, http.StatusConflict, fiber.Map{"error": "An account with this email already exists"})
		}
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create user"})
	}
	return utils.SendJSON(c, http.StatusCreated, fiber.Map{"user": toSiteUserView(user)})
}

func (m *Module) UpdateUser(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	userID := strings.TrimSpace(c.Params("userId"))
	var body struct {
		Name  *string  `json:"name"`
		Roles []string `json:"roles"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	updates := map[string]any{}
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if len(name) > maxNameChars {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Name must be 160 characters or fewer"})
		}
		updates["Name"] = name
	}
	if body.Roles != nil {
		roles, err := normalizeRoles(body.Roles, []string{"customer"})
		if err != nil {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": err.Error()})
		}
		rolesJSON, _ := json.Marshal(roles)
		updates["Roles"] = rolesJSON
		updates["TokenVersion"] = gorm.Expr(`"TokenVersion" + 1`)
	}
	if len(updates) > 0 {
		res := m.db.WithContext(c.RequestCtx()).Model(&models.SiteUser{}).
			Where(`"ProjectId" = ? AND "Id" = ?`, projectID, userID).
			Updates(updates)
		if res.Error != nil {
			return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to update user"})
		}
		if res.RowsAffected == 0 {
			return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "User not found"})
		}
	}
	var user models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).Where(`"ProjectId" = ? AND "Id" = ?`, projectID, userID).First(&user).Error; err != nil {
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "User not found"})
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"user": toSiteUserView(user)})
}

func (m *Module) DeleteUser(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	userID := strings.TrimSpace(c.Params("userId"))
	res := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ? AND "Id" = ?`, projectID, userID).
		Delete(&models.SiteUser{})
	if res.Error != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to delete user"})
	}
	if res.RowsAffected == 0 {
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "User not found"})
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
}
