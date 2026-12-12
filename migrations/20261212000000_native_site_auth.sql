-- +goose Up
CREATE TABLE IF NOT EXISTS "SiteUser" (
    "Id" VARCHAR(255) PRIMARY KEY,
    "ProjectId" VARCHAR(255) NOT NULL REFERENCES "Project"("Id") ON DELETE CASCADE,
    "Email" VARCHAR(320) NOT NULL,
    "Name" VARCHAR(160) NOT NULL DEFAULT '',
    "PasswordHash" VARCHAR(255) NOT NULL,
    "Roles" JSONB NOT NULL DEFAULT '["customer"]'::jsonb,
    "CreatedAt" TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    "UpdatedAt" TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS "idx_site_user_project_email"
    ON "SiteUser" ("ProjectId", LOWER("Email"));

CREATE INDEX IF NOT EXISTS "idx_site_user_project_created"
    ON "SiteUser" ("ProjectId", "CreatedAt" DESC);

-- +goose Down
DROP INDEX IF EXISTS "idx_site_user_project_created";
DROP INDEX IF EXISTS "idx_site_user_project_email";
DROP TABLE IF EXISTS "SiteUser";
