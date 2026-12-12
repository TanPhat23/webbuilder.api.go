-- +goose Up
ALTER TABLE "SiteUser"
    ADD COLUMN IF NOT EXISTS "TokenVersion" INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE "SiteUser"
    DROP COLUMN IF EXISTS "TokenVersion";
