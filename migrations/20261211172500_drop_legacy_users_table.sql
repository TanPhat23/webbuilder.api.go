-- +goose Up
-- Remove leftover lowercase public.users table created by early GORM AutoMigrate
-- before User.TableName() was pinned to public."User".
DROP TABLE IF EXISTS public.users;

-- +goose Down
-- No-op: public.users was an accidental duplicate of public."User" and is unused.
SELECT 1;
