package database

import (
	"testing"

	"gorm.io/driver/postgres"
)

// The API runs against a transaction-mode pooler (Neon's -pooler host, which
// is PgBouncer). pgx's default extended protocol creates named prepared
// statements there, which fail intermittently with "prepared statement name
// is already in use" (SQLSTATE 08P01). Simple protocol avoids them.
func TestNewDialectorUsesSimpleProtocolForPoolers(t *testing.T) {
	d, ok := newDialector("postgres://user:pass@host-pooler.example.com/db").(*postgres.Dialector)
	if !ok {
		t.Fatalf("newDialector should return a *postgres.Dialector")
	}
	if !d.Config.PreferSimpleProtocol {
		t.Fatalf("PreferSimpleProtocol must be set so pooled connections never hold named prepared statements")
	}
}

func TestResolvePoolLimitsDefaultsAndOverrides(t *testing.T) {
	t.Setenv("DB_MAX_OPEN_CONNS", "")
	t.Setenv("DB_MAX_IDLE_CONNS", "")
	open, idle := resolvePoolLimits()
	if open != defaultMaxOpenConns || idle != defaultMaxIdleConns {
		t.Fatalf("expected defaults (%d, %d), got (%d, %d)", defaultMaxOpenConns, defaultMaxIdleConns, open, idle)
	}

	t.Setenv("DB_MAX_OPEN_CONNS", "15")
	t.Setenv("DB_MAX_IDLE_CONNS", "20")
	open, idle = resolvePoolLimits()
	if open != 15 || idle != 15 {
		t.Fatalf("expected idle clamped to maxOpen (15, 15), got (%d, %d)", open, idle)
	}
}
