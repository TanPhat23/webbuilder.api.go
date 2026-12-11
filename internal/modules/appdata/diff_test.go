package appdata

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func hexID(n int) string { return fmt.Sprintf("%032x", n) }

var testNow = time.Unix(1_800_000_000, 0)

func col(n int, name string, typ ColumnType) Column {
	return Column{ID: hexID(n), Name: name, Type: typ, Nullable: true}
}

func tbl(n int, name string, cols ...Column) Table {
	return Table{ID: hexID(n), Name: name, Columns: cols}
}

func shop() Schema {
	cat := tbl(1, "categories", col(10, "title", TypeText))
	prod := tbl(2, "products",
		Column{ID: hexID(20), Name: "sku", Type: TypeText, Unique: true, Config: Config{MaxLength: 40}},
		Column{ID: hexID(21), Name: "price", Type: TypeMoney, Config: Config{Currency: "VND"}, Default: 0},
		Column{ID: hexID(22), Name: "status", Type: TypeEnum, Nullable: true, Config: Config{EnumValues: []string{"draft", "live"}}},
		Column{ID: hexID(23), Name: "category", Type: TypeRelation, Nullable: true, Config: Config{Target: hexID(1), OnDelete: OnDeleteSetNull}},
		Column{ID: hexID(24), Name: "stock", Type: TypeInt, Default: 0},
	)
	prod.Indexes = []Index{{ID: hexID(30), Columns: []string{hexID(22), hexID(24)}}}
	return Schema{Tables: []Table{cat, prod}}
}

func mustDiff(t *testing.T, cur, want Schema) []Step {
	t.Helper()
	steps, err := Diff(SchemaName("p"), cur, want, testNow)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	return steps
}

func kinds(steps []Step) string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.Kind + ":" + s.Class.String()
	}
	return strings.Join(out, ",")
}

func allSQL(steps []Step) string {
	var b strings.Builder
	for _, s := range steps {
		b.WriteString(strings.Join(s.SQL, ";\n"))
		b.WriteString(";\n")
	}
	return b.String()
}

func TestCreateFromEmptyIsSafeAndPrivateByDefault(t *testing.T) {
	steps := mustDiff(t, Schema{}, shop())
	if Highest(steps) != ClassSafe {
		t.Fatalf("a fresh schema must be safe, got %s", kinds(steps))
	}
	sql := allSQL(steps)
	for _, want := range []string{
		`CREATE TABLE "` + SchemaName("p") + `"."products"`,
		`ENABLE ROW LEVEL SECURITY`,
		`"id" uuid PRIMARY KEY DEFAULT gen_random_uuid()`,
		`"price" bigint NOT NULL DEFAULT 0`,
		`CHECK ("status" IN ('draft', 'live'))`,
		`CHECK (char_length("sku") <= 40)`,
		`FOREIGN KEY ("category") REFERENCES "` + SchemaName("p") + `"."categories" ("id") ON DELETE SET NULL`,
		`CREATE INDEX "ix_` + hexID(30)[:12] + `"`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("generated SQL is missing %q\n%s", want, sql)
		}
	}
	// Foreign keys come after every table exists.
	if strings.Index(sql, "FOREIGN KEY") < strings.LastIndex(sql, "CREATE TABLE") {
		t.Error("a foreign key was generated before the last table was created")
	}
}

func TestNoChangeProducesNoSteps(t *testing.T) {
	if steps := mustDiff(t, shop(), shop()); len(steps) != 0 {
		t.Fatalf("identical schemas produced %s", kinds(steps))
	}
}

func TestRenamesAreSafeAndDoNotTouchConstraints(t *testing.T) {
	cur := shop()
	want := shop()
	want.Tables[1].Name = "items"
	want.Tables[1].Columns[2].Name = "state" // the enum column, which carries a CHECK
	want.Tables[1].Columns[0].Name = "code"  // the unique, length-limited column
	steps := mustDiff(t, cur, want)
	if got := kinds(steps); got != "rename_table:safe,rename_column:safe,rename_column:safe" {
		t.Fatalf("renames produced %s", got)
	}
	if strings.Contains(allSQL(steps), "CHECK") || strings.Contains(allSQL(steps), "UNIQUE") {
		t.Error("a rename must not rebuild constraints")
	}
}

func TestAddingColumnsIsClassifiedByWhatCanGoWrong(t *testing.T) {
	base := shop()
	cases := []struct {
		name  string
		col   Column
		class Class
		check bool
	}{
		{"optional", Column{ID: hexID(40), Name: "note", Type: TypeLongText, Nullable: true}, ClassSafe, false},
		{"required with default", Column{ID: hexID(40), Name: "weight", Type: TypeInt, Default: 1}, ClassSafe, false},
		{"required without default", Column{ID: hexID(40), Name: "barcode", Type: TypeText}, ClassGuarded, true},
		{"unique with default", Column{ID: hexID(40), Name: "slug", Type: TypeText, Unique: true, Nullable: true, Default: "x"}, ClassGuarded, true},
	}
	for _, c := range cases {
		want := shop()
		want.Tables[1].Columns = append(want.Tables[1].Columns, c.col)
		steps := mustDiff(t, base, want)
		if len(steps) != 1 || steps[0].Class != c.class || (steps[0].Check != nil) != c.check {
			t.Errorf("%s: got %s (check=%v)", c.name, kinds(steps), len(steps) == 1 && steps[0].Check != nil)
		}
	}
}

func TestRemovalsAreDestructiveAndOnlyHideData(t *testing.T) {
	cur := shop()
	want := shop()
	want.Tables[1].Columns = want.Tables[1].Columns[:3] // drop "category" and "stock"
	want.Tables[1].Indexes = nil
	steps := mustDiff(t, cur, want)
	if Highest(steps) != ClassDestructive {
		t.Fatalf("got %s", kinds(steps))
	}
	sql := allSQL(steps)
	if strings.Contains(sql, "DROP COLUMN") || strings.Contains(sql, "DROP TABLE") {
		t.Errorf("nothing may be dropped at once; data must go to the trash first:\n%s", sql)
	}
	if !strings.Contains(sql, `RENAME COLUMN "category" TO "_trash_1800000000_category"`) {
		t.Errorf("category was not moved to the trash:\n%s", sql)
	}
	if !strings.Contains(sql, `DROP CONSTRAINT IF EXISTS "fk_`+hexID(23)[:12]+`"`) {
		t.Errorf("the relation's foreign key must be dropped with the column:\n%s", sql)
	}

	gone := Schema{Tables: []Table{cur.Tables[0]}}
	// products referenced categories, not the other way round, so removing products is valid.
	steps = mustDiff(t, cur, gone)
	if kinds(steps) != "drop_table:destructive" || !strings.Contains(allSQL(steps), `RENAME TO "_trash_1800000000_products"`) {
		t.Errorf("table removal: %s\n%s", kinds(steps), allSQL(steps))
	}
}

func TestChangesToExistingColumns(t *testing.T) {
	type edit func(c *Column)
	cases := []struct {
		name  string
		col   int
		edit  edit
		kinds string
	}{
		{"widen int to bigint", 4, func(c *Column) { c.Type = TypeBigint }, "alter_type:guarded"},
		{"make optional", 4, func(c *Column) { c.Nullable = true }, "drop_not_null:safe"},
		{"make required", 2, func(c *Column) { c.Nullable = false }, "set_not_null:guarded"},
		{"drop unique", 0, func(c *Column) { c.Unique = false }, "drop_unique:safe"},
		{"add unique", 4, func(c *Column) { c.Unique = true }, "add_unique:guarded"},
		{"new default", 4, func(c *Column) { c.Default = 5 }, "set_default:safe"},
		{"add enum value", 2, func(c *Column) { c.Config.EnumValues = []string{"draft", "live", "sold"} }, "replace_check:guarded"},
		{"loosen length", 0, func(c *Column) { c.Config.MaxLength = 0 }, "replace_check:safe"},
		{"tighten length", 0, func(c *Column) { c.Config.MaxLength = 10 }, "replace_check:guarded"},
		{"relation on delete", 3, func(c *Column) { c.Config.OnDelete = OnDeleteCascade; c.Nullable = true }, "alter_relation:safe"},
	}
	for _, c := range cases {
		want := shop()
		c.edit(&want.Tables[1].Columns[c.col])
		got := kinds(mustDiff(t, shop(), want))
		if got != c.kinds {
			t.Errorf("%s: got %q, want %q", c.name, got, c.kinds)
		}
	}
}

func TestUnsupportedChangesAreRejectedNotGuessed(t *testing.T) {
	products := func(s *Schema) *Table { return &s.Tables[1] }
	cases := []struct {
		name      string
		cur, want func(s *Schema) // either may be nil
	}{
		{"text to int", nil, func(s *Schema) { c := &products(s).Columns[0]; c.Type = TypeInt; c.Config = Config{} }},
		{"bigint to int", func(s *Schema) { products(s).Columns[4].Type = TypeBigint }, nil},
		{"currency", nil, func(s *Schema) { products(s).Columns[1].Config.Currency = "USD" }},
		{"relation target", nil, func(s *Schema) { products(s).Columns[3].Config.Target = hexID(2) }},
		{"money to bigint", nil, func(s *Schema) { c := &products(s).Columns[1]; c.Type = TypeBigint; c.Config = Config{} }},
	}
	for _, c := range cases {
		cur, want := shop(), shop()
		if c.cur != nil {
			c.cur(&cur)
		}
		if c.want != nil {
			c.want(&want)
		}
		if _, err := Diff(SchemaName("p"), cur, want, testNow); !errors.Is(err, ErrUnsupportedChange) {
			t.Errorf("%s: got %v, want ErrUnsupportedChange", c.name, err)
		}
	}
}

func TestValidateRejectsBadSchemas(t *testing.T) {
	mut := func(f func(s *Schema)) Schema {
		s := shop()
		f(&s)
		return s
	}
	bad := map[string]Schema{
		"short id":            mut(func(s *Schema) { s.Tables[0].ID = "abc" }),
		"duplicate id":        mut(func(s *Schema) { s.Tables[1].ID = s.Tables[0].ID }),
		"duplicate table":     mut(func(s *Schema) { s.Tables[1].Name = "categories" }),
		"bad table name":      mut(func(s *Schema) { s.Tables[0].Name = `x"; drop` }),
		"reserved table name": mut(func(s *Schema) { s.Tables[0].Name = "select" }),
		"system column":       mut(func(s *Schema) { s.Tables[0].Columns[0].Name = "created_at" }),
		"duplicate column":    mut(func(s *Schema) { s.Tables[1].Columns[1].Name = "sku" }),
		"unknown type":        mut(func(s *Schema) { s.Tables[0].Columns[0].Type = "blob" }),
		"relation to nothing": mut(func(s *Schema) { s.Tables[1].Columns[3].Config.Target = hexID(99) }),
		"set null on required": mut(func(s *Schema) {
			s.Tables[1].Columns[3].Nullable = false
		}),
		"enum empty":      mut(func(s *Schema) { s.Tables[1].Columns[2].Config.EnumValues = nil }),
		"enum duplicate":  mut(func(s *Schema) { s.Tables[1].Columns[2].Config.EnumValues = []string{"a", "a"} }),
		"money no code":   mut(func(s *Schema) { s.Tables[1].Columns[1].Config.Currency = "vnd" }),
		"config mismatch": mut(func(s *Schema) { s.Tables[0].Columns[0].Config.Currency = "USD" }),
		"unique json":     mut(func(s *Schema) { s.Tables[0].Columns[0].Type = TypeJSON; s.Tables[0].Columns[0].Unique = true }),
		"index unknown column": mut(func(s *Schema) {
			s.Tables[1].Indexes = []Index{{ID: hexID(31), Columns: []string{hexID(999)}}}
		}),
		"too many tables": mut(func(s *Schema) {
			for i := 0; i < MaxTables; i++ {
				s.Tables = append(s.Tables, tbl(1000+i, fmt.Sprintf("t%d", i)))
			}
		}),
		"default wrong type": mut(func(s *Schema) { s.Tables[1].Columns[4].Default = "many" }),
		"default not in enum": mut(func(s *Schema) {
			s.Tables[1].Columns[2].Default = "gone"
		}),
		"relation default": mut(func(s *Schema) { s.Tables[1].Columns[3].Default = "x" }),
	}
	for name, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrInvalidSchema) {
			t.Errorf("%s: got %v, want ErrInvalidSchema", name, err)
		}
	}
	if err := shop().Validate(); err != nil {
		t.Fatalf("the sample schema must be valid: %v", err)
	}
}

func TestDefaultsCannotCarrySQL(t *testing.T) {
	evil := `x'); DROP TABLE "products"; --`
	s := Schema{Tables: []Table{tbl(1, "notes", Column{ID: hexID(10), Name: "body", Type: TypeLongText, Nullable: true, Default: evil})}}
	steps := mustDiff(t, Schema{}, s)
	sql := allSQL(steps)
	if !strings.Contains(sql, `DEFAULT 'x''); DROP TABLE "products"; --'`) {
		t.Errorf("the default was not rendered as one quoted literal:\n%s", sql)
	}
	for _, d := range []struct {
		typ ColumnType
		v   any
	}{
		{TypeInt, "1; DROP TABLE x"}, {TypeDecimal, "1; DROP"}, {TypeDate, "now(); DROP"},
		{TypeTimestamp, "2026-01-01'; --"}, {TypeUUID, "x'::uuid; --"}, {TypeBool, "true; DROP"},
	} {
		c := Column{ID: hexID(10), Name: "v", Type: d.typ, Nullable: true, Default: d.v, Config: Config{Precision: 10, Scale: 2}}
		if _, err := c.defaultSQL(); err == nil {
			t.Errorf("%s default %q was accepted", d.typ, d.v)
		}
	}
}

func TestJSONDefaultIsQuotedAsData(t *testing.T) {
	c := Column{ID: hexID(10), Name: "meta", Type: TypeJSON, Nullable: true, Default: map[string]any{"a": "it's"}}
	got, err := c.defaultSQL()
	if err != nil || got != `'{"a":"it''s"}'::jsonb` {
		t.Fatalf("got %q, %v", got, err)
	}
}
