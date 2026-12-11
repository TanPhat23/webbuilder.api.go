package editor

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"my-go-app/internal/models"
	"my-go-app/pkg/utils"
)

var errElementBoom = errors.New("element boom")

const elementSelect = `FROM "public"."Element"`

var elementCols = []string{"Id", "Type", "PageId", "ParentId", "Order"}

func elementNew(db *gorm.DB) *gormElementRepository { return &gormElementRepository{db: db} }

func elementArg(f *fakeDB, want any) bool {
	for _, q := range f.args {
		for _, a := range q {
			if a.Value == want {
				return true
			}
		}
	}
	return false
}

func elementStrPtr(s string) *string { return &s }

func assertElementErrIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("want error %v, got %v", want, err)
	}
}

func assertElementNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestElementValidationErrors(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(*gormElementRepository) error{
		"projectID is required": func(r *gormElementRepository) error { _, err := r.List(ctx, ""); return err },
		"elementID is required": func(r *gormElementRepository) error { _, err := r.GetByID(ctx, ""); return err },
		"elementID is required (relations)": func(r *gormElementRepository) error {
			_, err := r.GetWithRelations(ctx, "")
			return err
		},
		"pageID is required": func(r *gormElementRepository) error { _, err := r.ListByPage(ctx, ""); return err },
		"projectID is required (page ids)": func(r *gormElementRepository) error {
			_, err := r.ListByPageIDs(ctx, "", []string{"p"})
			return err
		},
		"pageIDs is required":  func(r *gormElementRepository) error { _, err := r.ListByPageIDs(ctx, "p", nil); return err },
		"parentID is required": func(r *gormElementRepository) error { _, err := r.ListChildren(ctx, ""); return err },
		"projectID is required (roots)": func(r *gormElementRepository) error {
			_, err := r.ListRoots(ctx, "")
			return err
		},
		"element cannot be nil":          func(r *gormElementRepository) error { return r.Create(ctx, nil) },
		"type is required":               func(r *gormElementRepository) error { return r.Create(ctx, &models.Element{}) },
		"element cannot be nil (update)": func(r *gormElementRepository) error { return r.Update(ctx, nil) },
		"element ID is required":         func(r *gormElementRepository) error { return r.Update(ctx, &models.Element{}) },
		"elementID is required (workflows)": func(r *gormElementRepository) error {
			return r.UpdateEventWorkflows(ctx, "", []byte("[]"))
		},
		"elementID is required (delete)":  func(r *gormElementRepository) error { return r.Delete(ctx, "") },
		"pageID is required (delete)":     func(r *gormElementRepository) error { return r.DeleteByPage(ctx, "") },
		"projectID is required (delete)":  func(r *gormElementRepository) error { return r.DeleteByProject(ctx, "") },
		"projectID is required (count)":   func(r *gormElementRepository) error { _, err := r.CountByProject(ctx, ""); return err },
		"projectID is required (replace)": func(r *gormElementRepository) error { return r.Replace(ctx, "", nil) },
	}
	for want, call := range cases {
		db, f := newFakeDB(t)
		err := call(elementNew(db))
		if err == nil || !strings.HasPrefix(want, err.Error()) {
			t.Errorf("want error %q, got %v", want, err)
		}
		if f.queryCount() != 0 || f.begins != 0 {
			t.Errorf("%s: validation must not touch the database", want)
		}
	}
}

func TestElementProjectMutexIsPerProject(t *testing.T) {
	r := elementNew(nil)
	if r.getProjectMutex("a") != r.getProjectMutex("a") {
		t.Error("same project must share a mutex")
	}
	if r.getProjectMutex("a") == r.getProjectMutex("b") {
		t.Error("different projects must not share a mutex")
	}
}

func TestElementGetElementsWholeProjectAndPageFilter(t *testing.T) {
	ctx := context.Background()
	rows := [][]driver.Value{
		{"root", "Frame", "pg1", nil, int64(1)},
		{"child", "Text", "pg1", "root", int64(2)},
	}
	db, f := newFakeDB(t)
	f.on(elementSelect, elementCols, rows...)
	got, err := elementNew(db).List(ctx, "proj")
	assertElementNoErr(t, err)
	assertElementTreeRootWithChild(t, got, "root")
	if f.sawQuery(`"Element"."PageId" = $2`) || !f.sawQuery(`"ProjectId" = $1`, `"DeletedAt" IS NULL`) || !elementArg(f, "proj") {
		t.Errorf("query %q", f.queries[0])
	}

	dbPage, fPage := newFakeDB(t)
	fPage.on(elementSelect, elementCols, rows[0])
	_, err = elementNew(dbPage).List(ctx, "proj", "pg1")
	assertElementNoErr(t, err)
	if !fPage.sawQuery(`"Element"."PageId" = $2`) || !elementArg(fPage, "pg1") {
		t.Errorf("page filter missing: %q", fPage.queries[0])
	}
}

func TestElementGetElementsEdgeCases(t *testing.T) {
	ctx := context.Background()
	dbEmptyPage, fEmptyPage := newFakeDB(t)
	_, err := elementNew(dbEmptyPage).List(ctx, "proj", "")
	assertElementNoErr(t, err)
	if fEmptyPage.sawQuery(`"Element"."PageId" = $2`) {
		t.Error("empty page id must not filter")
	}

	dbNone, _ := newFakeDB(t)
	got, err := elementNew(dbNone).List(ctx, "proj")
	assertElementNoErr(t, err)
	if got == nil || len(got) != 0 {
		t.Errorf("got %#v", got)
	}

	dbErr, fErr := newFakeDB(t)
	fErr.onErr("SELECT", errElementBoom)
	_, err = elementNew(dbErr).List(ctx, "proj")
	assertElementErrIs(t, err, errElementBoom)
}

func assertElementTreeRootWithChild(t *testing.T, got []models.EditorElement, rootID string) {
	t.Helper()
	if len(got) != 1 || got[0].GetElement().Id != rootID {
		t.Fatalf("want single root %q, got %+v", rootID, got)
	}
	if len(utils.EditorElementChildren(got[0])) != 1 {
		t.Fatalf("root should carry one child")
	}
}

func TestElementGetByIDAndRelations(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.on(elementSelect, elementCols, []driver.Value{"e1", "Text", "pg1", nil, int64(1)})
	repo := elementNew(db)
	got, err := repo.GetByID(ctx, "e1")
	assertElementNoErr(t, err)
	if got.Id != "e1" || got.PageId == nil || *got.PageId != "pg1" {
		t.Errorf("GetByID: %+v", got)
	}
	rel, err := repo.GetWithRelations(ctx, "e1")
	assertElementNoErr(t, err)
	if rel.Id != "e1" {
		t.Errorf("GetWithRelations: %+v", rel)
	}
}

func TestElementGetByIDAndRelationsErrors(t *testing.T) {
	ctx := context.Background()
	empty, _ := newFakeDB(t)
	er := elementNew(empty)
	_, err := er.GetByID(ctx, "x")
	assertElementErrIs(t, err, ErrElementNotFound)
	_, err = er.GetWithRelations(ctx, "x")
	assertElementErrIs(t, err, ErrElementNotFound)

	bad, fb := newFakeDB(t)
	fb.onErr("SELECT", errElementBoom)
	br := elementNew(bad)
	_, err = br.GetByID(ctx, "x")
	assertElementErrIs(t, err, errElementBoom)
	if errors.Is(err, ErrElementNotFound) {
		t.Errorf("unexpected ErrElementNotFound: %v", err)
	}
	_, err = br.GetWithRelations(ctx, "x")
	assertElementErrIs(t, err, errElementBoom)
}

func TestElementListQueries(t *testing.T) {
	ctx := context.Background()
	two := [][]driver.Value{
		{"e1", "Text", "pg1", nil, int64(1)},
		{"e2", "Text", "pg1", nil, int64(2)},
	}
	cases := []struct {
		call     func(*gormElementRepository) ([]models.Element, error)
		fragment string
		arg      any
	}{
		{func(r *gormElementRepository) ([]models.Element, error) { return r.ListByPage(ctx, "pg1") }, `"PageId" =`, "pg1"},
		{func(r *gormElementRepository) ([]models.Element, error) { return r.ListChildren(ctx, "parent") }, `"ParentId" =`, "parent"},
		{func(r *gormElementRepository) ([]models.Element, error) { return r.ListRoots(ctx, "proj") }, `"ParentId" IS NULL`, "proj"},
		{func(r *gormElementRepository) ([]models.Element, error) { return r.ListByIDs(ctx, []string{"e1", "e2"}) }, `"Id" IN`, "e2"},
	}
	for _, tc := range cases {
		db, f := newFakeDB(t)
		f.on(elementSelect, elementCols, two...)
		got, err := tc.call(elementNew(db))
		assertElementNoErr(t, err)
		if len(got) != 2 || got[0].Id != "e1" || got[1].Id != "e2" {
			t.Fatalf("got %+v", got)
		}
		if !f.sawQuery(tc.fragment) || !elementArg(f, tc.arg) {
			t.Errorf("query %q args %v", f.queries[0], f.args[0])
		}
		bad, fb := newFakeDB(t)
		fb.onErr("SELECT", errElementBoom)
		_, err = tc.call(elementNew(bad))
		assertElementErrIs(t, err, errElementBoom)
	}
}

func TestElementGetElementsByIDsEmpty(t *testing.T) {
	db, f := newFakeDB(t)
	got, err := elementNew(db).ListByIDs(context.Background(), nil)
	assertElementNoErr(t, err)
	if got == nil || len(got) != 0 || f.queryCount() != 0 {
		t.Errorf("got %#v, queries %d", got, f.queryCount())
	}
}

func TestElementGetElementsByPageIds(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.on(elementSelect, elementCols,
		[]driver.Value{"root", "Frame", "pg1", nil, int64(1)},
		[]driver.Value{"child", "Text", "pg1", "root", int64(2)})
	got, err := elementNew(db).ListByPageIDs(ctx, "proj", []string{"pg1", "pg2"})
	assertElementNoErr(t, err)
	assertElementTreeRootWithChild(t, got, "root")
	if !f.sawQuery(`"ProjectId" =`, `"DeletedAt" IS NULL`) || !elementArg(f, "proj") || !elementArg(f, "pg2") {
		t.Errorf("query %q args %v", f.queries[0], f.args[0])
	}

	emptyDB, _ := newFakeDB(t)
	emptyGot, err := elementNew(emptyDB).ListByPageIDs(ctx, "proj", []string{"pg1"})
	assertElementNoErr(t, err)
	if emptyGot == nil || len(emptyGot) != 0 {
		t.Errorf("got %#v", emptyGot)
	}

	bad, fb := newFakeDB(t)
	fb.onErr("SELECT", errElementBoom)
	_, err = elementNew(bad).ListByPageIDs(ctx, "proj", []string{"pg1"})
	assertElementErrIs(t, err, errElementBoom)
}

func TestElementCreate(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.onExec("INSERT INTO", 1)
	e := &models.Element{Type: "Text"}
	assertElementNoErr(t, elementNew(db).Create(ctx, e))
	if e.Id == "" || !f.sawQuery("INSERT INTO", "Element") || !elementArg(f, e.Id) {
		t.Errorf("id=%q queries=%v", e.Id, f.queries)
	}

	dbKeep, _ := newFakeDB(t)
	kept := &models.Element{Id: "mine", Type: "Text"}
	assertElementNoErr(t, elementNew(dbKeep).Create(ctx, kept))
	if kept.Id != "mine" {
		t.Errorf("id=%q", kept.Id)
	}

	bad, fb := newFakeDB(t)
	fb.onErr("INSERT INTO", errElementBoom)
	assertElementErrIs(t, elementNew(bad).Create(ctx, &models.Element{Type: "Text"}), errElementBoom)
}

func TestElementUpdate(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.onExec("UPDATE", 1)
	err := elementNew(db).Update(ctx, &models.Element{Id: "e1", Type: "Text", Content: elementStrPtr("hello")})
	assertElementNoErr(t, err)
	if !f.sawQuery("UPDATE", "Element", `"Id" =`) || !elementArg(f, "hello") {
		t.Errorf("query %q", f.lastQuery())
	}

	miss, _ := newFakeDB(t)
	assertElementErrIs(t, elementNew(miss).Update(ctx, &models.Element{Id: "e1", Type: "Text"}), ErrElementNotFound)

	bad, fb := newFakeDB(t)
	fb.onErr("UPDATE", errElementBoom)
	assertElementErrIs(t, elementNew(bad).Update(ctx, &models.Element{Id: "e1", Type: "Text"}), errElementBoom)
}

func TestElementUpdateEventWorkflows(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.onExec("UPDATE", 1)
	assertElementNoErr(t, elementNew(db).UpdateEventWorkflows(ctx, "e1", []byte(`[{"a":1}]`)))
	if !f.sawQuery("UPDATE", `"EventWorkflows"`) {
		t.Errorf("query %q", f.lastQuery())
	}

	miss, _ := newFakeDB(t)
	assertElementErrIs(t, elementNew(miss).UpdateEventWorkflows(ctx, "e1", nil), ErrElementNotFound)

	bad, fb := newFakeDB(t)
	fb.onErr("UPDATE", errElementBoom)
	assertElementErrIs(t, elementNew(bad).UpdateEventWorkflows(ctx, "e1", nil), errElementBoom)
}

func TestElementDeleteByID(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.onExec("DELETE FROM", 1)
	assertElementNoErr(t, elementNew(db).Delete(ctx, "e1"))
	if !f.sawQuery("DELETE FROM", `"Id" =`) {
		t.Errorf("query %q", f.lastQuery())
	}

	empty, _ := newFakeDB(t)
	assertElementErrIs(t, elementNew(empty).Delete(ctx, "e1"), ErrElementNotFound)

	bad, fb := newFakeDB(t)
	fb.onErr("DELETE FROM", errElementBoom)
	assertElementErrIs(t, elementNew(bad).Delete(ctx, "e1"), errElementBoom)
}

func TestElementDeletesByPageAndProject(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	assertElementNoErr(t, elementNew(db).DeleteByPage(ctx, "pg1"))
	if !f.sawQuery("DELETE FROM", `"PageId" =`) {
		t.Errorf("query %q", f.lastQuery())
	}
	badPage, fbPage := newFakeDB(t)
	fbPage.onErr("DELETE FROM", errElementBoom)
	assertElementErrIs(t, elementNew(badPage).DeleteByPage(ctx, "pg1"), errElementBoom)

	dbProj, fProj := newFakeDB(t)
	fProj.onExec("DELETE FROM", 5)
	assertElementNoErr(t, elementNew(dbProj).DeleteByProject(ctx, "proj"))
	if !fProj.sawQuery("DELETE FROM", "Element") || !elementArg(fProj, "proj") {
		t.Errorf("query %q", fProj.lastQuery())
	}
	badProj, fbProj := newFakeDB(t)
	fbProj.onErr("DELETE", errElementBoom)
	assertElementErrIs(t, elementNew(badProj).DeleteByProject(ctx, "proj"), errElementBoom)
}

func TestElementCountByProject(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.on("count(*)", []string{"count"}, []driver.Value{int64(12)})
	n, err := elementNew(db).CountByProject(ctx, "proj")
	assertElementNoErr(t, err)
	if n != 12 || !elementArg(f, "proj") {
		t.Errorf("count=%d args=%v", n, f.args)
	}
	bad, fb := newFakeDB(t)
	fb.onErr("count(*)", errElementBoom)
	n, err = elementNew(bad).CountByProject(ctx, "proj")
	if n != 0 {
		t.Errorf("want 0 count, got %d", n)
	}
	assertElementErrIs(t, err, errElementBoom)
}

func TestElementReplaceElementsTree(t *testing.T) {
	ctx := context.Background()
	page := elementStrPtr("pg1")
	db, f := newFakeDB(t)
	f.onExec("DELETE FROM", 2)
	f.onExec("INSERT INTO", 2)
	roots := []models.EditorElement{
		&models.Element{Id: "a", Type: "Text", PageId: page},
		&models.Element{Id: "b", Type: "Text", PageId: page},
	}
	assertElementNoErr(t, elementNew(db).Replace(ctx, "proj", roots))
	if f.begins != 1 || f.commits != 1 || f.aborts != 0 {
		t.Errorf("tx begins=%d commits=%d aborts=%d", f.begins, f.commits, f.aborts)
	}
	del, ins := findDeleteAndInsertIndices(f.queries)
	if del < 0 || ins < 0 || del > ins || !elementArg(f, "proj") {
		t.Fatalf("delete must precede insert: %v", f.queries)
	}
	assertInsertedElementArgs(t, f, ins)
}

func findDeleteAndInsertIndices(queries []string) (int, int) {
	del, ins := -1, -1
	for i, q := range queries {
		if strings.HasPrefix(q, "DELETE FROM") && del < 0 {
			del = i
		}
		if strings.HasPrefix(q, "INSERT INTO") && ins < 0 {
			ins = i
		}
	}
	return del, ins
}

func assertInsertedElementArgs(t *testing.T, f *fakeDB, ins int) {
	t.Helper()
	inserted := map[any]bool{}
	for _, a := range f.args[ins] {
		inserted[a.Value] = true
	}
	if !inserted["a"] || !inserted["b"] {
		t.Errorf("both elements should be inserted: %v", f.args[ins])
	}
	if strings.Contains(f.queries[ins], "EventWorkflows") {
		t.Errorf("EventWorkflows must be omitted from the insert: %q", f.queries[ins])
	}
}

func TestElementReplaceElementsEmptyAndRollbacks(t *testing.T) {
	ctx := context.Background()
	db, f := newFakeDB(t)
	f.onExec("DELETE FROM", 3)
	assertElementNoErr(t, elementNew(db).Replace(ctx, "proj", nil))
	if f.sawQuery("INSERT INTO") || f.commits != 1 {
		t.Errorf("queries=%v commits=%d", f.queries, f.commits)
	}

	dbDel, fDel := newFakeDB(t)
	fDel.onErr("DELETE FROM", errElementBoom)
	err := elementNew(dbDel).Replace(ctx, "proj", []models.EditorElement{&models.Element{Id: "a", Type: "Text"}})
	assertElementErrIs(t, err, errElementBoom)
	if fDel.commits != 0 || fDel.aborts != 1 || fDel.sawQuery("INSERT INTO") {
		t.Errorf("commits=%d aborts=%d queries=%v", fDel.commits, fDel.aborts, fDel.queries)
	}

	dbIns, fIns := newFakeDB(t)
	fIns.onErr("INSERT INTO", errElementBoom)
	err = elementNew(dbIns).Replace(ctx, "proj", []models.EditorElement{&models.Element{Id: "a", Type: "Text"}})
	assertElementErrIs(t, err, errElementBoom)
	if fIns.commits != 0 || fIns.aborts != 1 {
		t.Errorf("commits=%d aborts=%d", fIns.commits, fIns.aborts)
	}
}

func TestElementReplaceElementsUnconvertibleChild(t *testing.T) {
	db, f := newFakeDB(t)
	bad := &utils.ElementWithChildren{Element: &models.Element{Id: "root", Type: "Frame"}, Elements: []any{make(chan int)}}
	err := elementNew(db).Replace(context.Background(), "proj", []models.EditorElement{bad})
	if err == nil || !strings.Contains(err.Error(), "failed to convert child element") {
		t.Errorf("err = %v", err)
	}
	if f.sawQuery("INSERT INTO") || f.commits != 0 {
		t.Errorf("nothing may be inserted: %v", f.queries)
	}
}

func TestElementFlattenSkipsNilAndNormalisesParents(t *testing.T) {
	var typedNil *models.Element
	empty := ""
	roots := []models.EditorElement{
		nil,
		typedNil,
		&models.Element{Id: "a", Type: "Text", ParentId: &empty},
	}
	got, err := elementNew(nil).flattenElementsForInsert(context.Background(), nil, roots, "proj")
	assertElementNoErr(t, err)
	if len(got) != 1 || got[0].Id != "a" || got[0].ParentId != nil {
		t.Fatalf("got %+v", got)
	}
	if got[0].Order != 1 || got[0].OrderKey == nil {
		t.Errorf("order not assigned: %+v", got[0])
	}
}

func TestElementFlattenReportsChildConversionError(t *testing.T) {
	bad := &utils.ElementWithChildren{Element: &models.Element{Id: "root", Type: "Frame"}, Elements: []any{make(chan int)}}
	_, err := elementNew(nil).flattenElementsForInsert(context.Background(), nil, []models.EditorElement{bad}, "proj")
	if err == nil || !strings.Contains(err.Error(), "failed to convert child element") {
		t.Errorf("err = %v", err)
	}
}

func TestElementProjectQueriesDoNotSelectPageColumns(t *testing.T) {
	ctx := context.Background()
	rows := [][]driver.Value{{"e1", "Text", "pg1", nil, int64(1)}}
	cases := map[string]struct {
		call      func(*gormElementRepository) error
		fragments []string
		args      []any
	}{
		"List": {
			call:      func(r *gormElementRepository) error { _, err := r.List(ctx, "proj"); return err },
			fragments: []string{`"ProjectId" =`, `"DeletedAt" IS NULL`},
			args:      []any{"proj"},
		},
		"List with page": {
			call:      func(r *gormElementRepository) error { _, err := r.List(ctx, "proj", "pg1"); return err },
			fragments: []string{`"ProjectId" =`, `"PageId" =`, `"DeletedAt" IS NULL`},
			args:      []any{"proj", "pg1"},
		},
		"ListRoots": {
			call:      func(r *gormElementRepository) error { _, err := r.ListRoots(ctx, "proj"); return err },
			fragments: []string{`"ProjectId" =`, `"ParentId" IS NULL`},
			args:      []any{"proj"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db, f := newFakeDB(t)
			f.on(elementSelect, elementCols, rows...)
			assertElementNoErr(t, tc.call(elementNew(db)))
			if f.queryCount() == 0 {
				t.Fatal("no query ran")
			}
			q := f.queries[0]
			if strings.Contains(q, `"Page__`) {
				t.Errorf("query selects Page columns: %s", q)
			}
			for _, frag := range tc.fragments {
				if !strings.Contains(q, frag) {
					t.Errorf("query lacks %s: %s", frag, q)
				}
			}
			for _, a := range tc.args {
				if !elementArg(f, a) {
					t.Errorf("arg %v not bound: %v", a, f.args[0])
				}
			}
		})
	}
}

type emptyConnector struct{}
type emptyConn struct{}
type emptyRows struct{}

func (emptyConnector) Connect(context.Context) (driver.Conn, error) { return emptyConn{}, nil }
func (emptyConnector) Driver() driver.Driver                        { return emptyDriver{} }

type emptyDriver struct{}

func (emptyDriver) Open(string) (driver.Conn, error)  { return emptyConn{}, nil }
func (emptyConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (emptyConn) Close() error                        { return nil }
func (emptyConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (emptyConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return emptyRows{}, nil
}
func (emptyRows) Columns() []string         { return []string{"ParentId", "max_order"} }
func (emptyRows) Close() error              { return nil }
func (emptyRows) Next([]driver.Value) error { return io.EOF }

func TestReplaceOrderingNormalizesEachSiblingGroup(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(emptyConnector{})}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []map[string]any{
		{"id": "a", "type": "Frame", "pageId": "p1", "orderKey": "a0", "elements": []any{
			map[string]any{"id": "c", "type": "Text", "pageId": "p1", "orderKey": "a1"},
			map[string]any{"id": "d", "type": "Text", "pageId": "p1", "orderKey": "a0"},
		}},
		{"id": "x", "type": "Text", "pageId": "p2"},
		{"id": "b", "type": "Text", "pageId": "p1", "orderKey": "a1"},
		{"id": "y", "type": "Text", "pageId": "p2"},
	}
	var roots []models.EditorElement
	for _, input := range inputs {
		element, err := utils.ConvertToEditorElement(input)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, element)
	}
	got, err := (&gormElementRepository{}).flattenElementsForInsert(context.Background(), db, roots, "project")
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]models.Element)
	for _, element := range got {
		byID[element.Id] = element
	}
	for _, pair := range [][2]string{{"a", "b"}, {"x", "y"}, {"c", "d"}} {
		first, second := byID[pair[0]], byID[pair[1]]
		if first.Order != 1 || second.Order != 2 || first.OrderKey == nil || second.OrderKey == nil || strings.Compare(*first.OrderKey, *second.OrderKey) >= 0 {
			t.Errorf("siblings %s, %s not ordered by array position: %+v %+v", pair[0], pair[1], first, second)
		}
	}
	if byID["a"].OrderKey == nil || *byID["a"].OrderKey != "a0" || byID["b"].OrderKey == nil || *byID["b"].OrderKey != "a1" {
		t.Error("valid existing keys should be preserved")
	}
}

func TestReplaceOrderingRegeneratesDuplicateAndInvalidKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{name: "duplicate", keys: []string{"a0", "a0"}},
		{name: "invalid", keys: []string{"a0", "not-a-key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pageID := "page"
			roots := []models.EditorElement{
				&models.Element{Id: "first", Type: "Text", PageId: &pageID, OrderKey: &tc.keys[0]},
				&models.Element{Id: "second", Type: "Text", PageId: &pageID, OrderKey: &tc.keys[1]},
			}
			got, err := (&gormElementRepository{}).flattenElementsForInsert(context.Background(), nil, roots, "project")
			if err != nil {
				t.Fatal(err)
			}
			if got[0].OrderKey == nil || got[1].OrderKey == nil || *got[0].OrderKey >= *got[1].OrderKey {
				t.Fatalf("expected ordered distinct keys, got %+v", got)
			}
		})
	}
}

func TestFlattenGeneratesMissingIDsAndPreservesSuppliedIDs(t *testing.T) {
	legacy := uuid.NewString()
	current := uuid.Must(uuid.NewV7()).String()
	roots := []models.EditorElement{
		&models.Element{Id: legacy, Type: "Text"},
		&models.Element{Id: current, Type: "Text"},
		&models.Element{Type: "Text"},
	}
	got, err := (&gormElementRepository{}).flattenElementsForInsert(context.Background(), nil, roots, "project")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Id != legacy || got[1].Id != current {
		t.Fatalf("supplied IDs changed: %+v", got)
	}
	id, err := uuid.Parse(got[2].Id)
	if err != nil || id.Version() != 7 {
		t.Fatalf("expected generated v7 ID, got %q: %v", got[2].Id, err)
	}
}

func TestFlattenGeneratesNestedIDsAndParentReferences(t *testing.T) {
	root, err := utils.ConvertToEditorElement(map[string]any{"type": "Frame", "pageId": "page", "elements": []any{map[string]any{"type": "Text", "pageId": "page"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := (&gormElementRepository{}).flattenElementsForInsert(context.Background(), nil, []models.EditorElement{root}, "project")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected parent and child, got %d", len(got))
	}
	for _, e := range got {
		id, err := uuid.Parse(e.Id)
		if err != nil || id.Version() != 7 {
			t.Fatalf("expected v7 ID, got %q: %v", e.Id, err)
		}
	}
	if got[1].ParentId == nil || *got[1].ParentId != got[0].Id {
		t.Fatalf("wrong parent reference: %+v", got[1])
	}
}
