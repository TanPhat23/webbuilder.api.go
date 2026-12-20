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
