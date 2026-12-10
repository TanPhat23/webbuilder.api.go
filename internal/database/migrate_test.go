package database

import "testing"

func TestResolveMigrationDSN(t *testing.T) {
	t.Run("prefers DATABASE_UNPOOLED_URL", func(t *testing.T) {
		got := resolveMigrationDSN(
			"postgresql://u:p@postgres.railway.internal:5432/railway",
			"postgresql://u:p@pgbouncer.railway.internal:5432/railway",
		)
		want := "postgresql://u:p@postgres.railway.internal:5432/railway"
		if got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	})

	t.Run("rewrites pgbouncer and neon pooler hosts", func(t *testing.T) {
		got := resolveMigrationDSN(
			"",
			"postgresql://u:p@pgbouncer.railway.internal:5432/railway",
		)
		want := "postgresql://u:p@postgres.railway.internal:5432/railway"
		if got != want {
			t.Fatalf("got %q want %q", got, want)
		}

		neon := resolveMigrationDSN(
			"",
			"postgresql://u:p@ep-cool-pooler.us-east-1.aws.neon.tech/neondb",
		)
		if neon != "postgresql://u:p@ep-cool.us-east-1.aws.neon.tech/neondb" {
			t.Fatalf("unexpected neon direct dsn: %q", neon)
		}
	})

	t.Run("returns empty when unset", func(t *testing.T) {
		if got := resolveMigrationDSN("", ""); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})
}
