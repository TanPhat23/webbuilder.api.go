-- +goose Up
ALTER TABLE public."Page"
    ADD COLUMN IF NOT EXISTS "AllowedRoles" jsonb NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE public."ContentType"
    ADD COLUMN IF NOT EXISTS "AuthRead" boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS "AuthCreate" boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS "OwnerScoped" boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS "AllowedReadRoles" jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS "AllowedCreateRoles" jsonb NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE public."ContentItem"
    ADD COLUMN IF NOT EXISTS "SiteUserId" varchar(255);

CREATE INDEX IF NOT EXISTS "idx_content_item_type_site_user"
    ON public."ContentItem" ("ContentTypeId", "SiteUserId");

-- +goose Down
DROP INDEX IF EXISTS public."idx_content_item_type_site_user";

ALTER TABLE public."ContentItem"
    DROP COLUMN IF EXISTS "SiteUserId";

ALTER TABLE public."ContentType"
    DROP COLUMN IF EXISTS "AllowedCreateRoles",
    DROP COLUMN IF EXISTS "AllowedReadRoles",
    DROP COLUMN IF EXISTS "OwnerScoped",
    DROP COLUMN IF EXISTS "AuthCreate",
    DROP COLUMN IF EXISTS "AuthRead";

ALTER TABLE public."Page"
    DROP COLUMN IF EXISTS "AllowedRoles";
