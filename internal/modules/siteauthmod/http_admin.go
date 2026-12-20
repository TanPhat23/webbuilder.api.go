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

func escapeLikePattern(raw string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(raw)
}

func (m *Module) ListUsers(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	q := strings.TrimSpace(c.Query("q"))
	role := strings.ToLower(strings.TrimSpace(c.Query("role")))
	if role != "" && !rolePattern.MatchString(role) {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid role filter"})
	}

	tx := m.db.WithContext(c.RequestCtx()).Model(&models.SiteUser{}).Where(`"ProjectId" = ?`, projectID)
	if q != "" {
		pattern := "%" + escapeLikePattern(q) + "%"
		tx = tx.Where(`("Email" ILIKE ? ESCAPE '\' OR "Name" ILIKE ? ESCAPE '\')`, pattern, pattern)
	}
	if role != "" {
		tx = tx.Where(`jsonb_exists("Roles", ?)`, role)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to list site users"})
	}

	var users []models.SiteUser
	if err := tx.
		Order(`"CreatedAt" DESC`).
		Limit(200).
		Find(&users).Error; err != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to list site users"})
	}
	out := make([]SiteUserView, 0, len(users))
	for _, u := range users {
		out = append(out, toSiteUserView(u))
	}
	return utils.SendJSON(c, http.StatusOK, fiber.Map{"users": out, "total": total})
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
	now := time.Now()
	user := models.SiteUser{
		ID:              uuid.Must(uuid.NewV7()).String(),
		ProjectID:       projectID,
		Email:           email,
		Name:            name,
		PasswordHash:    string(hash),
		Roles:           rolesJSON,
		TokenVersion:    1,
		EmailVerifiedAt: &now,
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
		Name          *string  `json:"name"`
		Roles         []string `json:"roles"`
		Password      *string  `json:"password"`
		EmailVerified *bool    `json:"emailVerified"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": "Invalid request body"})
	}
	updates := map[string]any{}
	bumpTokenVersion := false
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
		bumpTokenVersion = true
	}
	if body.Password != nil {
		if msg := validatePassword(*body.Password); msg != "" {
			return utils.SendJSON(c, http.StatusBadRequest, fiber.Map{"error": msg})
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*body.Password), bcrypt.DefaultCost)
		if err != nil {
			return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to update password"})
		}
		updates["PasswordHash"] = string(hash)
		bumpTokenVersion = true
	}
	if body.EmailVerified != nil {
		if *body.EmailVerified {
			now := time.Now()
			updates["EmailVerifiedAt"] = &now
			updates["EmailVerificationTokenHash"] = nil
			updates["EmailVerificationExpiresAt"] = nil
		} else {
			updates["EmailVerifiedAt"] = nil
		}
	}
	if bumpTokenVersion {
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

// RevokeUserSessions increments TokenVersion so all existing sessions for the user are invalidated.
func (m *Module) RevokeUserSessions(c fiber.Ctx) error {
	if !m.requireDB(c) {
		return nil
	}
	projectID := strings.TrimSpace(c.Params("projectid"))
	userID := strings.TrimSpace(c.Params("userId"))
	res := m.db.WithContext(c.RequestCtx()).Model(&models.SiteUser{}).
		Where(`"ProjectId" = ? AND "Id" = ?`, projectID, userID).
		Update("TokenVersion", gorm.Expr(`"TokenVersion" + 1`))
	if res.Error != nil {
		return utils.SendJSON(c, http.StatusInternalServerError, fiber.Map{"error": "Failed to revoke sessions"})
	}
	if res.RowsAffected == 0 {
		return utils.SendJSON(c, http.StatusNotFound, fiber.Map{"error": "User not found"})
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
