package payments

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const metaSchema = "appmeta"

// Store persists encrypted payment configurations, order-code mappings, and idempotent
// webhook ledger records in the admin-only appmeta schema.
type Store struct {
	db      *gorm.DB
	mu      sync.Mutex
	ensured bool
}

// NewStore constructs a Store backed by the admin *gorm.DB connection.
func NewStore(adminDB *gorm.DB) *Store {
	return &Store{db: adminDB}
}

func (s *Store) quiet(ctx context.Context) *gorm.DB {
	return s.db.WithContext(ctx).Session(&gorm.Session{Logger: s.db.Logger.LogMode(logger.Silent)})
}

// EnsureTables creates appmeta.payment_configs, appmeta.order_codes, and appmeta.payment_events
// if they do not exist. It is idempotent and admin-only (never granted to api_login).
func (s *Store) EnsureTables(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("payments: admin database is not configured")
	}
	err := s.quiet(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('payments:ensure-tables'))`).Error; err != nil {
			return err
		}
		for _, stmt := range []string{
			`CREATE SCHEMA IF NOT EXISTS ` + metaSchema,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.payment_configs (
				project_id text NOT NULL,
				provider   text NOT NULL,
				sealed     bytea NOT NULL,
				hint       text NOT NULL DEFAULT '',
				updated_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, provider))`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.order_codes (
				project_id text NOT NULL,
				order_code bigint NOT NULL,
				order_id   text NOT NULL,
				amount     bigint NOT NULL,
				provider   text NOT NULL,
				created_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, order_code))`,
			`CREATE TABLE IF NOT EXISTS ` + metaSchema + `.payment_events (
				project_id  text NOT NULL,
				provider    text NOT NULL,
				event_key   text NOT NULL,
				order_id    text NOT NULL,
				amount      bigint NOT NULL,
				status      text NOT NULL,
				received_at timestamptz NOT NULL DEFAULT now(),
				PRIMARY KEY (project_id, provider, event_key))`,
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("payments: ensure tables: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ensured = true
	s.mu.Unlock()
	return nil
}

func (s *Store) ensureOnce(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("payments: admin database is not configured")
	}
	s.mu.Lock()
	ready := s.ensured
	s.mu.Unlock()
	if ready {
		return nil
	}
	return s.EnsureTables(ctx)
}

// SaveConfig upserts an encrypted provider credential blob and its masked hint.
func (s *Store) SaveConfig(ctx context.Context, projectID, provider string, sealed []byte, hint string) error {
	if err := s.ensureOnce(ctx); err != nil {
		return err
	}
	return s.quiet(ctx).Exec(
		`INSERT INTO `+metaSchema+`.payment_configs (project_id, provider, sealed, hint, updated_at)
		 VALUES (?, ?, ?, ?, now())
		 ON CONFLICT (project_id, provider) DO UPDATE
		 SET sealed = EXCLUDED.sealed, hint = EXCLUDED.hint, updated_at = now()`,
		projectID, provider, sealed, hint,
	).Error
}

// GetConfigHint reports whether a provider config exists for projectID and returns its masked hint.
func (s *Store) GetConfigHint(ctx context.Context, projectID, provider string) (hint string, found bool, err error) {
	if err := s.ensureOnce(ctx); err != nil {
		return "", false, err
	}
	rows, err := s.quiet(ctx).Raw(
		`SELECT hint FROM `+metaSchema+`.payment_configs WHERE project_id = ? AND provider = ?`,
		projectID, provider,
	).Rows()
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", false, rows.Err()
	}
	if err := rows.Scan(&hint); err != nil {
		return "", false, err
	}
	return hint, true, nil
}

// DeleteConfig removes a project's credentials for provider.
func (s *Store) DeleteConfig(ctx context.Context, projectID, provider string) error {
	if err := s.ensureOnce(ctx); err != nil {
		return err
	}
	return s.quiet(ctx).Exec(
		`DELETE FROM `+metaSchema+`.payment_configs WHERE project_id = ? AND provider = ?`,
		projectID, provider,
	).Error
}

// LoadSealedConfig fetches the sealed ciphertext for (projectID, provider), or ErrPaymentNotConfigured.
func (s *Store) LoadSealedConfig(ctx context.Context, projectID, provider string) ([]byte, error) {
	if err := s.ensureOnce(ctx); err != nil {
		return nil, err
	}
	rows, err := s.quiet(ctx).Raw(
		`SELECT sealed FROM `+metaSchema+`.payment_configs WHERE project_id = ? AND provider = ?`,
		projectID, provider,
	).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, ErrPaymentNotConfigured
	}
	var sealed []byte
	if err := rows.Scan(&sealed); err != nil {
		return nil, err
	}
	return sealed, nil
}

// RecordOrderCode stores the server-generated orderCode -> (orderID, amount) mapping.
func (s *Store) RecordOrderCode(ctx context.Context, projectID string, orderCode int64, orderID string, amount int64, provider string) error {
	if err := s.ensureOnce(ctx); err != nil {
		return err
	}
	return s.quiet(ctx).Exec(
		`INSERT INTO `+metaSchema+`.order_codes (project_id, order_code, order_id, amount, provider)
		 VALUES (?, ?, ?, ?, ?)`,
		projectID, orderCode, orderID, amount, provider,
	).Error
}

// LookupOrderCode returns the orderID and expected amount recorded for (projectID, orderCode).
func (s *Store) LookupOrderCode(ctx context.Context, projectID string, orderCode int64) (orderID string, expectedAmount int64, found bool, err error) {
	if err := s.ensureOnce(ctx); err != nil {
		return "", 0, false, err
	}
	rows, err := s.quiet(ctx).Raw(
		`SELECT order_id, amount FROM `+metaSchema+`.order_codes WHERE project_id = ? AND order_code = ?`,
		projectID, orderCode,
	).Rows()
	if err != nil {
		return "", 0, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", 0, false, rows.Err()
	}
	if err := rows.Scan(&orderID, &expectedAmount); err != nil {
		return "", 0, false, err
	}
	return orderID, expectedAmount, true, nil
}

// RecordPaymentEvent inserts an idempotent ledger record, returning inserted=false if already processed.
func (s *Store) RecordPaymentEvent(ctx context.Context, projectID, provider, eventKey, orderID string, amount int64) (inserted bool, err error) {
	if err := s.ensureOnce(ctx); err != nil {
		return false, err
	}
	txRes := s.quiet(ctx).Exec(
		`INSERT INTO `+metaSchema+`.payment_events (project_id, provider, event_key, order_id, amount, status)
		 VALUES (?, ?, ?, ?, ?, 'paid')
		 ON CONFLICT (project_id, provider, event_key) DO NOTHING`,
		projectID, provider, eventKey, orderID, amount,
	)
	if txRes.Error != nil {
		return false, txRes.Error
	}
	return txRes.RowsAffected > 0, nil
}
