-- +goose Up
DROP INDEX IF EXISTS public."ContentItem_Slug_key";
CREATE UNIQUE INDEX IF NOT EXISTS "idx_contentitem_contenttype_slug"
    ON public."ContentItem" ("ContentTypeId", "Slug");

-- +goose Down
DROP INDEX IF EXISTS public."idx_contentitem_contenttype_slug";
