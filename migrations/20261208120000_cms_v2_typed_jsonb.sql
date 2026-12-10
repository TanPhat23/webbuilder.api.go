-- +goose Up
-- CMS v2: typed JSONB item data, field config & ordering, 4-op access policy, and relations

ALTER TABLE public."ContentType"
    ADD COLUMN IF NOT EXISTS "Kind" varchar(32) NOT NULL DEFAULT 'collection',
    ADD COLUMN IF NOT EXISTS "SlugField" varchar(255),
    ADD COLUMN IF NOT EXISTS "AccessPolicy" jsonb;

-- Backfill AccessPolicy from legacy boolean/role flags when NULL
UPDATE public."ContentType"
SET "AccessPolicy" = jsonb_build_object(
    'read', CASE
        WHEN "PublicRead" THEN jsonb_build_object('mode', 'public')
        WHEN "AuthRead" AND "OwnerScoped" THEN jsonb_build_object('mode', 'owner')
        WHEN "AuthRead" AND jsonb_array_length(COALESCE("AllowedReadRoles", '[]'::jsonb)) > 0 THEN jsonb_build_object('mode', 'roles', 'roles', "AllowedReadRoles")
        WHEN "AuthRead" THEN jsonb_build_object('mode', 'authenticated')
        ELSE jsonb_build_object('mode', 'none')
    END,
    'create', CASE
        WHEN "PublicCreate" THEN jsonb_build_object('mode', 'public')
        WHEN "AuthCreate" AND jsonb_array_length(COALESCE("AllowedCreateRoles", '[]'::jsonb)) > 0 THEN jsonb_build_object('mode', 'roles', 'roles', "AllowedCreateRoles")
        WHEN "AuthCreate" THEN jsonb_build_object('mode', 'authenticated')
        ELSE jsonb_build_object('mode', 'none')
    END,
    'update', CASE
        WHEN "OwnerScoped" THEN jsonb_build_object('mode', 'owner')
        ELSE jsonb_build_object('mode', 'none')
    END,
    'delete', CASE
        WHEN "OwnerScoped" THEN jsonb_build_object('mode', 'owner')
        ELSE jsonb_build_object('mode', 'none')
    END
)
WHERE "AccessPolicy" IS NULL;

ALTER TABLE public."ContentField"
    ADD COLUMN IF NOT EXISTS "Slug" varchar(255),
    ADD COLUMN IF NOT EXISTS "Position" integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS "Config" jsonb NOT NULL DEFAULT '{}'::jsonb;

-- Backfill ContentField.Slug and deterministic Position per ContentType
WITH numbered AS (
    SELECT "Id",
           ROW_NUMBER() OVER (PARTITION BY "ContentTypeId" ORDER BY "Name" ASC) - 1 AS rn,
           TRIM(BOTH '-' FROM REGEXP_REPLACE(LOWER(TRIM("Name")), '[^a-z0-9]+', '-', 'g')) AS computed_slug
    FROM public."ContentField"
)
UPDATE public."ContentField" cf
SET "Position" = numbered.rn,
    "Slug" = COALESCE(NULLIF(cf."Slug", ''), NULLIF(numbered.computed_slug, ''), 'field-' || numbered.rn)
FROM numbered
WHERE cf."Id" = numbered."Id"
  AND (cf."Slug" IS NULL OR cf."Slug" = '');

ALTER TABLE public."ContentItem"
    ADD COLUMN IF NOT EXISTS "Data" jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS "Status" varchar(32) NOT NULL DEFAULT 'draft',
    ADD COLUMN IF NOT EXISTS "PublishedAt" timestamptz;

UPDATE public."ContentItem"
SET "Status" = CASE WHEN "Published" THEN 'published' ELSE 'draft' END,
    "PublishedAt" = CASE WHEN "Published" THEN COALESCE("PublishedAt", "UpdatedAt", "CreatedAt") ELSE NULL END
WHERE "Status" = 'draft' AND "Published" = true;

-- Backfill ContentItem.Data JSONB from ContentFieldValue EAV rows (only where Data is empty)
WITH agg AS (
    SELECT cfv."ContentItemId",
           jsonb_object_agg(
               cf."Name",
               CASE
                   WHEN cfv."Value" IS NULL THEN 'null'::jsonb
                   WHEN cf."Type" = 'boolean' AND LOWER(cfv."Value") IN ('true', 'false') THEN to_jsonb(LOWER(cfv."Value") = 'true')
                   WHEN cf."Type" = 'number' AND cfv."Value" ~ '^-?[0-9]+(\.[0-9]+)?$' THEN to_jsonb(cfv."Value"::double precision)
                   ELSE to_jsonb(cfv."Value")
               END
           ) AS data_obj
    FROM public."ContentFieldValue" cfv
    JOIN public."ContentField" cf ON cf."Id" = cfv."FieldId"
    GROUP BY cfv."ContentItemId"
)
UPDATE public."ContentItem" ci
SET "Data" = agg.data_obj
FROM agg
WHERE ci."Id" = agg."ContentItemId"
  AND ci."Data" = '{}'::jsonb;

CREATE INDEX IF NOT EXISTS "idx_content_item_data_gin"
    ON public."ContentItem" USING GIN ("Data");

CREATE INDEX IF NOT EXISTS "idx_content_item_type_status"
    ON public."ContentItem" ("ContentTypeId", "Status");

CREATE TABLE IF NOT EXISTS public."ContentRelation" (
    "Id" varchar(255) PRIMARY KEY,
    "SourceItemId" varchar(255) NOT NULL REFERENCES public."ContentItem"("Id") ON DELETE CASCADE,
    "SourceFieldId" varchar(255) NOT NULL REFERENCES public."ContentField"("Id") ON DELETE CASCADE,
    "TargetItemId" varchar(255) NOT NULL REFERENCES public."ContentItem"("Id") ON DELETE CASCADE,
    "Position" integer NOT NULL DEFAULT 0,
    "CreatedAt" timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS "idx_content_relation_source"
    ON public."ContentRelation" ("SourceItemId", "SourceFieldId");

CREATE INDEX IF NOT EXISTS "idx_content_relation_target"
    ON public."ContentRelation" ("TargetItemId");

-- +goose Down
DROP TABLE IF EXISTS public."ContentRelation";
DROP INDEX IF EXISTS public."idx_content_item_type_status";
DROP INDEX IF EXISTS public."idx_content_item_data_gin";

ALTER TABLE public."ContentItem"
    DROP COLUMN IF EXISTS "PublishedAt",
    DROP COLUMN IF EXISTS "Status",
    DROP COLUMN IF EXISTS "Data";

ALTER TABLE public."ContentField"
    DROP COLUMN IF EXISTS "Config",
    DROP COLUMN IF EXISTS "Position",
    DROP COLUMN IF EXISTS "Slug";

ALTER TABLE public."ContentType"
    DROP COLUMN IF EXISTS "AccessPolicy",
    DROP COLUMN IF EXISTS "SlugField",
    DROP COLUMN IF EXISTS "Kind";
