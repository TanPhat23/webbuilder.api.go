package siteauthmod

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

func (m *Module) Signup(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "signup") {
		return nil
	}
	var body struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		Name        string `json:"name"`
		CallbackURL string `json:"callbackUrl"`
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
	proj, cfg, err := m.loadNativeAuthProject(c.RequestCtx(), projectID)
	if err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Authentication is not enabled for this site"})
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
	now := time.Now()
	user := models.SiteUser{
		ID:           uuid.Must(uuid.NewV7()).String(),
		ProjectID:    projectID,
		Email:        email,
		Name:         name,
		PasswordHash: string(hash),
		Roles:        rolesJSON,
		TokenVersion: 1,
	}

	var rawVerifyToken string
	if cfg.RequireEmailConfirmation {
		rawTok, tokHash, tokErr := generateVerificationToken()
		if tokErr != nil {
			return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create account"})
		}
		rawVerifyToken = rawTok
		exp := now.Add(emailVerificationTokenTTL)
		user.EmailVerificationTokenHash = &tokHash
		user.EmailVerificationExpiresAt = &exp
	} else {
		user.EmailVerifiedAt = &now
	}

	if err := m.db.WithContext(c.RequestCtx()).Create(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "23505") {
			return utils.SendJSON(c, http.StatusConflict, fiber.Map{"error": "Unable to create account with this email"})
		}
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to create account"})
	}

	if cfg.RequireEmailConfirmation {
		if m.mailer != nil {
			confirmLink := buildConfirmationLink(body.CallbackURL, proj, rawVerifyToken)
			if sendErr := m.mailer.SendSiteConfirmationEmail(user.Email, proj.Name, confirmLink); sendErr != nil {
				return utils.SendJSON(c, http.StatusBadGateway, fiber.Map{"error": "Account created, but we could not send the confirmation email. Please try resending."})
			}
		}
		return utils.SendJSON(c, http.StatusCreated, AuthResult{
			User:                 toSiteUserView(user),
			ConfirmationRequired: true,
		})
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
	_, cfg, err := m.loadNativeAuthProject(c.RequestCtx(), projectID)
	if err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Authentication is not enabled for this site"})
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
	if cfg.RequireEmailConfirmation && user.EmailVerifiedAt == nil {
		return utils.SendJSON(c, http.StatusForbidden, fiber.Map{
			"error": "Please confirm your email address before signing in.",
			"code":  "email_not_confirmed",
		})
	}

	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to initialize session"})
	}
	return utils.SendJSON(c, http.StatusOK, res)
}

func (m *Module) VerifyEmail(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "verify-email") {
		return nil
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	rawToken := strings.TrimSpace(body.Token)
	if len(rawToken) < 16 || len(rawToken) > 256 {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid or expired confirmation link"})
	}
	if _, _, err := m.loadNativeAuthProject(c.RequestCtx(), projectID); err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Authentication is not enabled for this site"})
		}
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "Project not found"})
	}

	tokenHash := hashVerificationToken(rawToken)
	var user models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ? AND "EmailVerificationTokenHash" = ?`, projectID, tokenHash).
		First(&user).Error; err != nil {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Confirmation link is invalid or has already been used"})
	}
	now := time.Now()
	if user.EmailVerificationExpiresAt == nil || now.After(*user.EmailVerificationExpiresAt) {
		return utils.SendJSON(c, http.StatusUnauthorized, fiber.Map{"error": "Confirmation link has expired. Please request a new one."})
	}

	if err := m.db.WithContext(c.RequestCtx()).Model(&user).Updates(map[string]any{
		"EmailVerifiedAt":            now,
		"EmailVerificationTokenHash": nil,
		"EmailVerificationExpiresAt": nil,
	}).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to confirm email"})
	}
	user.EmailVerifiedAt = &now
	user.EmailVerificationTokenHash = nil
	user.EmailVerificationExpiresAt = nil

	res, err := issueTokenForUser(user)
	if err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Email confirmed, but session could not be initialized"})
	}
	return utils.SendJSON(c, http.StatusOK, res)
}

func (m *Module) ResendVerification(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectId"))
	if !m.checkBodyAndRateLimit(c, projectID, "resend-verification") {
		return nil
	}
	var body struct {
		Email       string `json:"email"`
		CallbackURL string `json:"callbackUrl"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !emailPattern.MatchString(email) || len(email) > 320 {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Please enter a valid email address"})
	}
	proj, cfg, err := m.loadNativeAuthProject(c.RequestCtx(), projectID)
	if err != nil {
		if errors.Is(err, errNativeAuthDisabled) {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Authentication is not enabled for this site"})
		}
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "Project not found"})
	}
	if !cfg.RequireEmailConfirmation {
		return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
	}

	var user models.SiteUser
	if err := m.db.WithContext(c.RequestCtx()).
		Where(`"ProjectId" = ? AND LOWER("Email") = ?`, projectID, email).
		First(&user).Error; err != nil {
		// Always return 200 to prevent account enumeration.
		return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
	}
	if user.EmailVerifiedAt != nil {
		return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
	}

	rawTok, tokHash, tokErr := generateVerificationToken()
	if tokErr != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to generate confirmation link"})
	}
	exp := time.Now().Add(emailVerificationTokenTTL)
	if err := m.db.WithContext(c.RequestCtx()).Model(&user).Updates(map[string]any{
		"EmailVerificationTokenHash": tokHash,
		"EmailVerificationExpiresAt": exp,
	}).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to send confirmation email"})
	}
	if m.mailer != nil {
		confirmLink := buildConfirmationLink(body.CallbackURL, proj, rawTok)
		if sendErr := m.mailer.SendSiteConfirmationEmail(user.Email, proj.Name, confirmLink); sendErr != nil {
			return utils.SendJSON(c, http.StatusBadGateway, fiber.Map{"error": "Unable to send confirmation email right now"})
		}
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"ok": true})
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
