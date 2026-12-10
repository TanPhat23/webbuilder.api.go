package services

import (
	"testing"

	"my-go-app/internal/models"
)

func TestValidateAndCoerceItemData(t *testing.T) {
	minPrice := 0.0
	maxPrice := 10000.0
	fields := []models.ContentField{
		{Name: "Price", Type: "number", Required: true, Config: models.FieldConfig{Min: &minPrice, Max: &maxPrice}},
		{Name: "InStock", Type: "boolean", Config: models.FieldConfig{DefaultValue: true}},
		{Name: "Category", Type: "select", Required: true, Config: models.FieldConfig{Options: []string{"Phone", "Laptop"}}},
		{Name: "Tags", Type: "multiselect", Config: models.FieldConfig{Options: []string{"Hot", "New", "Sale"}}},
		{Name: "Email", Type: "email"},
		{Name: "Cover", Type: "image"},
	}

	got, errs := ValidateAndCoerceItemData(fields, map[string]any{
		"Price":    "1299.5",
		"Category": "Phone",
		"Tags":     "Hot, New",
		"Email":    "shop@example.com",
		"Cover":    "https://cdn.example.com/p.png",
	}, false)
	if len(errs) != 0 {
		t.Fatalf("unexpected validation errors: %v", errs)
	}
	if got["Price"] != 1299.5 {
		t.Fatalf("Price = %#v, want 1299.5", got["Price"])
	}
	if got["InStock"] != true {
		t.Fatalf("InStock default = %#v, want true", got["InStock"])
	}
	tags, ok := got["Tags"].([]string)
	if !ok || len(tags) != 2 || tags[0] != "Hot" || tags[1] != "New" {
		t.Fatalf("Tags = %#v, want [Hot New]", got["Tags"])
	}

	_, errs = ValidateAndCoerceItemData(fields, map[string]any{
		"Price":    "-5",
		"Category": "Tablet",
		"Email":    "not-an-email",
	}, false)
	if len(errs) != 3 {
		t.Fatalf("expected 3 validation errors, got %v", errs)
	}
}
