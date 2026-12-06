package models

import (
	"errors"
	"math"
	"strings"
	"time"
)

type AnchorType string

const (
	AnchorTypeElement AnchorType = "element"
	AnchorTypePage    AnchorType = "page"
)

// CommentThread represents a spatial review thread pinned on a page (and optionally anchored to an element).
type CommentThread struct {
	Author         *User            `gorm:"foreignKey:AuthorId;references:Id" json:"author,omitempty"`
	ResolvedByUser *User            `gorm:"foreignKey:ResolvedBy;references:Id" json:"resolvedByUser,omitempty"`
	Messages       []CommentMessage `gorm:"foreignKey:ThreadId;references:Id" json:"messages,omitempty"`

	AuditFields

	Id             string     `gorm:"primaryKey;column:Id;type:text" json:"id"`
	ProjectId      string     `gorm:"column:ProjectId;type:text;not null" json:"projectId"`
	PageId         string     `gorm:"column:PageId;type:text;not null" json:"pageId"`
	AuthorId       string     `gorm:"column:AuthorId;type:text;not null" json:"authorId"`
	ElementId      *string    `gorm:"column:ElementId;type:text" json:"elementId,omitempty"`
	ElementLabel   *string    `gorm:"column:ElementLabel;type:text" json:"elementLabel,omitempty"`
	AnchorType     AnchorType `gorm:"column:AnchorType;type:text;not null" json:"anchorType"`
	X              float64    `gorm:"column:X;type:double precision;not null;default:0" json:"x"`
	Y              float64    `gorm:"column:Y;type:double precision;not null;default:0" json:"y"`
	OffsetX        *float64   `gorm:"column:OffsetX;type:double precision" json:"offsetX,omitempty"`
	OffsetY        *float64   `gorm:"column:OffsetY;type:double precision" json:"offsetY,omitempty"`
	AnchorWidth    *int       `gorm:"column:AnchorWidth;type:integer" json:"anchorWidth,omitempty"`
	Resolved       bool       `gorm:"column:Resolved;not null;default:false" json:"resolved"`
	ResolvedBy     *string    `gorm:"column:ResolvedBy;type:text" json:"resolvedBy,omitempty"`
	ResolvedAt     *time.Time `gorm:"column:ResolvedAt" json:"resolvedAt,omitempty"`
	LastActivityAt time.Time  `gorm:"column:LastActivityAt;not null" json:"lastActivityAt"`

	Orphaned   bool `gorm:"-" json:"orphaned"`
	ReplyCount int  `gorm:"-" json:"replyCount"`
}

func (CommentThread) TableName() string {
	return `public."CommentThread"`
}

// CommentMessage represents a single message inside a CommentThread.
type CommentMessage struct {
	Author *User `gorm:"foreignKey:AuthorId;references:Id" json:"author,omitempty"`

	AuditFields

	Id       string     `gorm:"primaryKey;column:Id;type:text" json:"id"`
	ThreadId string     `gorm:"column:ThreadId;type:text;not null" json:"threadId"`
	AuthorId string     `gorm:"column:AuthorId;type:text;not null" json:"authorId"`
	Content  string     `gorm:"column:Content;type:text;not null" json:"content"`
	EditedAt *time.Time `gorm:"column:EditedAt" json:"editedAt,omitempty"`
}

func (CommentMessage) TableName() string {
	return `public."CommentMessage"`
}

// CommentAuthor is the public author shape embedded in comment responses.
type CommentAuthor struct {
	Id        string  `json:"id"`
	FirstName *string `json:"firstName,omitempty"`
	LastName  *string `json:"lastName,omitempty"`
	Email     string  `json:"email"`
	ImageUrl  *string `json:"imageUrl,omitempty"`
}

type CommentAnchorInput struct {
	AnchorType   AnchorType `json:"anchorType"`
	ElementID    *string    `json:"elementId,omitempty"`
	ElementLabel *string    `json:"elementLabel,omitempty"`
	X            float64    `json:"x"`
	Y            float64    `json:"y"`
	OffsetX      *float64   `json:"offsetX,omitempty"`
	OffsetY      *float64   `json:"offsetY,omitempty"`
	AnchorWidth  *int       `json:"anchorWidth,omitempty"`
}

type CreateCommentThreadRequest struct {
	PageId       string     `json:"pageId"       validate:"required,min=1"`
	AnchorType   AnchorType `json:"anchorType"   validate:"required"`
	ElementId    *string    `json:"elementId,omitempty"`
	ElementLabel *string    `json:"elementLabel,omitempty"`
	X            float64    `json:"x"`
	Y            float64    `json:"y"`
	OffsetX      *float64   `json:"offsetX,omitempty"`
	OffsetY      *float64   `json:"offsetY,omitempty"`
	AnchorWidth  *int       `json:"anchorWidth,omitempty"`
	Content      string     `json:"content"      validate:"required,min=1,max=5000"`
}

type UpdateCommentThreadRequest struct {
	Resolved     *bool       `json:"resolved,omitempty"`
	AnchorType   *AnchorType `json:"anchorType,omitempty"`
	ElementId    *string     `json:"elementId,omitempty"`
	ElementLabel *string     `json:"elementLabel,omitempty"`
	X            *float64    `json:"x,omitempty"`
	Y            *float64    `json:"y,omitempty"`
	OffsetX      *float64    `json:"offsetX,omitempty"`
	OffsetY      *float64    `json:"offsetY,omitempty"`
	AnchorWidth  *int        `json:"anchorWidth,omitempty"`
}

type CreateCommentMessageRequest struct {
	Content string `json:"content" validate:"required,min=1,max=5000"`
}

type UpdateCommentMessageRequest struct {
	Content string `json:"content" validate:"required,min=1,max=5000"`
}

type CommentThreadFilter struct {
	ProjectId string
	PageId    string
	ElementId string
	Resolved  *bool
	SortBy    string // "activity" (default), "newest", "oldest"
	Limit     int
	Offset    int
}

func ValidateCommentAnchor(in CommentAnchorInput) error {
	if in.AnchorType != AnchorTypeElement && in.AnchorType != AnchorTypePage {
		return errors.New("anchorType must be 'element' or 'page'")
	}
	if math.IsNaN(in.X) || math.IsInf(in.X, 0) || in.X < 0 {
		return errors.New("x must be a finite non-negative number")
	}
	if math.IsNaN(in.Y) || math.IsInf(in.Y, 0) || in.Y < 0 {
		return errors.New("y must be a finite non-negative number")
	}
	if in.AnchorWidth != nil && *in.AnchorWidth <= 0 {
		return errors.New("anchorWidth must be positive")
	}
	if in.AnchorType == AnchorTypeElement {
		if in.ElementID == nil || strings.TrimSpace(*in.ElementID) == "" {
			return errors.New("elementId is required when anchorType is 'element'")
		}
		if in.OffsetX == nil || math.IsNaN(*in.OffsetX) || math.IsInf(*in.OffsetX, 0) || *in.OffsetX < 0 || *in.OffsetX > 1 {
			return errors.New("offsetX must be between 0 and 1")
		}
		if in.OffsetY == nil || math.IsNaN(*in.OffsetY) || math.IsInf(*in.OffsetY, 0) || *in.OffsetY < 0 || *in.OffsetY > 1 {
			return errors.New("offsetY must be between 0 and 1")
		}
	}
	return nil
}
