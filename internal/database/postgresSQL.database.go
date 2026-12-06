package database

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const (
	defaultMaxOpenConns = 25
	defaultMaxIdleConns = 10
)

func resolvePoolLimits() (maxOpen, maxIdle int) {
	maxOpen = envPositiveInt("DB_MAX_OPEN_CONNS", defaultMaxOpenConns)
	maxIdle = envPositiveInt("DB_MAX_IDLE_CONNS", defaultMaxIdleConns)
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	return maxOpen, maxIdle
}

func envPositiveInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// newDialector builds the Postgres dialector for dsn. It uses the simple
// protocol because DATABASE_URL points at a transaction-mode pooler
// (PgBouncer), where pgx's named prepared statements collide across
// pooled server connections.
func newDialector(dsn string) gorm.Dialector {
	return postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
}

func Connect() (*gorm.DB, error) {
	dsn := os.Getenv("DATABASE_URL")
	db, err := gorm.Open(newDialector(dsn), &gorm.Config{
		PrepareStmt: false,
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   "",
			SingularTable: false,
			NoLowerCase:   true, // Preserve case for table and column names
		},
	})
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	maxOpen, maxIdle := resolvePoolLimits()
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxIdle)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)

	log.Println("GORM PostgreSQL database connection initialized successfully")
	return db, nil
}
