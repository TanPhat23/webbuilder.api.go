package models

type User struct {
	Images           []Image           `gorm:"foreignKey:UserId" json:"images,omitempty"`
	Projects         []Project         `gorm:"foreignKey:OwnerId" json:"projects,omitempty"`
	Subscriptions    []Subscription    `gorm:"foreignKey:UserId" json:"subscriptions,omitempty"`
	Collaborators    []Collaborator    `gorm:"foreignKey:UserId" json:"collaborators,omitempty"`
	CustomElements   []CustomElement   `gorm:"foreignKey:UserId" json:"customElements,omitempty"`

	Id        string  `gorm:"primaryKey;column:Id;type:varchar(255)" json:"id"`
	AuthSub   *string `gorm:"column:AuthSub;type:varchar(255)" json:"-"`
	Email     string  `gorm:"column:Email;type:varchar(255);not null" json:"email"`
	FirstName *string `gorm:"column:FirstName;type:varchar(255)" json:"firstName,omitempty"`
	LastName  *string `gorm:"column:LastName;type:varchar(255)" json:"lastName,omitempty"`
	Username  *string `gorm:"column:Username;type:varchar(64)" json:"username,omitempty"`
	Bio       *string `gorm:"column:Bio;type:text" json:"bio,omitempty"`
	Address   *string `gorm:"column:Address;type:text" json:"address,omitempty"`
	ImageUrl  *string `gorm:"column:ImageUrl;type:text" json:"imageUrl,omitempty"`

	BaseAuditFields
}

func (User) TableName() string {
	return `public."User"`
}