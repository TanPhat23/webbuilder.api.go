package users

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

type fakeDB struct {
	mu      sync.Mutex
	rules   []*fakeRule
	queries []string
	args    [][]driver.NamedValue
}

type fakeRule struct {
	contains string
	cols     []string
	rows     [][]driver.Value
	err      error
	skipHits int
	seen     int
}

func (f *fakeDB) on(contains string, cols []string, rows ...[]driver.Value) {
	f.mu.Lock()
	f.rules = append(f.rules, &fakeRule{contains: contains, cols: cols, rows: rows})
	f.mu.Unlock()
}

func (f *fakeDB) onErr(contains string, err error) {
	f.mu.Lock()
	f.rules = append(f.rules, &fakeRule{contains: contains, err: err})
	f.mu.Unlock()
}

func (f *fakeDB) lastQuery() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return ""
	}
	return f.queries[len(f.queries)-1]
}

func (f *fakeDB) queryCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

func (f *fakeDB) sawQuery(fragments ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
next:
	for _, q := range f.queries {
		for _, frag := range fragments {
			if !strings.Contains(q, frag) {
				continue next
			}
		}
		return true
	}
	return false
}

func (f *fakeDB) match(query string, args []driver.NamedValue) *fakeRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	for _, r := range f.rules {
		if strings.Contains(query, r.contains) {
			r.seen++
			if r.seen <= r.skipHits {
				continue
			}
			return r
		}
	}
	return nil
}

type fakeConnector struct{ db *fakeDB }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) { return &fakeConn{db: c.db}, nil }
func (c fakeConnector) Driver() driver.Driver                        { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use connector") }

type fakeConn struct{ db *fakeDB }

func (*fakeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*fakeConn) Close() error                        { return nil }
func (*fakeConn) Begin() (driver.Tx, error)           { return fakeTx{}, nil }
func (c *fakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	r := c.db.match(query, args)
	if r == nil {
		return &fakeRows{}, nil
	}
	if r.err != nil {
		return nil, r.err
	}
	return &fakeRows{cols: r.cols, rows: r.rows}, nil
}
func (c *fakeConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	r := c.db.match(query, args)
	if r != nil && r.err != nil {
		return nil, r.err
	}
	if r != nil && r.rows != nil {
		return driver.RowsAffected(len(r.rows)), nil
	}
	return driver.RowsAffected(1), nil
}

type fakeTx struct{}

func (fakeTx) Commit() error   { return nil }
func (fakeTx) Rollback() error { return nil }

type fakeRows struct {
	cols []string
	rows [][]driver.Value
	pos  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.pos])
	r.pos++
	return nil
}

func newFakeDB(t testing.TB) (*gorm.DB, *fakeDB) {
	t.Helper()
	f := &fakeDB{}
	sqlDB := sql.OpenDB(fakeConnector{db: f})
	t.Cleanup(func() { sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return db, f
}

func userHasArg(f *fakeDB, want any) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, args := range f.args {
		for _, a := range args {
			if a.Value == want {
				return true
			}
		}
	}
	return false
}

var userBoom = errors.New("boom")

var userCols = []string{"Id", "Email", "FirstName"}

func userRow(id, email, first string) []driver.Value {
	return []driver.Value{id, email, first}
}

func TestUserRepositoryLookups(t *testing.T) {
	ctx := context.Background()
	lookups := []struct {
		name   string
		arg    any
		errMsg string
		call   func(r *GormRepository) (*models.User, error)
	}{
		{"by id", "u1", "failed to get user by ID", func(r *GormRepository) (*models.User, error) { return r.GetByID(ctx, "u1") }},
		{"by email", "a@b.c", "failed to get user by email", func(r *GormRepository) (*models.User, error) { return r.GetByEmail(ctx, "a@b.c") }},
		{"by username", "%ann%", "failed to get user by username", func(r *GormRepository) (*models.User, error) { return r.GetByUsername(ctx, "ann") }},
	}
	for _, tc := range lookups {
		t.Run(tc.name+" found", func(t *testing.T) {
			db, f := newFakeDB(t)
			f.on("SELECT", userCols, userRow("u1", "a@b.c", "Ann"))
			got, err := tc.call(NewRepository(db))
			if err != nil || got.Id != "u1" || got.Email != "a@b.c" || got.FirstName == nil || *got.FirstName != "Ann" {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !userHasArg(f, tc.arg) {
				t.Fatalf("expected bind %v: %v", tc.arg, f.args)
			}
		})
		t.Run(tc.name+" missing", func(t *testing.T) {
			db, _ := newFakeDB(t)
			got, err := tc.call(NewRepository(db))
			if got != nil || !errors.Is(err, ErrUserNotFound) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
		t.Run(tc.name+" database error", func(t *testing.T) {
			db, f := newFakeDB(t)
			f.onErr("SELECT", userBoom)
			got, err := tc.call(NewRepository(db))
			if got != nil || !errors.Is(err, userBoom) || errors.Is(err, ErrUserNotFound) || !strings.HasPrefix(err.Error(), tc.errMsg) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestUserRepositoryGetUserByUsernameMatchesEitherName(t *testing.T) {
	db, f := newFakeDB(t)
	if _, err := NewRepository(db).GetByUsername(context.Background(), "ann"); !errors.Is(err, ErrUserNotFound) {
		t.Fatal(err)
	}
	if !f.sawQuery("FirstName", "LastName", "ILIKE") {
		t.Fatalf("expected first/last name search: %v", f.queries)
	}
}

func TestUserRepositorySearchUsers(t *testing.T) {
	ctx := context.Background()
	t.Run("matches are returned and capped", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on("SELECT", userCols, userRow("u1", "ann@x.io", "Ann"), userRow("u2", "andy@x.io", "Andy"))
		got, err := NewRepository(db).Search(ctx, "an")
		if err != nil || len(got) != 2 || got[1].Id != "u2" {
			t.Fatalf("got %+v, %v", got, err)
		}
		if !userHasArg(f, "an%") || !userHasArg(f, "%an%") {
			t.Fatalf("email prefix and substring binds expected: %v", f.args)
		}
		q := f.lastQuery()
		if !strings.Contains(q, "LIMIT") || !strings.Contains(q, "ESCAPE") || strings.Contains(q, "Logic") {
			t.Fatalf("unexpected query %s", q)
		}
	})
	t.Run("rejects short queries without touching db", func(t *testing.T) {
		for _, short := range []string{"", " ", "a", " x "} {
			db, f := newFakeDB(t)
			got, err := NewRepository(db).Search(ctx, short)
			if err != nil || len(got) != 0 || f.queryCount() != 0 {
				t.Fatalf("short=%q: got=%v err=%v queries=%d", short, got, err, f.queryCount())
			}
		}
	})
	t.Run("escapes LIKE wildcards", func(t *testing.T) {
		db, f := newFakeDB(t)
		_, err := NewRepository(db).Search(ctx, `a%_b\c`)
		if err != nil {
			t.Fatal(err)
		}
		if !userHasArg(f, `a\%\_b\\c%`) || !userHasArg(f, `%a\%\_b\\c%`) {
			t.Fatalf("expected escaped LIKE patterns, got args=%v", f.args)
		}
	})
	t.Run("database error", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.onErr("SELECT", userBoom)
		got, err := NewRepository(db).Search(ctx, "an")
		if got != nil || !errors.Is(err, userBoom) || !strings.HasPrefix(err.Error(), "failed to search users") {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
}

func TestUserRepository_ProvisionOrLinkByAuthSub(t *testing.T) {
	ctx := context.Background()

	t.Run("existing AuthSub returns without writes", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on(`"AuthSub" =`, []string{"Id", "AuthSub", "Email"}, []driver.Value{"u-existing", "sub-1", "a@b.c"})
		got, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{AuthSub: "sub-1", Email: "a@b.c"})
		if err != nil || got.Id != "u-existing" || f.sawQuery("UPDATE") || f.sawQuery("INSERT") {
			t.Fatalf("got=%+v err=%v queries=%v", got, err, f.queries)
		}
	})

	t.Run("verified email links existing unlinked row preserving Id", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on(`LOWER("Email") = LOWER(`, []string{"Id", "AuthSub", "Email"}, []driver.Value{"u-legacy", nil, "alice@example.com"})
		got, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-new",
			Email:         "Alice@Example.com",
			EmailVerified: true,
		})
		if err != nil || got.Id != "u-legacy" || got.AuthSub == nil || *got.AuthSub != "sub-new" {
			t.Fatalf("got=%+v err=%v", got, err)
		}
		if !f.sawQuery("UPDATE", `"AuthSub"`) {
			t.Fatalf("expected UPDATE to link AuthSub, queries=%v", f.queries)
		}
	})

	t.Run("unverified email NEVER links existing row", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on(`LOWER("Email") = LOWER(`, []string{"Id", "AuthSub", "Email"}, []driver.Value{"u-legacy", nil, "alice@example.com"})
		_, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-attacker",
			Email:         "alice@example.com",
			EmailVerified: false,
		})
		if !errors.Is(err, auth.ErrEmailUnverifiedConflict) {
			t.Fatalf("expected ErrEmailUnverifiedConflict, got %v", err)
		}
		if f.sawQuery("UPDATE") || f.sawQuery("INSERT") {
			t.Fatalf("must not mutate DB on unverified email: %v", f.queries)
		}
	})

	t.Run("ambiguous duplicate case-insensitive emails abort linking", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on(`LOWER("Email") = LOWER(`, []string{"Id", "AuthSub", "Email"},
			[]driver.Value{"u-legacy-1", nil, "Alice@example.com"},
			[]driver.Value{"u-legacy-2", nil, "alice@example.com"},
		)
		_, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-new",
			Email:         "alice@example.com",
			EmailVerified: true,
		})
		if !errors.Is(err, auth.ErrIdentityConflict) || !strings.Contains(err.Error(), "ambiguous duplicate email") {
			t.Fatalf("expected ambiguous duplicate ErrIdentityConflict, got %v", err)
		}
		if f.sawQuery("UPDATE") || f.sawQuery("INSERT") {
			t.Fatalf("must not mutate DB on duplicate email match: %v", f.queries)
		}
	})

	t.Run("already linked different AuthSub returns conflict", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.on(`LOWER("Email") = LOWER(`, []string{"Id", "AuthSub", "Email"}, []driver.Value{"u-legacy", "other-sub", "alice@example.com"})
		_, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-new",
			Email:         "alice@example.com",
			EmailVerified: true,
		})
		if !errors.Is(err, auth.ErrIdentityConflict) {
			t.Fatalf("expected ErrIdentityConflict, got %v", err)
		}
		if f.sawQuery("UPDATE") || f.sawQuery("INSERT") {
			t.Fatalf("must not overwrite linked AuthSub: %v", f.queries)
		}
	})

	t.Run("new user inserts fresh UUID row", func(t *testing.T) {
		db, f := newFakeDB(t)
		got, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-brand-new",
			Email:         "new@example.com",
			EmailVerified: true,
			FirstName:     "New",
			ImageURL:      "javascript:alert(1)", // must be sanitized to nil
		})
		if err != nil || got.Id == "" || got.AuthSub == nil || *got.AuthSub != "sub-brand-new" || got.ImageUrl != nil {
			t.Fatalf("got=%+v err=%v", got, err)
		}
		if !f.sawQuery("INSERT") {
			t.Fatalf("expected INSERT, queries=%v", f.queries)
		}
	})

	t.Run("concurrent insert 23505 race re-selects winning AuthSub row", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.rules = append(f.rules,
			&fakeRule{contains: `"AuthSub" =`, skipHits: 1, cols: []string{"Id", "AuthSub", "Email"}, rows: [][]driver.Value{{"u-winner", "sub-race", "race@example.com"}}},
			&fakeRule{contains: "INSERT", err: &pgconn.PgError{Code: "23505", ConstraintName: "User_AuthSub_key"}},
		)
		got, err := NewRepository(db).ProvisionOrLinkByAuthSub(ctx, ProvisionInput{
			AuthSub:       "sub-race",
			Email:         "race@example.com",
			EmailVerified: true,
		})
		if err != nil || got.Id != "u-winner" {
			t.Fatalf("got=%+v err=%v queries=%v", got, err, f.queries)
		}
	})

	t.Run("duplicate username maps 23505 to ErrUsernameTaken", func(t *testing.T) {
		db, f := newFakeDB(t)
		f.onErr("UPDATE", &pgconn.PgError{Code: "23505", ConstraintName: "User_Username_lower_key"})
		name := "dup"
		_, err := NewRepository(db).UpdateProfile(ctx, "u1", ProfileUpdate{Username: OptionalString{Set: true, Value: &name}})
		if !errors.Is(err, ErrUsernameTaken) {
			t.Fatalf("expected ErrUsernameTaken, got %v", err)
		}
	})
}
