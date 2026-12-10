package services

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	"my-go-app/internal/models"
)

// FieldValidationErrors maps field name -> human-readable error message.
type FieldValidationErrors map[string]string

func (e FieldValidationErrors) Error() string {
	if len(e) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e))
	for k, v := range e {
		parts = append(parts, fmt.Sprintf("%s: %s", k, v))
	}
	return "validation failed: " + strings.Join(parts, "; ")
}

// ValidateAndCoerceItemData validates and normalizes a CMS item's Data map against the
// collection's ContentField schema, applying defaults and coercing compatible types.
func ValidateAndCoerceItemData(
	fields []models.ContentField,
	input map[string]any,
	partial bool,
) (models.JSONMap, FieldValidationErrors) {
	out := models.JSONMap{}
	for k, v := range input {
		out[k] = v
	}
	errs := FieldValidationErrors{}

	for _, field := range fields {
		raw, present := lookupFieldValue(input, field)
		if !present || isEmptyValue(raw) {
			if !partial && field.Config.DefaultValue != nil {
				out[field.Name] = field.Config.DefaultValue
				continue
			}
			if field.Required && !partial {
				errs[field.Name] = "is required"
			}
			continue
		}

		coerced, errMsg := coerceAndValidateField(field, raw)
		if errMsg != "" {
			errs[field.Name] = errMsg
			continue
		}
		out[field.Name] = coerced
	}

	if len(errs) > 0 {
		return out, errs
	}
	return out, nil
}

func lookupFieldValue(input map[string]any, field models.ContentField) (any, bool) {
	if input == nil {
		return nil, false
	}
	if v, ok := input[field.Name]; ok {
		return v, true
	}
	if field.Slug != "" {
		if v, ok := input[field.Slug]; ok {
			return v, true
		}
	}
	return nil, false
}

func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s) == ""
	case []any:
		return len(s) == 0
	case []string:
		return len(s) == 0
	}
	return false
}

func coerceAndValidateField(field models.ContentField, raw any) (any, string) {
	switch strings.ToLower(strings.TrimSpace(field.Type)) {
	case "number":
		var n float64
		switch v := raw.(type) {
		case float64:
			n = v
		case int:
			n = float64(v)
		case int64:
			n = float64(v)
		case json.Number:
			f, err := v.Float64()
			if err != nil {
				return nil, "must be a number"
			}
			n = f
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, "must be a number"
			}
			n = f
		default:
			return nil, "must be a number"
		}
		if field.Config.Min != nil && n < *field.Config.Min {
			return nil, fmt.Sprintf("must be at least %g", *field.Config.Min)
		}
		if field.Config.Max != nil && n > *field.Config.Max {
			return nil, fmt.Sprintf("must be at most %g", *field.Config.Max)
		}
		return n, ""

	case "boolean":
		switch v := raw.(type) {
		case bool:
			return v, ""
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "1", "yes":
				return true, ""
			case "false", "0", "no":
				return false, ""
			default:
				return nil, "must be true or false"
			}
		default:
			return nil, "must be true or false"
		}

	case "email":
		s := strings.TrimSpace(fmt.Sprint(raw))
		if _, err := mail.ParseAddress(s); err != nil {
			return nil, "must be a valid email address"
		}
		return s, ""

	case "url", "image":
		s := strings.TrimSpace(fmt.Sprint(raw))
		if s == "" {
			return "", ""
		}
		if !strings.HasPrefix(s, "/") {
			parsed, err := url.ParseRequestURI(s)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return nil, "must be a valid http(s) URL or relative path"
			}
		}
		return s, ""

	case "select":
		s := strings.TrimSpace(fmt.Sprint(raw))
		if len(field.Config.Options) > 0 && !containsString(field.Config.Options, s) {
			return nil, fmt.Sprintf("must be one of: %s", strings.Join(field.Config.Options, ", "))
		}
		return s, ""

	case "multiselect", "gallery":
		items := toStringSlice(raw)
		if field.Type == "multiselect" && len(field.Config.Options) > 0 {
			for _, item := range items {
				if !containsString(field.Config.Options, item) {
					return nil, fmt.Sprintf("invalid option %q", item)
				}
			}
		}
		return items, ""

	case "relation":
		if field.Config.Multiple {
			return toStringSlice(raw), ""
		}
		return strings.TrimSpace(fmt.Sprint(raw)), ""

	case "json":
		if s, ok := raw.(string); ok {
			var parsed any
			if err := json.Unmarshal([]byte(s), &parsed); err != nil {
				return nil, "must be valid JSON"
			}
			return parsed, ""
		}
		return raw, ""

	default:
		return fmt.Sprint(raw), ""
	}
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func toStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			s := strings.TrimSpace(p)
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return []string{strings.TrimSpace(fmt.Sprint(raw))}
	}
}
