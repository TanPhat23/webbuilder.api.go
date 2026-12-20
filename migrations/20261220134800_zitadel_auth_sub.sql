-- +goose Up
ALTER TABLE public."User"
    ADD COLUMN IF NOT EXISTS "AuthSub" VARCHAR(255) NULL,
    ADD COLUMN IF NOT EXISTS "Username" VARCHAR(64) NULL,
    ADD COLUMN IF NOT EXISTS "Bio" TEXT NULL,
    ADD COLUMN IF NOT EXISTS "Address" TEXT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS "User_AuthSub_key"
    ON public."User" ("AuthSub")
    WHERE "AuthSub" IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS "User_Username_lower_key"
    ON public."User" (LOWER("Username"))
    WHERE "Username" IS NOT NULL AND "Username" <> '';

-- +goose Down
DROP INDEX IF EXISTS "User_Username_lower_key";
DROP INDEX IF EXISTS "User_AuthSub_key";
ALTER TABLE public."User"
    DROP COLUMN IF EXISTS "Address",
    DROP COLUMN IF EXISTS "Bio",
    DROP COLUMN IF EXISTS "Username",
    DROP COLUMN IF EXISTS "AuthSub";
