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
