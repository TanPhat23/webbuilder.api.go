-- +goose Up
CREATE TABLE IF NOT EXISTS "PublishSnapshot" (
    "Id" VARCHAR(255) PRIMARY KEY,
    "ProjectId" VARCHAR(255) NOT NULL REFERENCES "Project"("Id") ON DELETE CASCADE,
    "Version" INTEGER NOT NULL,
    "Note" TEXT NOT NULL DEFAULT '',
    "PublishedBy" VARCHAR(255) NOT NULL DEFAULT '',
    "Pages" JSONB NOT NULL DEFAULT '[]'::jsonb,
    "Elements" JSONB NOT NULL DEFAULT '[]'::jsonb,
    "Styles" JSONB,
    "Header" JSONB,
    "Logic" JSONB,
    "CreatedAt" TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS "idx_publish_snapshot_project_version"
    ON "PublishSnapshot" ("ProjectId", "Version" DESC);

ALTER TABLE "Project" ADD COLUMN IF NOT EXISTS "ActiveSnapshotId" VARCHAR(255);
ALTER TABLE "Project" ADD COLUMN IF NOT EXISTS "PublishedAt" TIMESTAMPTZ;
ALTER TABLE "Project" ADD COLUMN IF NOT EXISTS "CustomDomain" VARCHAR(255);
ALTER TABLE "Project" ADD COLUMN IF NOT EXISTS "CustomDomainVerified" BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE "Project" ADD COLUMN IF NOT EXISTS "CustomDomainToken" VARCHAR(255);

CREATE UNIQUE INDEX IF NOT EXISTS "idx_project_custom_domain_unique"
    ON "Project" (LOWER("CustomDomain"))
    WHERE "CustomDomain" IS NOT NULL AND "CustomDomain" <> '';

-- +goose Down
DROP INDEX IF EXISTS "idx_project_custom_domain_unique";
ALTER TABLE "Project" DROP COLUMN IF EXISTS "CustomDomainToken";
ALTER TABLE "Project" DROP COLUMN IF EXISTS "CustomDomainVerified";
ALTER TABLE "Project" DROP COLUMN IF EXISTS "CustomDomain";
ALTER TABLE "Project" DROP COLUMN IF EXISTS "PublishedAt";
ALTER TABLE "Project" DROP COLUMN IF EXISTS "ActiveSnapshotId";
DROP TABLE IF EXISTS "PublishSnapshot";
