-- +goose Up
ALTER TABLE "SiteUser"
    ADD COLUMN IF NOT EXISTS "EmailVerifiedAt" TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS "EmailVerificationTokenHash" VARCHAR(128) NULL,
    ADD COLUMN IF NOT EXISTS "EmailVerificationExpiresAt" TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS "idx_site_user_email_verification_token"
    ON "SiteUser" ("ProjectId", "EmailVerificationTokenHash")
    WHERE "EmailVerificationTokenHash" IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS "idx_site_user_email_verification_token";
ALTER TABLE "SiteUser"
    DROP COLUMN IF EXISTS "EmailVerificationExpiresAt",
    DROP COLUMN IF EXISTS "EmailVerificationTokenHash",
    DROP COLUMN IF EXISTS "EmailVerifiedAt";
