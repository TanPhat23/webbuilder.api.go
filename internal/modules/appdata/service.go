package appdata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Runner provides isolated per-app transaction execution for higher-level modules such as commerce.
type Runner interface {
	Stored(ctx context.Context, projectID string) (Stored, error)
	WithAppTx(ctx context.Context, projectID string, sess Session, fn func(tx *gorm.DB) error) error
}

// Service is what the HTTP layer uses. Schema changes go through the admin connection, which owns
// the app database. Reads and writes of app data go through the pooled login, one app role per
// request (see WithApp).
type Service struct {
	Migrator *Migrator
	Pooled   *gorm.DB
}

// ServiceConfig says where the app database lives. Pooled may be empty to reuse Admin, which is only
// right for development: production must put a pooler and a low-privilege login in front.
type ServiceConfig struct {
	AdminURL  string
	PooledURL string
	LoginRole string // the role Pooled connects as; default api_login
}

func openGorm(dsn string, maxOpen int) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
		Logger:         logger.Discard, // statements carry visitors' data
		NamingStrategy: schema.NamingStrategy{NoLowerCase: true},
	})
	if err != nil {
		return nil, errors.New("appdata: cannot open the app database") // the error text may echo the URL
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxOpen / 2)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

// Open connects and prepares the metadata schema.
func Open(ctx context.Context, cfg ServiceConfig) (*Service, error) {
	if cfg.AdminURL == "" {
		return nil, errors.New("appdata: no admin database URL")
	}
	if cfg.LoginRole == "" {
		cfg.LoginRole = "api_login"
	}
	admin, err := openGorm(cfg.AdminURL, 5)
	if err != nil {
		return nil, err
	}
	pooled := admin
	if cfg.PooledURL != "" {
		if pooled, err = openGorm(cfg.PooledURL, 20); err != nil {
			return nil, err
		}
	}
	s := &Service{Migrator: &Migrator{DB: admin, LoginRole: cfg.LoginRole}, Pooled: pooled}
	if err := s.Migrator.EnsureMeta(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Stored returns an app's current schema and version.
func (s *Service) Stored(ctx context.Context, projectID string) (Stored, error) {
	return loadStored(quiet(ctx, s.Pooled), projectID, false)
}

// Plan previews a schema change without keeping it.
func (s *Service) Plan(ctx context.Context, projectID string, desired Schema) (Plan, error) {
	return s.Migrator.Plan(ctx, projectID, desired)
}

// Apply changes the schema.
func (s *Service) Apply(ctx context.Context, projectID string, desired Schema, opts ApplyOptions) (Result, error) {
	return s.Migrator.Apply(ctx, projectID, desired, opts)
}

// Query runs a read as the given session.
func (s *Service) Query(ctx context.Context, projectID string, sess Session, q Query) (QueryResult, error) {
	st, err := s.Stored(ctx, projectID)
	if err != nil {
		return QueryResult{}, err
	}
	var out QueryResult
	err = WithApp(ctx, s.Pooled, projectID, sess, DefaultVisitorLimits, func(tx *gorm.DB) error {
		var e error
		out, e = RunQuery(tx, SchemaName(projectID), st.Schema, q)
		return e
	})
	return out, err
}

// Insert creates a row as the given session.
func (s *Service) Insert(ctx context.Context, projectID string, sess Session, table string, values map[string]any) (Row, error) {
	st, err := s.Stored(ctx, projectID)
	if err != nil {
		return nil, err
	}
	q, err := CompileInsert(SchemaName(projectID), st.Schema, table, values, sess.UserID)
	if err != nil {
		return nil, err
	}
	rows, err := s.mutate(ctx, projectID, sess, q)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, ErrNotPermitted
	}
	return rows[0], nil
}

// Update changes the row with the given id, if the session may see and change it.
func (s *Service) Update(ctx context.Context, projectID string, sess Session, table, id string, values map[string]any) (Row, error) {
	st, err := s.Stored(ctx, projectID)
	if err != nil {
		return nil, err
	}
	q, err := CompileUpdate(SchemaName(projectID), st.Schema, table, &Filter{Column: "id", Op: OpEq, Value: id}, values)
	if err != nil {
		return nil, err
	}
	rows, err := s.mutate(ctx, projectID, sess, q)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, ErrNotFound
	}
	return rows[0], nil
}

// Delete removes the row with the given id, if the session may see and delete it.
func (s *Service) Delete(ctx context.Context, projectID string, sess Session, table, id string) error {
	st, err := s.Stored(ctx, projectID)
	if err != nil {
		return err
	}
	q, err := CompileDelete(SchemaName(projectID), st.Schema, table, &Filter{Column: "id", Op: OpEq, Value: id})
	if err != nil {
		return err
	}
	rows, err := s.mutate(ctx, projectID, sess, q)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return ErrNotFound
	}
	return nil
}

// WithAppTx executes fn inside an isolated per-app transaction using DefaultVisitorLimits
// and classifies PostgreSQL constraint/permission errors into safe domain errors.
func (s *Service) WithAppTx(ctx context.Context, projectID string, sess Session, fn func(tx *gorm.DB) error) error {
	err := WithApp(ctx, s.Pooled, projectID, sess, DefaultVisitorLimits, fn)
	return Classify(err)
}

func (s *Service) mutate(ctx context.Context, projectID string, sess Session, q SQL) ([]Row, error) {
	var rows []Row
	err := s.WithAppTx(ctx, projectID, sess, func(tx *gorm.DB) error {
		var e error
		rows, e = RunMutation(tx, q)
		return e
	})
	return rows, err
}

var (
	// ErrNotFound means no row matched, or the session may not see it. The two are deliberately
	// the same answer, so a user cannot learn that another user's row exists.
	ErrNotFound = errors.New("appdata: row not found")
	// ErrNotPermitted means row-level security refused the write.
	ErrNotPermitted = errors.New("appdata: not permitted")
	// ErrConstraint means the data broke a rule of the schema (unique, required, enum, relation).
	ErrConstraint = errors.New("appdata: the data breaks a rule of this table")
)

// Classify turns database errors from user data into errors that are safe to show. Anything else
// is returned as is for the caller to log, never to show.
func Classify(err error) error {
	if err == nil {
		return nil
	}
	switch sqlState(err) {
	case "42501":
		return ErrNotPermitted
	case "23505", "23502", "23503", "23514", "22001", "22003", "22P02":
		return fmt.Errorf("%w (%s)", ErrConstraint, constraintReason(sqlState(err)))
	}
	return err
}

func constraintReason(state string) string {
	switch state {
	case "23505":
		return "a value that must be unique already exists"
	case "23502":
		return "a required value is missing"
	case "23503":
		return "it refers to a row that does not exist, or one that is still in use"
	case "23514":
		return "a value is not allowed"
	case "22001":
		return "a value is too long"
	case "22003":
		return "a number is out of range"
	}
	return "a value has the wrong format"
}
