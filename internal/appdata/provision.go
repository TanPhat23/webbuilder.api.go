package appdata

import (
	"context"
	"database/sql"
	"fmt"
)

// Provision creates the schema and role for an app, or does nothing if they already exist.
//
// It must run as a role that can create roles and schemas (the migrator, not the pooled API
// login). loginRole is the pooled API login that will switch into the app role per request.
// It needs PostgreSQL 16 or later for GRANT ... WITH INHERIT FALSE, SET TRUE.
//
// The app role gets USAGE on its schema and DML on the tables in it, and nothing else. It never
// gets CREATE: tables are created by the migrator, so the app role does not own them and
// row-level security applies to it without FORCE.
func Provision(ctx context.Context, db *sql.DB, projectID, loginRole string) error {
	statements, err := provisionStatements(SchemaName(projectID), loginRole)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("appdata: begin provision: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialise concurrent provisioning of the same app: CREATE ROLE has no safe IF NOT EXISTS.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, SchemaName(projectID)); err != nil {
		return fmt.Errorf("appdata: lock: %w", err)
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("appdata: provision %q: %w", stmt, err)
		}
	}
	return tx.Commit()
}

func provisionStatements(name, loginRole string) ([]string, error) {
	ident, err := quoteGenerated(name)
	if err != nil {
		return nil, err
	}
	login, err := quoteLogin(loginRole)
	if err != nil {
		return nil, err
	}
	return []string{
		`CREATE SCHEMA IF NOT EXISTS ` + ident,
		fmt.Sprintf(`DO $$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '%s') THEN
    CREATE ROLE %s NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
END $$`, name, ident),
		fmt.Sprintf(`GRANT %s TO %s WITH INHERIT FALSE, SET TRUE`, ident, login),
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, ident, ident),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s`, ident, ident),
		fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s GRANT USAGE, SELECT ON SEQUENCES TO %s`, ident, ident),
	}, nil
}

// quoteLogin quotes the configured login role name. It is operator configuration, not user
// input, but it is still restricted to a simple identifier.
func quoteLogin(name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", fmt.Errorf("%w: login role %q", ErrInvalidName, name)
	}
	return `"` + name + `"`, nil
}
