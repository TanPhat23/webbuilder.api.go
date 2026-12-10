package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"my-go-app/migrations"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const migrationAdvisoryLockID int64 = 88420123

func resolveMigrationDSN(unpooled, pooled string) string {
	if trimmed := strings.TrimSpace(unpooled); trimmed != "" {
		return trimmed
	}
	trimmed := strings.TrimSpace(pooled)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "-pooler", "")
	trimmed = strings.ReplaceAll(trimmed, "pgbouncer.railway.internal", "postgres.railway.internal")
	return trimmed
}

func baselineLegacyPrismaIfNeeded(ctx context.Context, db *sql.DB) error {
	var hasGoose bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('public.goose_db_version') IS NOT NULL`).Scan(&hasGoose); err != nil {
		return fmt.Errorf("check goose_db_version: %w", err)
	}
	if hasGoose {
		return nil
	}

	var hasPrisma bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('public._prisma_migrations') IS NOT NULL`).Scan(&hasPrisma); err != nil {
		return fmt.Errorf("check _prisma_migrations: %w", err)
	}
	if !hasPrisma {
		return nil
	}

	var finished bool
	err := db.QueryRowContext(ctx,
		`SELECT finished_at IS NOT NULL AND rolled_back_at IS NULL
		   FROM "_prisma_migrations" WHERE migration_name = $1
		   ORDER BY started_at DESC LIMIT 1`,
		migrations.PrismaHandoverMigration,
	).Scan(&finished)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !finished) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read _prisma_migrations: %w", err)
	}

	current, err := goose.EnsureDBVersionContext(ctx, db)
	if err != nil {
		return fmt.Errorf("ensure goose version table: %w", err)
	}
	if current < migrations.BaselineVersion {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, true)`,
			migrations.BaselineVersion,
		); err != nil {
			return fmt.Errorf("record baseline version: %w", err)
		}
		log.Printf("baselined existing Prisma database at goose version %d", migrations.BaselineVersion)
	}
	return nil
}

// MigrateUp applies pending embedded SQL migrations under a PostgreSQL session advisory lock
// so multi-replica rollouts never race when running schema upgrades concurrently.
func MigrateUp(ctx context.Context) error {
	dsn := resolveMigrationDSN(os.Getenv("DATABASE_UNPOOLED_URL"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return nil
	}

	mctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}
	defer db.Close()

	lockConn, err := db.Conn(mctx)
	if err != nil {
		return fmt.Errorf("acquire migration lock connection: %w", err)
	}
	defer lockConn.Close()

	if _, err := lockConn.ExecContext(mctx, `SELECT pg_advisory_lock($1)`, migrationAdvisoryLockID); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockID)
	}()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}

	if err := baselineLegacyPrismaIfNeeded(mctx, db); err != nil {
		return err
	}

	if err := goose.UpContext(mctx, db, "."); err != nil {
		return fmt.Errorf("apply goose migrations: %w", err)
	}
	return nil
}
