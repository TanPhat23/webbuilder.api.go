-- +goose Up
CREATE TABLE IF NOT EXISTS public."UserIntegration" (
    "Id"            VARCHAR(255) PRIMARY KEY,
    "UserId"        VARCHAR(255) NOT NULL,
    "Provider"      VARCHAR(32)  NOT NULL,
    "SecretCipher"  BYTEA        NOT NULL,
    "AccountHandle" VARCHAR(255),
    "CreatedAt"     TIMESTAMPTZ  NOT NULL DEFAULT now(),
    "UpdatedAt"     TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT "UserIntegration_UserId_Provider_key" UNIQUE ("UserId", "Provider")
);

-- +goose Down
DROP TABLE IF EXISTS public."UserIntegration";
