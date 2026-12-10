package models

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type CollectionKind string

const (
	CollectionKindCollection CollectionKind = "collection"
	CollectionKindSingleton  CollectionKind = "singleton"
)

type ContentStatus string

const (
	ContentStatusDraft     ContentStatus = "draft"
	ContentStatusPublished ContentStatus = "published"
	ContentStatusArchived  ContentStatus = "archived"
)

type AccessMode string

const (
	AccessModeNone          AccessMode = "none"
	AccessModePublic        AccessMode = "public"
	AccessModeAuthenticated AccessMode = "authenticated"
	AccessModeOwner         AccessMode = "owner"
	AccessModeRoles         AccessMode = "roles"
)

type AccessRule struct {
	Mode  AccessMode `json:"mode"`
	Roles []string   `json:"roles,omitempty"`
}

type ContentAccessPolicy struct {
	Read   AccessRule `json:"read"`
	Create AccessRule `json:"create"`
	Update AccessRule `json:"update"`
	Delete AccessRule `json:"delete"`
}

func (p ContentAccessPolicy) Value() (driver.Value, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (p *ContentAccessPolicy) Scan(value any) error {
	if value == nil {
		*p = ContentAccessPolicy{}
		return nil
	}
	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into ContentAccessPolicy", value)
	}
	if len(bytes) == 0 {
		*p = ContentAccessPolicy{}
		return nil
	}
	return json.Unmarshal(bytes, p)
}

type FieldConfig struct {
	Options            []string `json:"options,omitempty"`
	TargetCollectionID string   `json:"targetCollectionId,omitempty"`
	Multiple           bool     `json:"multiple,omitempty"`
	Min                *float64 `json:"min,omitempty"`
	Max                *float64 `json:"max,omitempty"`
	DefaultValue       any      `json:"defaultValue,omitempty"`
	Unique             bool     `json:"unique,omitempty"`
	Placeholder        string   `json:"placeholder,omitempty"`
	HelpText           string   `json:"helpText,omitempty"`
}

func (c FieldConfig) Value() (driver.Value, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (c *FieldConfig) Scan(value any) error {
	if value == nil {
		*c = FieldConfig{}
		return nil
	}
	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into FieldConfig", value)
	}
	if len(bytes) == 0 {
		*c = FieldConfig{}
		return nil
	}
	return json.Unmarshal(bytes, c)
}

type JSONMap map[string]any

func (m JSONMap) Value() (driver.Value, error) {
	if m == nil {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (m *JSONMap) Scan(value any) error {
	if value == nil {
		*m = JSONMap{}
		return nil
	}
	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into JSONMap", value)
	}
	if len(bytes) == 0 {
		*m = JSONMap{}
		return nil
	}
	out := JSONMap{}
	if err := json.Unmarshal(bytes, &out); err != nil {
		return err
	}
	*m = out
	return nil
}

type ContentRelation struct {
	Id            string    `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	SourceItemId  string    `gorm:"column:SourceItemId;type:varchar(255);not null;index" json:"sourceItemId"`
	SourceFieldId string    `gorm:"column:SourceFieldId;type:varchar(255);not null;index" json:"sourceFieldId"`
	TargetItemId  string    `gorm:"column:TargetItemId;type:varchar(255);not null;index" json:"targetItemId"`
	Position      int       `gorm:"column:Position;not null;default:0" json:"position"`
	CreatedAt     time.Time `gorm:"column:CreatedAt" json:"createdAt"`
}

func (ContentRelation) TableName() string {
	return `public."ContentRelation"`
}

// EffectiveAccessPolicy returns the explicit AccessPolicy if configured, or
// derives it deterministically from legacy ContentType flags.
func (ct *ContentType) EffectiveAccessPolicy() ContentAccessPolicy {
	if ct == nil {
		return ContentAccessPolicy{
			Read:   AccessRule{Mode: AccessModeNone},
			Create: AccessRule{Mode: AccessModeNone},
			Update: AccessRule{Mode: AccessModeNone},
			Delete: AccessRule{Mode: AccessModeNone},
		}
	}
	if ct.AccessPolicy != nil && ct.AccessPolicy.Read.Mode != "" {
		return *ct.AccessPolicy
	}
	readRule := AccessRule{Mode: AccessModeNone}
	switch {
	case ct.PublicRead:
		readRule.Mode = AccessModePublic
	case ct.AuthRead && ct.OwnerScoped:
		readRule.Mode = AccessModeOwner
	case ct.AuthRead && len(ct.AllowedReadRoles) > 0:
		readRule.Mode = AccessModeRoles
		readRule.Roles = ct.AllowedReadRoles
	case ct.AuthRead:
		readRule.Mode = AccessModeAuthenticated
	}

	createRule := AccessRule{Mode: AccessModeNone}
	switch {
	case ct.PublicCreate:
		createRule.Mode = AccessModePublic
	case ct.AuthCreate && len(ct.AllowedCreateRoles) > 0:
		createRule.Mode = AccessModeRoles
		createRule.Roles = ct.AllowedCreateRoles
	case ct.AuthCreate:
		createRule.Mode = AccessModeAuthenticated
	}

	ownerRule := AccessRule{Mode: AccessModeNone}
	if ct.OwnerScoped {
		ownerRule.Mode = AccessModeOwner
	}

	return ContentAccessPolicy{
		Read:   readRule,
		Create: createRule,
		Update: ownerRule,
		Delete: ownerRule,
	}
}

// SyncLegacyFlagsFromPolicy keeps legacy boolean/role columns synchronized with AccessPolicy.
func (ct *ContentType) SyncLegacyFlagsFromPolicy() {
	if ct == nil || ct.AccessPolicy == nil {
		return
	}
	p := *ct.AccessPolicy
	ct.PublicRead = p.Read.Mode == AccessModePublic
	ct.AuthRead = p.Read.Mode == AccessModeAuthenticated || p.Read.Mode == AccessModeOwner || p.Read.Mode == AccessModeRoles
	ct.AllowedReadRoles = nil
	if p.Read.Mode == AccessModeRoles {
		ct.AllowedReadRoles = StringSlice(p.Read.Roles)
	}

	ct.PublicCreate = p.Create.Mode == AccessModePublic
	ct.AuthCreate = p.Create.Mode == AccessModeAuthenticated || p.Create.Mode == AccessModeOwner || p.Create.Mode == AccessModeRoles
	ct.AllowedCreateRoles = nil
	if p.Create.Mode == AccessModeRoles {
		ct.AllowedCreateRoles = StringSlice(p.Create.Roles)
	}

	ct.OwnerScoped = p.Read.Mode == AccessModeOwner || p.Update.Mode == AccessModeOwner || p.Delete.Mode == AccessModeOwner
}

func NormalizeCollectionKind(kind string) (CollectionKind, error) {
	switch CollectionKind(kind) {
	case "", CollectionKindCollection:
		return CollectionKindCollection, nil
	case CollectionKindSingleton:
		return CollectionKindSingleton, nil
	default:
		return "", errors.New("kind must be 'collection' or 'singleton'")
	}
}

func NormalizeContentStatus(status string, published bool) (ContentStatus, bool, error) {
	switch ContentStatus(status) {
	case "":
		if published {
			return ContentStatusPublished, true, nil
		}
		return ContentStatusDraft, false, nil
	case ContentStatusDraft:
		return ContentStatusDraft, false, nil
	case ContentStatusPublished:
		return ContentStatusPublished, true, nil
	case ContentStatusArchived:
		return ContentStatusArchived, false, nil
	default:
		return "", false, errors.New("status must be 'draft', 'published', or 'archived'")
	}
}
