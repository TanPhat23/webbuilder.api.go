package models

import "time"

type ContentItem struct {
	FieldValues []ContentFieldValue `gorm:"foreignKey:ContentItemId" json:"fieldValues,omitempty"`
	ContentType *ContentType        `gorm:"foreignKey:ContentTypeId;references:Id" json:"contentType,omitempty"`

	Id            string        `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	ContentTypeId string        `gorm:"column:ContentTypeId;type:varchar(255);uniqueIndex:idx_contentitem_contenttype_slug;not null" json:"contentTypeId"`
	Slug          string        `gorm:"column:Slug;type:varchar(255);uniqueIndex:idx_contentitem_contenttype_slug;not null" json:"slug"`
	Title         string        `gorm:"column:Title;type:varchar(255);not null" json:"title"`
	Data          JSONMap       `gorm:"column:Data;type:jsonb;not null;default:'{}'" json:"data,omitempty"`
	Status        ContentStatus `gorm:"column:Status;type:varchar(32);not null;default:'draft'" json:"status"`
	Published     bool          `gorm:"column:Published;not null;default:false" json:"published"`
	PublishedAt   *time.Time    `gorm:"column:PublishedAt" json:"publishedAt,omitempty"`
	SiteUserId    *string       `gorm:"column:SiteUserId;type:varchar(255);index" json:"siteUserId,omitempty"`

	AuditFields
}

func (ContentItem) TableName() string {
	return `public."ContentItem"`
}