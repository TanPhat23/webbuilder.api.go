package utils

import "my-go-app/internal/models"

func flattenContentItemBase(ci *models.ContentItem) map[string]any {
	result := map[string]any{
		"id":            ci.Id,
		"title":         ci.Title,
		"slug":          ci.Slug,
		"published":     ci.Published,
		"createdAt":     ci.CreatedAt,
		"updatedAt":     ci.UpdatedAt,
		"contentTypeId": ci.ContentTypeId,
	}
	for _, fv := range ci.FieldValues {
		if fv.Field != nil && fv.Field.Name != "" {
			result[fv.Field.Name] = fv.Value
		}
	}
	return result
}

// FlattenContentItem converts a ContentItem to a flattened map for editor/preview API responses.
func FlattenContentItem(ci *models.ContentItem) map[string]any {
	result := flattenContentItemBase(ci)
	result["contentType"] = ci.ContentType
	return result
}

// FlattenPublicContentItem converts a ContentItem to a flattened map for public and webhook payloads.
// Unlike FlattenContentItem, it omits contentType and includes siteUserId when non-empty.
func FlattenPublicContentItem(ci *models.ContentItem) map[string]any {
	result := flattenContentItemBase(ci)
	if ci.SiteUserId != nil && *ci.SiteUserId != "" {
		result["siteUserId"] = *ci.SiteUserId
	}
	return result
}

// FlattenContentItems converts a slice of ContentItem to flattened maps
func FlattenContentItems(cis []models.ContentItem) []map[string]any {
	result := make([]map[string]any, len(cis))
	for i := range cis {
		result[i] = FlattenContentItem(&cis[i])
	}
	return result
}
