-- +goose Up
ALTER TABLE public."Page"
  ADD COLUMN IF NOT EXISTS "CodePreamble" jsonb;

-- +goose Down
ALTER TABLE public."Page"
  DROP COLUMN IF EXISTS "CodePreamble";
