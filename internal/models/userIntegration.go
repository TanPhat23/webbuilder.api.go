package models

import "time"

// UserIntegration holds a user's credential for a third-party service. The
// secret is sealed (see internal/figma/secretbox.go) and never serialized.
type UserIntegration struct {
	Id            string    `gorm:"primaryKey;column:Id;type:varchar(255)" json:"-"`
	UserId        string    `gorm:"column:UserId;type:varchar(255);not null" json:"-"`
	Provider      string    `gorm:"column:Provider;type:varchar(32);not null" json:"provider"`
	SecretCipher  []byte    `gorm:"column:SecretCipher;not null" json:"-"`
	AccountHandle *string   `gorm:"column:AccountHandle;type:varchar(255)" json:"accountHandle,omitempty"`
	CreatedAt     time.Time `gorm:"column:CreatedAt" json:"createdAt"`
	UpdatedAt     time.Time `gorm:"column:UpdatedAt" json:"updatedAt"`
}

func (UserIntegration) TableName() string {
	return `public."UserIntegration"`
}
