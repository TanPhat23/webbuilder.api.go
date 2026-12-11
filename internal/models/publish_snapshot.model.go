package models

import (
	"encoding/json"
	"time"
)

// PublishSnapshot stores an immutable published version of a project's pages,
// elements, logic, styles, and header so draft edits do not go live until published.
type PublishSnapshot struct {
	ID          string           `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	ProjectId   string           `gorm:"column:ProjectId;type:varchar(255);not null;index" json:"projectId"`
	Version     int              `gorm:"column:Version;not null" json:"version"`
	Note        string           `gorm:"column:Note;type:text;not null;default:''" json:"note"`
	PublishedBy string           `gorm:"column:PublishedBy;type:varchar(255);not null;default:''" json:"publishedBy"`
	Pages       json.RawMessage  `gorm:"column:Pages;type:jsonb;not null" json:"pages"`
	Elements    json.RawMessage  `gorm:"column:Elements;type:jsonb;not null" json:"elements"`
	Styles      *json.RawMessage `gorm:"column:Styles;type:jsonb" json:"styles,omitempty"`
	Header      *json.RawMessage `gorm:"column:Header;type:jsonb" json:"header,omitempty"`
	Logic       json.RawMessage  `gorm:"column:Logic;type:jsonb" json:"logic,omitempty"`
	CreatedAt   time.Time        `gorm:"column:CreatedAt;autoCreateTime" json:"createdAt"`
}

func (PublishSnapshot) TableName() string {
	return `public."PublishSnapshot"`
}

// PublishSnapshotSummary omits the heavy Pages/Elements payloads for version history lists.
type PublishSnapshotSummary struct {
	ID          string    `json:"id"`
	ProjectId   string    `json:"projectId"`
	Version     int       `json:"version"`
	Note        string    `json:"note"`
	PublishedBy string    `json:"publishedBy"`
	CreatedAt   time.Time `json:"createdAt"`
	IsActive    bool      `json:"isActive"`
}
