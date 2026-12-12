package models

import (
	"encoding/json"
	"strings"
	"time"
)

// SiteUser stores an end-user account scoped to a single WebBuilder project
// for built-in site authentication ("webbuilder" provider).
type SiteUser struct {
	ID           string          `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	ProjectID    string          `gorm:"column:ProjectId;type:varchar(255);not null" json:"projectId"`
	Email        string          `gorm:"column:Email;type:varchar(320);not null" json:"email"`
	Name         string          `gorm:"column:Name;type:varchar(160);not null;default:''" json:"name"`
	PasswordHash string          `gorm:"column:PasswordHash;type:varchar(255);not null" json:"-"`
	Roles                      json.RawMessage `gorm:"column:Roles;type:jsonb;not null;default:'[\"customer\"]'" json:"roles"`
	TokenVersion               int             `gorm:"column:TokenVersion;not null;default:1" json:"-"`
	EmailVerifiedAt            *time.Time      `gorm:"column:EmailVerifiedAt" json:"emailVerifiedAt,omitempty"`
	EmailVerificationTokenHash *string         `gorm:"column:EmailVerificationTokenHash;type:varchar(128)" json:"-"`
	EmailVerificationExpiresAt *time.Time      `gorm:"column:EmailVerificationExpiresAt" json:"-"`
	CreatedAt                  time.Time       `gorm:"column:CreatedAt;autoCreateTime" json:"createdAt"`
	UpdatedAt                  time.Time       `gorm:"column:UpdatedAt;autoUpdateTime" json:"updatedAt"`
}

func (SiteUser) TableName() string {
	return `public."SiteUser"`
}

// ParseRoles decodes the JSONB roles array into a normalized lowercase slice.
func (u SiteUser) ParseRoles() []string {
	var raw []string
	if len(u.Roles) > 0 {
		_ = json.Unmarshal(u.Roles, &raw)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		clean := strings.ToLower(strings.TrimSpace(r))
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}
