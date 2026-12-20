package models

// CollectionSchemaField is one field of a collection as preview and sites see it.
type CollectionSchemaField struct {
	Name     string       `json:"name"`
	Slug     string       `json:"slug,omitempty"`
	Type     string       `json:"type"`
	Required bool         `json:"required"`
	Position int          `json:"position,omitempty"`
	Config   *FieldConfig `json:"config,omitempty"`
}

// CollectionSchema names a collection and lists its fields, so sites can type item values.
type CollectionSchema struct {
	ID           string                  `json:"id"`
	Slug         string                  `json:"slug"`
	Name         string                  `json:"name"`
	Kind         CollectionKind          `json:"kind,omitempty"`
	SlugField    *string                 `json:"slugField,omitempty"`
	AccessPolicy ContentAccessPolicy     `json:"accessPolicy"`
	Fields       []CollectionSchemaField `json:"fields"`
}

func isEmptyFieldConfig(c FieldConfig) bool {
	return len(c.Options) == 0 &&
		c.TargetCollectionID == "" &&
		!c.Multiple &&
		c.Min == nil &&
		c.Max == nil &&
		c.DefaultValue == nil &&
		!c.Unique &&
		c.Placeholder == "" &&
		c.HelpText == ""
}

// CollectionSchemaOf describes a collection's fields in their stored order.
func CollectionSchemaOf(ct *ContentType) CollectionSchema {
	fields := make([]CollectionSchemaField, 0, len(ct.Fields))
	for _, f := range ct.Fields {
		var cfg *FieldConfig
		if !isEmptyFieldConfig(f.Config) {
			c := f.Config
			cfg = &c
		}
		fields = append(fields, CollectionSchemaField{
			Name:     f.Name,
			Slug:     f.Slug,
			Type:     f.Type,
			Required: f.Required,
			Position: f.Position,
			Config:   cfg,
		})
	}
	return CollectionSchema{
		ID:           ct.Id,
		Slug:         ct.Slug,
		Name:         ct.Name,
		Kind:         ct.Kind,
		SlugField:    ct.SlugField,
		AccessPolicy: ct.EffectiveAccessPolicy(),
		Fields:       fields,
	}
}
