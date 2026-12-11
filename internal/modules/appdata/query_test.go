package appdata

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// storeSchema is a shop with three kinds of access: a public catalogue that admins edit, orders
// that belong to the user who placed them, and a table nobody opened.
func storeSchema() Schema {
	products := tbl(2, "products",
		Column{ID: hexID(20), Name: "title", Type: TypeText, Config: Config{MaxLength: 80}},
		Column{ID: hexID(21), Name: "price", Type: TypeMoney, Config: Config{Currency: "VND"}, Default: 0},
		Column{ID: hexID(22), Name: "status", Type: TypeEnum, Nullable: true, Config: Config{EnumValues: []string{"draft", "live"}}},
		Column{ID: hexID(23), Name: "category", Type: TypeRelation, Nullable: true, Config: Config{Target: hexID(1), OnDelete: OnDeleteSetNull}},
		Column{ID: hexID(24), Name: "meta", Type: TypeJSON, Nullable: true},
	)
	products.Access = Access{
		Read:   AccessRule{Mode: AccessPublic},
		Create: AccessRule{Mode: AccessRoles, Roles: []string{"admin"}},
		Update: AccessRule{Mode: AccessRoles, Roles: []string{"admin", "editor"}},
	}
	categories := tbl(1, "categories", Column{ID: hexID(10), Name: "title", Type: TypeText})
	categories.Access = Access{Read: AccessRule{Mode: AccessPublic}}
	orders := tbl(3, "orders",
		Column{ID: hexID(30), Name: "note", Type: TypeLongText, Nullable: true},
		Column{ID: hexID(31), Name: "total", Type: TypeMoney, Config: Config{Currency: "VND"}, Default: 0},
	)
	orders.Access = Access{
		Read:   AccessRule{Mode: AccessOwner},
		Create: AccessRule{Mode: AccessAuthenticated},
		Update: AccessRule{Mode: AccessOwner},
	}
	secrets := tbl(4, "secrets", Column{ID: hexID(40), Name: "value", Type: TypeText, Nullable: true})
	return Schema{Tables: []Table{categories, products, orders, secrets}}
}

func mustCompile(t *testing.T, q Query) SQL {
	t.Helper()
	rows, _, err := CompileQuery("app_x", storeSchema(), q)
	if err != nil {
		t.Fatalf("CompileQuery: %v", err)
	}
	return rows
}

func TestValuesTravelAsParametersNeverInSQLText(t *testing.T) {
	evil := `x'; DROP TABLE products; --`
	got := mustCompile(t, Query{Table: "products", Where: &Filter{Or: []Filter{
		{Column: "title", Op: OpEq, Value: evil},
		{Column: "title", Op: OpContains, Value: evil},
		{Column: "title", Op: OpIn, Value: []any{evil, "b"}},
	}}})
	if strings.Contains(got.Text, "DROP") || strings.Contains(got.Text, evil) {
		t.Fatalf("a value reached the SQL text: %s", got.Text)
	}
	if strings.Count(got.Text, "?") != len(got.Args) {
		t.Fatalf("placeholders and arguments disagree: %s %v", got.Text, got.Args)
	}
}

func TestQueriesAreCheckedAgainstTheSchema(t *testing.T) {
	cases := map[string]Query{
		"unknown table":          {Table: "nope"},
		"unknown column":         {Table: "products", Select: []string{"nope"}},
		"unknown filter column":  {Table: "products", Where: &Filter{Column: "nope", Op: OpEq, Value: "x"}},
		"column name injection":  {Table: "products", Sort: []Sort{{Column: `title"; DROP TABLE x; --`}}},
		"sort json":              {Table: "products", Sort: []Sort{{Column: "meta"}}},
		"filter json":            {Table: "products", Where: &Filter{Column: "meta", Op: OpEq, Value: "x"}},
		"bad enum value":         {Table: "products", Where: &Filter{Column: "status", Op: OpEq, Value: "sold"}},
		"text for a number":      {Table: "products", Where: &Filter{Column: "price", Op: OpGt, Value: "abc"}},
		"fraction for an int":    {Table: "products", Where: &Filter{Column: "price", Op: OpEq, Value: 1.5}},
		"bad uuid":               {Table: "products", Where: &Filter{Column: "id", Op: OpEq, Value: "1"}},
		"contains on a number":   {Table: "products", Where: &Filter{Column: "price", Op: OpContains, Value: "1"}},
		"unknown operator":       {Table: "products", Where: &Filter{Column: "title", Op: "like", Value: "x"}},
		"two kinds in one node":  {Table: "products", Where: &Filter{Column: "title", Op: OpEq, Value: "x", And: []Filter{{Column: "title", Op: OpEq, Value: "y"}}}},
		"empty node":             {Table: "products", Where: &Filter{}},
		"limit too large":        {Table: "products", Limit: MaxLimit + 1},
		"negative offset":        {Table: "products", Offset: -1},
		"expand a plain column":  {Table: "products", Expand: []string{"title"}},
		"expand without select":  {Table: "products", Select: []string{"title"}, Expand: []string{"category"}},
		"duplicate select":       {Table: "products", Select: []string{"title", "title"}},
		"null needs is_null":     {Table: "products", Where: &Filter{Column: "title", Op: OpEq, Value: nil}},
		"in with too many items": {Table: "products", Where: &Filter{Column: "title", Op: OpIn, Value: make([]any, maxInValues+1)}},
	}
	for name, q := range cases {
		if _, _, err := CompileQuery("app_x", storeSchema(), q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: got %v, want ErrInvalidQuery", name, err)
		}
	}
	deep := Filter{Column: "title", Op: OpEq, Value: "x"}
	for i := 0; i < maxFilterDepth+2; i++ {
		d := deep
		deep = Filter{Not: &d}
	}
	if _, _, err := CompileQuery("app_x", storeSchema(), Query{Table: "products", Where: &deep}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("deeply nested filter: got %v", err)
	}
}

func TestLikePatternsAreEscaped(t *testing.T) {
	got := mustCompile(t, Query{Table: "products", Where: &Filter{Column: "title", Op: OpContains, Value: `50%_off\`}})
	if len(got.Args) != 1 || got.Args[0] != `%50\%\_off\\%` {
		t.Fatalf("wildcards in a search must match literally: %v", got.Args)
	}
}

func TestMutationsRefuseWhatClientsMayNotSet(t *testing.T) {
	s := storeSchema()
	for name, vals := range map[string]map[string]any{
		"owner_id":                  {"owner_id": "someone-else"},
		"id":                        {"id": "00000000-0000-0000-0000-000000000000"},
		"created_at":                {"created_at": "2020-01-01T00:00:00Z"},
		"unknown":                   {"nope": 1},
		"null in a required column": {"title": nil},
	} {
		if _, err := CompileInsert("app_x", s, "products", vals, "u1"); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("insert %s: got %v", name, err)
		}
	}
	if _, err := CompileUpdate("app_x", s, "products", nil, map[string]any{"title": "x"}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("update without a filter: %v", err)
	}
	if _, err := CompileDelete("app_x", s, "products", nil); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("delete without a filter: %v", err)
	}
	if _, err := CompileUpdate("app_x", s, "products", &Filter{Column: "title", Op: OpEq, Value: "x"}, map[string]any{}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("update with no values: %v", err)
	}
}

func TestAccessRulesValidate(t *testing.T) {
	bad := []Access{
		{Read: AccessRule{Mode: "everyone"}},
		{Read: AccessRule{Mode: AccessRoles}},
		{Read: AccessRule{Mode: AccessPublic, Roles: []string{"a"}}},
		{Read: AccessRule{Mode: AccessRoles, Roles: []string{"a'; DROP"}}},
		{Read: AccessRule{Mode: AccessRoles, Roles: []string{"a", "a"}}},
	}
	for i, a := range bad {
		s := Schema{Tables: []Table{{ID: hexID(1), Name: "t", Access: a}}}
		if err := s.Validate(); !errors.Is(err, ErrInvalidSchema) {
			t.Errorf("case %d: got %v", i, err)
		}
	}
}

func TestPolicyStatementsDenyByDefaultAndEscapeRoles(t *testing.T) {
	tb := storeSchema().Tables[1] // products: delete is mode none
	stmts := tb.policyStatements("app_x", tb.Access, "app_x")
	var del string
	for _, st := range stmts {
		if strings.Contains(st, "FOR DELETE") {
			del = st
		}
	}
	if !strings.Contains(del, "(false) OR") || !strings.Contains(del, "app.is_builder") {
		t.Errorf("mode none must admit builders only: %s", del)
	}
	zero := strings.Join((&Table{ID: hexID(9), Name: "z"}).policyStatements("app_x", Access{}, "app_x"), ";")
	if strings.Contains(zero, "app.user_id', true), '') <> '') OR") || strings.Contains(zero, "(true)") {
		t.Errorf("the zero Access must not open anything:\n%s", zero)
	}
	// Role names are quoted literals, validated beforehand.
	if got := (AccessRule{Mode: AccessRoles, Roles: []string{"admin"}}).expr(); !strings.Contains(got, "ARRAY['admin']") {
		t.Errorf("roles: %s", got)
	}
}

// ---- end to end, through the pooled login with row-level security -------------------------

type storeFixture struct {
	migFixture
	schema Schema
}

func newStoreFixture(t *testing.T) storeFixture {
	t.Helper()
	f := newMigFixture(t)
	f.mustApply(t, storeSchema(), 0)
	return storeFixture{migFixture: f, schema: storeSchema()}
}

func (f storeFixture) as(t *testing.T, s Session, fn func(tx *gorm.DB) error) error {
	t.Helper()
	err := WithApp(context.Background(), f.pooled, f.project, s, DefaultVisitorLimits, func(tx *gorm.DB) error {
		if err := fn(tx); err != nil {
			return err
		}
		return nil
	})
	return err
}

func (f storeFixture) insert(t *testing.T, s Session, table string, vals map[string]any) ([]Row, error) {
	t.Helper()
	q, err := CompileInsert(f.migFixture.schema, f.schema, table, vals, s.UserID)
	if err != nil {
		return nil, err
	}
	var rows []Row
	err = f.as(t, s, func(tx *gorm.DB) error {
		var e error
		rows, e = RunMutation(tx, q)
		return e
	})
	return rows, err
}

func (f storeFixture) read(t *testing.T, s Session, q Query) []Row {
	t.Helper()
	var rows []Row
	err := f.as(t, s, func(tx *gorm.DB) error {
		res, e := RunQuery(tx, f.migFixture.schema, f.schema, q)
		rows = res.Rows
		return e
	})
	if err != nil {
		t.Fatalf("read %s as %+v: %v", q.Table, s, err)
	}
	return rows
}

var (
	visitor = Session{}
	alice   = Session{UserID: "alice"}
	bob     = Session{UserID: "bob"}
	admin   = Session{UserID: "ada", Roles: []string{"admin"}}
	builder = Session{UserID: "bld", IsBuilder: true}
)

func TestAccessModesAreEnforcedByTheDatabase(t *testing.T) {
	f := newStoreFixture(t)

	// Only admins create products; a visitor and a plain user are refused by row-level security.
	if _, err := f.insert(t, admin, "products", map[string]any{"title": "Shoe", "price": 100, "status": "live"}); err != nil {
		t.Fatalf("admin insert: %v", err)
	}
	for _, s := range []Session{visitor, alice} {
		if _, err := f.insert(t, s, "products", map[string]any{"title": "Hack"}); sqlState(err) != "42501" {
			t.Errorf("%+v inserted a product, or failed differently: %v", s, err)
		}
	}
	// Public read.
	if rows := f.read(t, visitor, Query{Table: "products"}); len(rows) != 1 || rows[0]["title"] != "Shoe" {
		t.Fatalf("a visitor should read the catalogue: %v", rows)
	}
	// Nobody can delete: mode none.
	del, _ := CompileDelete(f.migFixture.schema, f.schema, "products", &Filter{Column: "title", Op: OpEq, Value: "Shoe"})
	var deleted []Row
	_ = f.as(t, admin, func(tx *gorm.DB) error { var e error; deleted, e = RunMutation(tx, del); return e })
	if len(deleted) != 0 || len(f.read(t, visitor, Query{Table: "products"})) != 1 {
		t.Fatal("a delete with mode none removed a row")
	}
	// The unopened table is private to everyone but builders.
	f.exec(t, `INSERT INTO %s (value) VALUES ('s3cret')`, f.q("secrets"))
	for _, s := range []Session{visitor, alice, admin} {
		if rows := f.read(t, s, Query{Table: "secrets"}); len(rows) != 0 {
			t.Errorf("%+v read a table nobody opened: %v", s, rows)
		}
	}
	if rows := f.read(t, builder, Query{Table: "secrets"}); len(rows) != 1 {
		t.Errorf("a builder should see every row: %v", rows)
	}
}

func TestOwnerAccessSeparatesUsers(t *testing.T) {
	f := newStoreFixture(t)
	if _, err := f.insert(t, visitor, "orders", map[string]any{"note": "anon"}); sqlState(err) != "42501" {
		t.Fatalf("an anonymous visitor placed an order, or failed differently: %v", err)
	}
	a, err := f.insert(t, alice, "orders", map[string]any{"note": "alice's", "total": 500})
	if err != nil || a[0]["owner_id"] != "alice" {
		t.Fatalf("owner_id must come from the session: %v %v", a, err)
	}
	if _, err := f.insert(t, bob, "orders", map[string]any{"note": "bob's"}); err != nil {
		t.Fatal(err)
	}
	if rows := f.read(t, alice, Query{Table: "orders"}); len(rows) != 1 || rows[0]["note"] != "alice's" {
		t.Fatalf("alice should see only her order: %v", rows)
	}
	if rows := f.read(t, visitor, Query{Table: "orders"}); len(rows) != 0 {
		t.Fatalf("a visitor should see no orders: %v", rows)
	}
	// Bob cannot touch Alice's order: the update matches no visible row.
	up, _ := CompileUpdate(f.migFixture.schema, f.schema, "orders", &Filter{Column: "note", Op: OpEq, Value: "alice's"}, map[string]any{"note": "hijacked"})
	var changed []Row
	_ = f.as(t, bob, func(tx *gorm.DB) error { var e error; changed, e = RunMutation(tx, up); return e })
	if len(changed) != 0 {
		t.Fatalf("bob changed alice's order: %v", changed)
	}
	// Alice can edit hers.
	up, _ = CompileUpdate(f.migFixture.schema, f.schema, "orders", &Filter{Column: "note", Op: OpEq, Value: "alice's"}, map[string]any{"note": "edited"})
	_ = f.as(t, alice, func(tx *gorm.DB) error { var e error; changed, e = RunMutation(tx, up); return e })
	if len(changed) != 1 || changed[0]["note"] != "edited" {
		t.Fatalf("alice could not edit her own order: %v", changed)
	}
}

func TestQueriesRunAgainstRealData(t *testing.T) {
	f := newStoreFixture(t)
	f.exec(t, `INSERT INTO %s (title) VALUES ('Shoes')`, f.q("categories"))
	var cat string
	f.admin.Raw(fmt.Sprintf(`SELECT id FROM %s`, f.q("categories"))).Scan(&cat)
	for i, title := range []string{"Red shoe", "Blue shoe", "100% cotton_shirt", "Hat"} {
		if _, err := f.insert(t, admin, "products", map[string]any{"title": title, "price": (i + 1) * 100, "status": "live", "category": cat}); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(rows []Row) string {
		var out []string
		for _, r := range rows {
			out = append(out, fmt.Sprint(r["title"]))
		}
		return strings.Join(out, "|")
	}
	got := f.read(t, visitor, Query{Table: "products", Sort: []Sort{{Column: "price", Desc: true}}, Limit: 2})
	if titles(got) != "Hat|100% cotton_shirt" {
		t.Fatalf("sort and limit: %s", titles(got))
	}
	got = f.read(t, visitor, Query{Table: "products", Where: &Filter{Column: "title", Op: OpContains, Value: "shoe"}, Sort: []Sort{{Column: "title"}}})
	if titles(got) != "Blue shoe|Red shoe" {
		t.Fatalf("contains is case-insensitive: %s", titles(got))
	}
	got = f.read(t, visitor, Query{Table: "products", Where: &Filter{Column: "title", Op: OpContains, Value: "%"}})
	if titles(got) != "100% cotton_shirt" {
		t.Fatalf("a percent sign must match literally, got %s", titles(got))
	}
	got = f.read(t, visitor, Query{Table: "products", Where: &Filter{And: []Filter{
		{Column: "price", Op: OpGte, Value: 200}, {Not: &Filter{Column: "title", Op: OpEq, Value: "Hat"}}}}, Sort: []Sort{{Column: "price"}}})
	if titles(got) != "Blue shoe|100% cotton_shirt" {
		t.Fatalf("and/not: %s", titles(got))
	}
	got = f.read(t, visitor, Query{Table: "products", Select: []string{"title", "category"}, Expand: []string{"category"}, Limit: 1, Sort: []Sort{{Column: "price"}}})
	exp, ok := got[0]["category"].(map[string]any)
	if !ok || exp["title"] != "Shoes" || len(got[0]) != 2 {
		t.Fatalf("expand: %v", got)
	}
	var total *int64
	_ = f.as(t, visitor, func(tx *gorm.DB) error {
		res, e := RunQuery(tx, f.migFixture.schema, f.schema, Query{Table: "products", Limit: 1, CountTotal: true})
		total = res.Total
		return e
	})
	if total == nil || *total != 4 {
		t.Fatalf("count ignores the limit: %v", total)
	}
	// Money survives a round trip as an exact number, not a float.
	if got := f.read(t, visitor, Query{Table: "products", Where: &Filter{Column: "price", Op: OpEq, Value: 400}}); len(got) != 1 || fmt.Sprint(got[0]["price"]) != "400" {
		t.Fatalf("money: %v", got)
	}
}

func TestChangingAccessRewritesThePolicies(t *testing.T) {
	f := newStoreFixture(t)
	if _, err := f.insert(t, alice, "products", map[string]any{"title": "x"}); sqlState(err) != "42501" {
		t.Fatalf("setup: %v", err)
	}
	opened := storeSchema()
	opened.Tables[1].Access.Create = AccessRule{Mode: AccessAuthenticated}
	res, err := f.apply(t, opened, 1, false)
	if err != nil || res.Plan.Highest != ClassSafe {
		t.Fatalf("widening access should be a safe change: %+v %v", res, err)
	}
	if _, err := f.insert(t, alice, "products", map[string]any{"title": "x"}); err != nil {
		t.Fatalf("after opening creation to signed-in users: %v", err)
	}
	if _, err := f.insert(t, visitor, "products", map[string]any{"title": "y"}); sqlState(err) != "42501" {
		t.Fatalf("visitors must still be refused: %v", err)
	}
	// Closing it again removes the policy.
	closed := storeSchema()
	if _, err := f.apply(t, closed, 2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.insert(t, alice, "products", map[string]any{"title": "z"}); sqlState(err) != "42501" {
		t.Fatalf("access was not tightened: %v", err)
	}
}

// expand reads the linked row as the same role, so the linked table's own rules apply: a visitor
// who may read products must not learn what is in a table they may not read by expanding a link.
func TestExpandDoesNotRevealRowsOfAClosedTable(t *testing.T) {
	f := newMigFixture(t)
	closed := storeSchema()
	closed.Tables[0].Access = Access{} // categories: nobody but builders
	f.mustApply(t, closed, 0)
	sf := storeFixture{migFixture: f, schema: closed}

	cat, err := sf.insert(t, builder, "categories", map[string]any{"title": "Internal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sf.insert(t, builder, "products", map[string]any{"title": "Shoe", "category": cat[0]["id"]}); err != nil {
		t.Fatal(err)
	}
	q := Query{Table: "products", Select: []string{"title", "category"}, Expand: []string{"category"}}
	if got := sf.read(t, builder, q); got[0]["category"] == nil {
		t.Fatalf("a builder should see the linked row: %v", got)
	}
	got := sf.read(t, visitor, q)
	if len(got) != 1 || got[0]["category"] != nil {
		t.Fatalf("a visitor expanded a link into a table they cannot read: %v", got)
	}
}

// Shops need both: a customer sees their own orders, and staff see all of them.
func TestOwnerOrRolesLetsOwnersAndStaffIn(t *testing.T) {
	f := newMigFixture(t)
	s := storeSchema()
	s.Tables[2].Access.Read = AccessRule{Mode: AccessOwnerOrRoles, Roles: []string{"staff"}}
	f.mustApply(t, s, 0)
	sf := storeFixture{migFixture: f, schema: s}
	for _, who := range []Session{alice, bob} {
		if _, err := sf.insert(t, who, "orders", map[string]any{"note": who.UserID + "'s"}); err != nil {
			t.Fatal(err)
		}
	}
	staff := Session{UserID: "sam", Roles: []string{"staff"}}
	other := Session{UserID: "ot", Roles: []string{"intern"}}
	if rows := sf.read(t, alice, Query{Table: "orders"}); len(rows) != 1 || rows[0]["note"] != "alice's" {
		t.Fatalf("an owner sees only their own: %v", rows)
	}
	if rows := sf.read(t, staff, Query{Table: "orders"}); len(rows) != 2 {
		t.Fatalf("staff see every order: %v", rows)
	}
	for _, who := range []Session{visitor, other} {
		if rows := sf.read(t, who, Query{Table: "orders"}); len(rows) != 0 {
			t.Fatalf("%+v must see nothing: %v", who, rows)
		}
	}
}

func TestOwnerOrRolesValidates(t *testing.T) {
	bad := AccessRule{Mode: AccessOwnerOrRoles}
	s := Schema{Tables: []Table{{ID: hexID(1), Name: "t", Access: Access{Read: bad}}}}
	if err := s.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("owner_or_roles without roles must be rejected, got %v", err)
	}
}

// An insert returns the new row, and PostgreSQL only returns rows the role may read. So a table
// that anyone may add to but only owners may read refuses an anonymous insert: there is no owner
// to read the row back. Guest checkout therefore needs a different mechanism (a server action),
// and this test keeps the limitation visible instead of surprising someone later.
func TestAnonymousInsertNeedsToBeAbleToReadTheRowBack(t *testing.T) {
	f := newMigFixture(t)
	s := storeSchema()
	s.Tables[2].Access.Create = AccessRule{Mode: AccessPublic}
	f.mustApply(t, s, 0)
	sf := storeFixture{migFixture: f, schema: s}
	if _, err := sf.insert(t, visitor, "orders", map[string]any{"note": "guest"}); !errors.Is(Classify(err), ErrNotPermitted) {
		t.Fatalf("expected the anonymous insert to be refused, got %v", err)
	}
	if _, err := sf.insert(t, alice, "orders", map[string]any{"note": "signed in"}); err != nil {
		t.Fatalf("a signed-in user can read their own row back: %v", err)
	}
}
