package appdata

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type migFixture struct {
	admin, pooled *gorm.DB
	m             *Migrator
	project       string
	schema        string
}

func newMigFixture(t *testing.T) migFixture {
	t.Helper()
	admin := openDB(t, "APPDATA_TEST_DATABASE_URL")
	pooled := openDB(t, "APPDATA_TEST_POOLED_URL")
	project := fmt.Sprintf("mig-%d", time.Now().UnixNano())
	f := migFixture{admin: admin, pooled: pooled, project: project, schema: SchemaName(project),
		m: &Migrator{DB: admin, LoginRole: loginRole, Now: func() time.Time { return testNow }}}
	t.Cleanup(func() {
		ctx := context.Background()
		admin.WithContext(ctx).Exec(fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, f.schema))
		admin.WithContext(ctx).Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, f.schema))
		admin.WithContext(ctx).Exec(`DELETE FROM appmeta.apps WHERE project_id = ?`, project)
		admin.WithContext(ctx).Exec(`DELETE FROM appmeta.migrations WHERE project_id = ?`, project)
	})
	return f
}

func (f migFixture) apply(t *testing.T, s Schema, expected int, confirm bool) (Result, error) {
	t.Helper()
	return f.m.Apply(context.Background(), f.project, s, ApplyOptions{ExpectedVersion: expected, ConfirmDestructive: confirm})
}

func (f migFixture) mustApply(t *testing.T, s Schema, expected int) Result {
	t.Helper()
	res, err := f.apply(t, s, expected, false)
	if err != nil {
		t.Fatalf("apply (from version %d): %v", expected, err)
	}
	return res
}

func (f migFixture) exec(t *testing.T, format string, args ...any) {
	t.Helper()
	if err := f.admin.Exec(fmt.Sprintf(format, args...)).Error; err != nil {
		t.Fatalf("exec %q: %v", fmt.Sprintf(format, args...), err)
	}
}

func (f migFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.admin.Raw(query, args...).Scan(&n).Error; err != nil {
		t.Fatalf("%q: %v", query, err)
	}
	return n
}

func (f migFixture) hasColumn(t *testing.T, table, column string) bool {
	return f.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema=? AND table_name=? AND column_name=?`, f.schema, table, column) == 1
}

func (f migFixture) hasTable(t *testing.T, table string) bool {
	return f.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_schema=? AND table_name=?`, f.schema, table) == 1
}

func (f migFixture) q(table string) string { return fmt.Sprintf(`"%s"."%s"`, f.schema, table) }

func TestApplyCreatesTablesConstraintsAndDeniesByDefault(t *testing.T) {
	f := newMigFixture(t)
	res := f.mustApply(t, shop(), 0)
	if res.Version != 1 || res.NoChange {
		t.Fatalf("got %+v", res)
	}
	for _, name := range []string{"categories", "products"} {
		if !f.hasTable(t, name) {
			t.Fatalf("table %s was not created", name)
		}
	}
	f.exec(t, `INSERT INTO %s (title) VALUES ('Shoes')`, f.q("categories"))
	var cat string
	f.admin.Raw(fmt.Sprintf(`SELECT id FROM %s`, f.q("categories"))).Scan(&cat)
	f.exec(t, `INSERT INTO %s (sku, status, category) VALUES ('A-1', 'live', '%s')`, f.q("products"), cat)

	for name, stmt := range map[string]string{
		"duplicate sku":     fmt.Sprintf(`INSERT INTO %s (sku) VALUES ('A-1')`, f.q("products")),
		"sku too long":      fmt.Sprintf(`INSERT INTO %s (sku) VALUES ('%s')`, f.q("products"), strings.Repeat("x", 41)),
		"bad enum":          fmt.Sprintf(`INSERT INTO %s (sku, status) VALUES ('B', 'sold')`, f.q("products")),
		"dangling relation": fmt.Sprintf(`INSERT INTO %s (sku, category) VALUES ('C', gen_random_uuid())`, f.q("products")),
	} {
		if err := f.admin.Exec(stmt).Error; err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// SET NULL on delete.
	f.exec(t, `DELETE FROM %s`, f.q("categories"))
	if n := f.count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE category IS NULL`, f.q("products"))); n != 1 {
		t.Errorf("the product should have lost its category, got %d", n)
	}

	// The app role can reach the tables, but row-level security with no policy shows it nothing.
	err := WithApp(context.Background(), f.pooled, f.project, Session{UserID: "u1"}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		n, err := count(tx, `SELECT count(*) FROM products`)
		if err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("a new table must be private by default, the app role saw %d rows", n)
		}
		err = tx.Exec(`INSERT INTO products (sku) VALUES ('hack')`).Error
		if sqlState(err) != "42501" {
			return fmt.Errorf("insert with no policy: got %v, want a row-level security violation", err)
		}
		// The failed insert aborted the transaction, so end it with a rollback, not a commit.
		return errChecksPassed
	})
	if !errors.Is(err, errChecksPassed) {
		t.Fatal(err)
	}
}

var errChecksPassed = errors.New("checks passed")

func TestApplyWithNoChangeKeepsTheVersion(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	res, err := f.apply(t, shop(), 1, false)
	if err != nil || !res.NoChange || res.Version != 1 {
		t.Fatalf("got %+v, %v", res, err)
	}
	if n := f.count(t, `SELECT count(*) FROM appmeta.migrations WHERE project_id=?`, f.project); n != 1 {
		t.Errorf("a no-op wrote a ledger entry (%d rows)", n)
	}
}

func TestPlanIsADryRun(t *testing.T) {
	f := newMigFixture(t)
	plan, err := f.m.Plan(context.Background(), f.project, shop())
	if err != nil || len(plan.Steps) == 0 || plan.Highest != ClassSafe {
		t.Fatalf("plan: %+v, %v", plan, err)
	}
	if f.hasTable(t, "products") {
		t.Fatal("Plan changed the database")
	}
	if got, _ := f.m.Load(context.Background(), f.project); got.Version != 0 || len(got.Schema.Tables) != 0 {
		t.Fatalf("Plan stored a schema: %+v", got)
	}
}

func TestGuardedChangesFailOnTheDataThatBreaksThem(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	f.exec(t, `INSERT INTO %s (sku, status, stock) VALUES ('A', 'live', 1), ('B', 'live', 2), ('C', NULL, 3)`, f.q("products"))

	check := func(name string, edit func(s *Schema), wantCount int64) {
		t.Helper()
		want := shop()
		edit(&want)
		_, err := f.apply(t, want, 1, false)
		var pe *PrecheckError
		if !errors.As(err, &pe) {
			t.Errorf("%s: got %v, want a PrecheckError", name, err)
			return
		}
		if pe.Count != wantCount {
			t.Errorf("%s: blocked by %d rows, want %d", name, pe.Count, wantCount)
		}
	}
	p := func(s *Schema) *Table { return &s.Tables[1] }
	check("required column without default", func(s *Schema) {
		p(s).Columns = append(p(s).Columns, Column{ID: hexID(40), Name: "barcode", Type: TypeText})
	}, 3)
	check("status becomes required", func(s *Schema) { p(s).Columns[2].Nullable = false }, 1)
	if got, _ := f.m.Load(context.Background(), f.project); got.Version != 1 {
		t.Errorf("a blocked change moved the version to %d", got.Version)
	}
}

func TestGuardedChecksCountOffendingRows(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	f.exec(t, `INSERT INTO %s (sku, status, stock) VALUES ('A', 'live', 7), ('B', 'draft', 7), ('C', 'live', 7)`, f.q("products"))
	p := func(s *Schema) *Table { return &s.Tables[1] }

	cases := []struct {
		name string
		edit func(s *Schema)
		want int64
	}{
		{"unique on stock", func(s *Schema) { p(s).Columns[4].Unique = true }, 1},
		{"drop the draft value", func(s *Schema) { p(s).Columns[2].Config.EnumValues = []string{"live"} }, 1},
		{"sku limit that every row meets", func(s *Schema) { p(s).Columns[0].Config.MaxLength = 1 }, 0},
	}
	for _, c := range cases {
		want := shop()
		c.edit(&want)
		_, err := f.apply(t, want, 1, false)
		var pe *PrecheckError
		if c.want == 0 {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.name, err)
			}
			continue
		}
		if !errors.As(err, &pe) || pe.Count != c.want {
			t.Errorf("%s: got %v, want a PrecheckError with %d rows", c.name, err, c.want)
		}
	}
	// Only the last case was allowed through.
	if got, _ := f.m.Load(context.Background(), f.project); got.Version != 2 {
		t.Errorf("version %d, want 2", got.Version)
	}
}

func TestRenameKeepsDataAndLaterChangesStillWork(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	f.exec(t, `INSERT INTO %s (sku, status) VALUES ('A', 'live')`, f.q("products"))

	renamed := shop()
	renamed.Tables[1].Name = "items"
	renamed.Tables[1].Columns[2].Name = "state"
	f.mustApply(t, renamed, 1)
	if !f.hasTable(t, "items") || f.hasTable(t, "products") || !f.hasColumn(t, "items", "state") {
		t.Fatal("rename did not happen")
	}
	if n := f.count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE state = 'live'`, f.q("items"))); n != 1 {
		t.Fatalf("data lost in a rename (%d rows)", n)
	}
	// The renamed enum column must still be constrained, and changing it must still find the CHECK.
	if err := f.admin.Exec(fmt.Sprintf(`INSERT INTO %s (sku, state) VALUES ('B', 'nope')`, f.q("items"))).Error; err == nil {
		t.Fatal("the enum check was lost in the rename")
	}
	widened := renamed
	widened.Tables = append([]Table(nil), renamed.Tables...)
	widened.Tables[1].Columns = append([]Column(nil), renamed.Tables[1].Columns...)
	widened.Tables[1].Columns[2].Config.EnumValues = []string{"draft", "live", "sold"}
	f.mustApply(t, widened, 2)
	f.exec(t, `INSERT INTO %s (sku, state) VALUES ('C', 'sold')`, f.q("items"))
}

func TestDestructiveChangesNeedConfirmationAndOnlyHideData(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	f.exec(t, `INSERT INTO %s (sku, status) VALUES ('A', 'live'), ('B', 'live')`, f.q("products"))

	want := shop()
	want.Tables[1].Columns = append(append([]Column(nil), want.Tables[1].Columns[:2]...), want.Tables[1].Columns[3:]...) // remove "status"
	want.Tables[1].Indexes = nil

	_, err := f.apply(t, want, 1, false)
	var ce *ConfirmationError
	if !errors.As(err, &ce) {
		t.Fatalf("got %v, want a ConfirmationError", err)
	}
	var seen bool
	for _, s := range ce.Plan.Steps {
		if s.Kind == "drop_column" && s.AffectedRows != nil && *s.AffectedRows == 2 {
			seen = true
		}
	}
	if !seen {
		t.Errorf("the plan did not report 2 affected rows: %+v", ce.Plan.Steps)
	}
	if !f.hasColumn(t, "products", "status") {
		t.Fatal("an unconfirmed change was applied")
	}

	res, err := f.apply(t, want, 1, true)
	if err != nil || res.Version != 2 {
		t.Fatalf("confirmed apply: %+v, %v", res, err)
	}
	if f.hasColumn(t, "products", "status") || !f.hasColumn(t, "products", "_trash_1800000000_status") {
		t.Fatal("the column was not moved to the trash")
	}
	if n := f.count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE "_trash_1800000000_status" = 'live'`, f.q("products"))); n != 2 {
		t.Fatalf("the data must survive in the trash, found %d rows", n)
	}
	// Inserts keep working without the hidden column, and the name can be reused.
	f.exec(t, `INSERT INTO %s (sku) VALUES ('C')`, f.q("products"))
	back := want
	back.Tables = append([]Table(nil), want.Tables...)
	back.Tables[1].Columns = append(append([]Column(nil), want.Tables[1].Columns...), Column{ID: hexID(50), Name: "status", Type: TypeText, Nullable: true})
	f.mustApply(t, back, 2)
}

func TestRemovedTablesAreHiddenThenPurgedAfterTheTrashPeriod(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	f.exec(t, `INSERT INTO %s (sku) VALUES ('A')`, f.q("products"))

	gone := Schema{Tables: []Table{shop().Tables[0]}}
	if _, err := f.apply(t, gone, 1, true); err != nil {
		t.Fatal(err)
	}
	if f.hasTable(t, "products") || !f.hasTable(t, "_trash_1800000000_products") {
		t.Fatal("the table was not moved to the trash")
	}

	ctx := context.Background()
	if dropped, err := f.m.PurgeTrash(ctx, f.project, 7*24*time.Hour); err != nil || len(dropped) != 0 {
		t.Fatalf("a fresh trash must not be purged: %v, %v", dropped, err)
	}
	f.m.Now = func() time.Time { return testNow.Add(8 * 24 * time.Hour) }
	dropped, err := f.m.PurgeTrash(ctx, f.project, 7*24*time.Hour)
	if err != nil || len(dropped) != 1 || dropped[0] != "_trash_1800000000_products" {
		t.Fatalf("purge: %v, %v", dropped, err)
	}
	if f.hasTable(t, "_trash_1800000000_products") {
		t.Fatal("the table is still there after the purge")
	}
}

func TestStaleEditsAreRejected(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	other := shop()
	other.Tables[0].Columns = append(other.Tables[0].Columns, Column{ID: hexID(60), Name: "note", Type: TypeText, Nullable: true})
	if _, err := f.apply(t, other, 0, false); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("got %v, want ErrVersionConflict", err)
	}
}

func TestConcurrentEditsApplyExactlyOnce(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := shop()
			s.Tables[0].Columns = append(s.Tables[0].Columns, Column{ID: hexID(70 + i), Name: fmt.Sprintf("extra_%d", i), Type: TypeText, Nullable: true})
			_, err := f.apply(t, s, 1, false)
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	var ok, conflicts int
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrVersionConflict):
			conflicts++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflicts != 7 {
		t.Fatalf("%d applied and %d conflicted, want 1 and 7", ok, conflicts)
	}
	if got, _ := f.m.Load(context.Background(), f.project); got.Version != 2 {
		t.Fatalf("version %d, want 2", got.Version)
	}
}

func TestAFailingStepRollsBackTheWholeChange(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, Schema{Tables: []Table{shop().Tables[0]}}, 0)
	// Someone creates "products" behind the layer's back, so creating it will fail, but only
	// after the new table "extras" (listed first) has been created successfully.
	f.exec(t, `CREATE TABLE %s (id int)`, f.q("products"))
	extras := tbl(3, "extras", col(80, "label", TypeText))
	want := Schema{Tables: []Table{shop().Tables[0], extras, shop().Tables[1]}}

	if _, err := f.apply(t, want, 1, false); err == nil {
		t.Fatal("expected the apply to fail")
	}
	if f.hasTable(t, "extras") {
		t.Fatal("a table created before the failing step survived the failure")
	}
	if got, _ := f.m.Load(context.Background(), f.project); got.Version != 1 {
		t.Fatalf("version moved to %d after a failed change", got.Version)
	}
	if n := f.count(t, `SELECT count(*) FROM appmeta.migrations WHERE project_id=?`, f.project); n != 1 {
		t.Fatalf("a failed change left %d ledger rows", n)
	}
}

func TestLedgerRecordsEachChange(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	s := shop()
	s.Tables[1].Columns[4].Type = TypeBigint
	f.mustApply(t, s, 1)
	rows, err := f.admin.Raw(`SELECT version, class, length(checksum) FROM appmeta.migrations WHERE project_id=? ORDER BY version`, f.project).Rows()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var v, l int
		var class string
		if err := rows.Scan(&v, &class, &l); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d:%s:%d", v, class, l))
	}
	if strings.Join(got, ",") != "1:safe:64,2:guarded:64" {
		t.Fatalf("ledger: %v", got)
	}
}

func TestInvalidSchemasNeverReachTheDatabase(t *testing.T) {
	f := newMigFixture(t)
	bad := shop()
	bad.Tables[0].Name = `x"; DROP SCHEMA public CASCADE; --`
	if _, err := f.apply(t, bad, 0, false); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("got %v, want ErrInvalidSchema", err)
	}
	if f.hasTable(t, "categories") {
		t.Fatal("something was created")
	}
}

// GORM treats ? and @ specially in SQL strings. Values that contain them must reach the database
// untouched, in defaults, enum lists and the pre-check queries built from them.
func TestPlaceholderCharactersInUserValuesSurviveGORM(t *testing.T) {
	f := newMigFixture(t)
	tricky := `what? a@b.c :name @x ?? \n 100%`
	mk := func(values ...string) Schema {
		return Schema{Tables: []Table{tbl(1, "notes",
			Column{ID: hexID(10), Name: "body", Type: TypeLongText, Nullable: true, Default: tricky},
			Column{ID: hexID(11), Name: "kind", Type: TypeEnum, Nullable: true, Config: Config{EnumValues: values}},
		)}}
	}
	f.mustApply(t, mk("a?", "b@c"), 0)
	f.exec(t, `INSERT INTO %s (kind) VALUES ('a?')`, f.q("notes"))
	var body string
	if err := f.admin.Raw(fmt.Sprintf(`SELECT body FROM %s`, f.q("notes"))).Scan(&body).Error; err != nil || body != tricky {
		t.Fatalf("default was altered on the way in: %q, %v", body, err)
	}
	// Narrowing runs a pre-check whose SQL embeds the values, and it must pass with them intact.
	f.mustApply(t, mk("a?"), 1)
	if err := f.admin.Exec(fmt.Sprintf(`INSERT INTO %s (kind) VALUES ('b@c')`, f.q("notes"))).Error; err == nil {
		t.Fatal("the narrowed enum still accepts a removed value")
	}
}

// The layer must not leak what visitors send into logs, even when a statement fails.
func TestFailedStatementsAreNotLogged(t *testing.T) {
	f := newMigFixture(t)
	f.mustApply(t, shop(), 0)
	var buf strings.Builder
	loud := f.pooled.Session(&gorm.Session{Logger: logger.New(stdLogger{&buf}, logger.Config{LogLevel: logger.Info, IgnoreRecordNotFoundError: false})})
	_ = WithApp(context.Background(), loud, f.project, Session{UserID: "secret-user-id"}, DefaultVisitorLimits, func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO products (sku) VALUES (?)`, "very-private-value").Error
	})
	if strings.Contains(buf.String(), "very-private-value") || strings.Contains(buf.String(), "secret-user-id") {
		t.Fatalf("visitor data reached the log:\n%s", buf.String())
	}
}

type stdLogger struct{ b *strings.Builder }

func (l stdLogger) Printf(format string, args ...any) { fmt.Fprintf(l.b, format+"\n", args...) }
