// Package appdata is the per-app relational data layer: one Postgres schema and one role per
// app, with every request running as that app's role. See docs/design/app-data-layer.md.
package appdata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	namePattern      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	generatedPattern = regexp.MustCompile(`^app_[0-9a-f]{20}$`)

	// ErrInvalidName is returned for a table or column name that is not a safe slug.
	ErrInvalidName = errors.New("appdata: invalid name")
)

// reserved holds PostgreSQL's reserved keywords plus the system column names. A user-chosen
// name is always quoted, but keeping these out avoids confusing errors and clashes.
var reserved = func() map[string]struct{} {
	words := strings.Fields(`all analyse analyze and any array as asc asymmetric both case cast check collate
		column constraint create current_catalog current_date current_role current_time current_timestamp
		current_user default deferrable desc distinct do else end except false fetch for foreign from grant
		group having in initially intersect into lateral leading limit localtime localtimestamp not null
		offset on only or order placing primary references returning select session_user some symmetric
		system_user table then to trailing true union unique user using variadic when where window with
		tableoid cmin cmax xmin xmax ctid`)
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}()

// ValidateName checks that name is a safe table or column name: lower-case letters, digits and
// underscores, starting with a letter, at most 41 characters, not a reserved word and not
// starting with pg_.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: %q must match %s", ErrInvalidName, name, namePattern)
	}
	if _, bad := reserved[name]; bad {
		return fmt.Errorf("%w: %q is a reserved word", ErrInvalidName, name)
	}
	if strings.HasPrefix(name, "pg_") {
		return fmt.Errorf("%w: %q must not start with pg_", ErrInvalidName, name)
	}
	return nil
}

// QuoteName validates name and returns it as a quoted SQL identifier.
func QuoteName(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	return `"` + name + `"`, nil
}

// SchemaName is the schema, and also the role, that belongs to an app. It is derived from the
// project id by hashing, so it is always a safe identifier whatever characters the id holds.
func SchemaName(projectID string) string {
	sum := sha256.Sum256([]byte(projectID))
	return "app_" + hex.EncodeToString(sum[:])[:20]
}

// quoteGenerated quotes a name produced by SchemaName and refuses anything else. Statements
// that embed a role or schema name go through this, so they cannot be given arbitrary text.
func quoteGenerated(name string) (string, error) {
	if !generatedPattern.MatchString(name) {
		return "", fmt.Errorf("%w: %q is not a generated app name", ErrInvalidName, name)
	}
	return `"` + name + `"`, nil
}
