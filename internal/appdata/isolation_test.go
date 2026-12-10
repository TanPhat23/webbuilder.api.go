package appdata

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// These tests need PostgreSQL 16+ behind a transaction-mode PgBouncer. Start the stack from
// compose.test.yml, then set APPDATA_TEST_DATABASE_URL (admin, direct) and
// APPDATA_TEST_POOLED_URL (the api_login role, through PgBouncer). Without them they skip.

const loginRole = "api_login"

func openDB(t *testing.T, env string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("set %s to run the appdata isolation tests (see compose.test.yml)", env)
	}
	// The same options as database.Connect: simple protocol for the pooler, case preserved.
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
		Logger:         logger.Discard,
		NamingStrategy: schema.NamingStrategy{NoLowerCase: true},
	})
	if err != nil {
		t.Fatalf("open %s: %v", env, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(20)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := sqlDB.PingContext(context.Background()); err != nil {
		t.Fatalf("ping %s: %v", env, err)
	}
	return db
}

// fixture provisions two apps, each with an "orders" table owned by the admin (as migrations
// would create it), and returns the admin and pooled handles.
type fixture struct {
	admin, pooled *gorm.DB
	a, b          string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	admin := openDB(t, "APPDATA_TEST_DATABASE_URL")
	pooled := openDB(t, "APPDATA_TEST_POOLED_URL")
	ctx := context.Background()
	f := fixture{admin: admin, pooled: pooled, a: fmt.Sprintf("proj-a-%d", time.Now().UnixNano()), b: fmt.Sprintf("proj-b-%d", time.Now().UnixNano())}
	for _, p := range []string{f.a, f.b} {
		if err := Provision(ctx, admin, p, loginRole); err != nil {
			t.Fatalf("provision %s: %v", p, err)
		}
		s := SchemaName(p)
		for _, stmt := range []string{
			fmt.Sprintf(`CREATE TABLE "%s".orders (id serial PRIMARY KEY, owner_id text NOT NULL, item text NOT NULL)`, s),
			fmt.Sprintf(`INSERT INTO "%s".orders (owner_id, item) VALUES ('u1','%s-one'), ('u2','%s-two'), ('u1','%s-three')`, s, s, s, s),
		} {
			if err := admin.WithContext(ctx).Exec(stmt).Error; err != nil {
				t.Fatalf("setup %q: %v", stmt, err)
			}
		}
		t.Cleanup(func() {
			admin.Exec(fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, s))
			admin.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, s))
		})
	}
	return f
}

func count(tx *gorm.DB, query string) (int, error) {
	var n int
	err := tx.Raw(query).Scan(&n).Error
	return n, err
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func TestProvisionIsIdempotent(t *testing.T) {
	admin := openDB(t, "APPDATA_TEST_DATABASE_URL")
	id := fmt.Sprintf("proj-idem-%d", time.Now().UnixNano())
	for i := 0; i < 3; i++ {
		if err := Provision(context.Background(), admin, id, loginRole); err != nil {
			t.Fatalf("provision #%d: %v", i, err)
		}
	}
	s := SchemaName(id)
	t.Cleanup(func() {
		admin.Exec(fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, s))
		admin.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, s))
	})
}

func TestProvisionRaceCreatesOneRole(t *testing.T) {
	admin := openDB(t, "APPDATA_TEST_DATABASE_URL")
	id := fmt.Sprintf("proj-race-%d", time.Now().UnixNano())
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- Provision(context.Background(), admin, id, loginRole)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent provision failed: %v", err)
		}
	}
	s := SchemaName(id)
	t.Cleanup(func() {
		admin.Exec(fmt.Sprintf(`DROP SCHEMA "%s" CASCADE`, s))
		admin.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, s))
	})
}

func TestAppReadsOwnTablesButNotAnotherApps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	other := SchemaName(f.b)

	err := WithApp(ctx, f.pooled, f.a, Session{UserID: "u1"}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		n, err := count(tx, `SELECT count(*) FROM orders`)
		if err != nil {
			return err
		}
		if n != 3 {
			return fmt.Errorf("own table: got %d rows, want 3", n)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("own table: %v", err)
	}

	for _, q := range []string{
		fmt.Sprintf(`SELECT count(*) FROM "%s".orders`, other),
		fmt.Sprintf(`INSERT INTO "%s".orders (owner_id,item) VALUES ('x','y')`, other),
		fmt.Sprintf(`DELETE FROM "%s".orders`, other),
		fmt.Sprintf(`CREATE TABLE "%s".evil (id int)`, other),
	} {
		err := WithApp(ctx, f.pooled, f.a, Session{UserID: "u1"}, DefaultVisitorLimits, func(tx *gorm.DB) error {
			return tx.Exec(q).Error
		})
		if sqlState(err) != "42501" {
			t.Errorf("%q: got %v, want permission denied (42501)", q, err)
		}
	}

	// The app role may not create objects in its own schema either: DDL is the migrator's job.
	err = WithApp(ctx, f.pooled, f.a, Session{}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		return tx.Exec(`CREATE TABLE mine (id int)`).Error
	})
	if sqlState(err) != "42501" {
		t.Errorf("CREATE TABLE in own schema: got %v, want 42501", err)
	}
}

func TestRolesDoNotLeakAcrossPooledConnections(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := 0; i < 100; i++ {
		proj, user := f.a, fmt.Sprintf("user-a-%d", i)
		if i%2 == 1 {
			proj, user = f.b, fmt.Sprintf("user-b-%d", i)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := WithApp(ctx, f.pooled, proj, Session{UserID: user, Roles: []string{"member"}}, DefaultVisitorLimits, func(tx *gorm.DB) error {
				var cu, sp, uid, app string
				if err := tx.Raw(`SELECT current_user, current_setting('search_path'), current_setting('app.user_id'), current_setting('application_name')`).Row().Scan(&cu, &sp, &uid, &app); err != nil {
					return err
				}
				want := SchemaName(proj)
				if cu != want || sp != want || uid != user || app != want {
					return fmt.Errorf("inside: user=%s path=%s uid=%s app=%s, want %s/%s", cu, sp, uid, app, want, user)
				}
				time.Sleep(time.Millisecond)
				return nil
			})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()

	// Plain statements outside any app transaction see no leftover state.
	for i := 0; i < 50; i++ {
		var cu, uid string
		if err := f.pooled.Raw(`SELECT current_user, coalesce(current_setting('app.user_id', true), '')`).Row().Scan(&cu, &uid); err != nil {
			errs <- err
			continue
		}
		if cu != loginRole || uid != "" {
			errs <- fmt.Errorf("leaked state after commit: user=%q app.user_id=%q", cu, uid)
		}
	}
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestRowLevelSecurityFollowsTheSession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := SchemaName(f.a)
	for _, stmt := range []string{
		fmt.Sprintf(`ALTER TABLE "%s".orders ENABLE ROW LEVEL SECURITY`, s),
		fmt.Sprintf(`CREATE POLICY owner_read ON "%s".orders FOR SELECT USING (owner_id = current_setting('app.user_id', true))`, s),
		fmt.Sprintf(`CREATE POLICY owner_write ON "%s".orders FOR INSERT WITH CHECK (owner_id = current_setting('app.user_id', true))`, s),
		fmt.Sprintf(`CREATE POLICY builder_all ON "%s".orders FOR ALL USING (current_setting('app.is_builder', true) = 'true')`, s),
	} {
		if err := f.admin.Exec(stmt).Error; err != nil {
			t.Fatalf("%q: %v", stmt, err)
		}
	}
	visible := func(sess Session) int {
		var n int
		err := WithApp(ctx, f.pooled, f.a, sess, DefaultVisitorLimits, func(tx *gorm.DB) (err error) {
			n, err = count(tx, `SELECT count(*) FROM orders`)
			return
		})
		if err != nil {
			t.Fatalf("select as %+v: %v", sess, err)
		}
		return n
	}
	if got := visible(Session{UserID: "u1"}); got != 2 {
		t.Errorf("u1 sees %d rows, want 2", got)
	}
	if got := visible(Session{UserID: "u2"}); got != 1 {
		t.Errorf("u2 sees %d rows, want 1", got)
	}
	if got := visible(Session{}); got != 0 {
		t.Errorf("anonymous sees %d rows, want 0", got)
	}
	if got := visible(Session{UserID: "nobody", IsBuilder: true}); got != 3 {
		t.Errorf("builder sees %d rows, want 3", got)
	}
	err := WithApp(ctx, f.pooled, f.a, Session{UserID: "u1"}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO orders (owner_id, item) VALUES ('u2', 'forged')`).Error
	})
	if sqlState(err) != "42501" {
		t.Errorf("forged owner insert: got %v, want 42501 (row violates policy)", err)
	}
}

func TestStatementTimeoutApplies(t *testing.T) {
	f := newFixture(t)
	err := WithApp(context.Background(), f.pooled, f.a, Session{}, Limits{StatementTimeout: 200 * time.Millisecond, LockTimeout: time.Second}, func(tx *gorm.DB) error {
		return tx.Exec(`SELECT pg_sleep(3)`).Error
	})
	if sqlState(err) != "57014" {
		t.Errorf("got %v, want statement timeout (57014)", err)
	}
}

// This test records a limitation, it does not guard against one: a session that can run
// arbitrary SQL on the shared login can leave its app. That is why WithApp is only for SQL we
// generate, and why raw SQL for builders needs its own login per app.
//
// It must end in a rollback. A session-level SET ROLE that is committed stays on the pooled
// server connection (PgBouncer in transaction mode does not reset sessions), and the next client
// to get that connection would act as the other app. That hazard is the point of the test.
func TestSharedLoginCanEscapeItsRoleWithRawSQL(t *testing.T) {
	f := newFixture(t)
	other := SchemaName(f.b)
	escaped := false
	err := WithApp(context.Background(), f.pooled, f.a, Session{}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		for _, stmt := range []string{`RESET ROLE`, fmt.Sprintf(`SET ROLE "%s"`, other)} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		n, err := count(tx, fmt.Sprintf(`SELECT count(*) FROM "%s".orders`, other))
		if err != nil {
			return err
		}
		escaped = n == 3
		return errRolledBack // never commit the session-level SET ROLE
	})
	if !errors.Is(err, errRolledBack) || !escaped {
		t.Fatalf("expected the escape to work (it documents the limitation); got %v, escaped=%v", err, escaped)
	}
}

var errRolledBack = errors.New("rolled back on purpose")
