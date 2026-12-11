package appdata

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Class is how risky a migration step is (design document, D7).
type Class int

const (
	// ClassSafe steps need no checks: new objects, renames, loosening a constraint.
	ClassSafe Class = iota
	// ClassGuarded steps could fail on existing data, so a pre-check runs first, or they rewrite
	// a table and hold a strong lock while they do.
	ClassGuarded
	// ClassDestructive steps remove something a user can see. Nothing is dropped: it is moved to
	// a _trash_ name and purged later.
	ClassDestructive
)

func (c Class) String() string {
	switch c {
	case ClassSafe:
		return "safe"
	case ClassGuarded:
		return "guarded"
	case ClassDestructive:
		return "destructive"
	}
	return "unknown"
}

// Check is a read-only query that must return zero. A non-zero count blocks the step.
type Check struct {
	SQL     string
	Message string
}

// Step is one unit of a migration.
type Step struct {
	Class       Class
	Kind        string
	Description string
	SQL         []string
	Check       *Check
	// AffectedRows is filled in by Plan for destructive steps, so the user sees what they are
	// about to hide.
	AffectedRows *int64
	countSQL     string // read-only query behind AffectedRows
}

// ErrUnsupportedChange is returned for a schema edit the layer cannot apply safely yet.
var ErrUnsupportedChange = errors.New("appdata: unsupported schema change")

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupportedChange, fmt.Sprintf(format, args...))
}

// Diff validates desired and returns the steps that turn current into it, in an order that
// can be applied in one transaction. schema is the app's generated schema name and now stamps
// trashed objects. current must be a schema that Diff produced steps for earlier (or empty).
func Diff(schema string, current, desired Schema, now time.Time) ([]Step, error) {
	if _, err := quoteGenerated(schema); err != nil {
		return nil, err
	}
	if err := desired.Validate(); err != nil {
		return nil, err
	}
	d := differ{schema: schema, cur: current, want: desired, stamp: strconv.FormatInt(now.Unix(), 10)}
	return d.run()
}

type differ struct {
	schema string
	cur    Schema
	want   Schema
	stamp  string
	steps  []Step
}

func (d *differ) add(s Step) { d.steps = append(d.steps, s) }

func (d *differ) trashName(name string) string { return "_trash_" + d.stamp + "_" + name }

func (d *differ) run() ([]Step, error) {
	// 1. Renamed tables come first, so every later statement can use the new name.
	for i := range d.want.Tables {
		w := &d.want.Tables[i]
		c := d.cur.tableByID(w.ID)
		if c != nil && c.Name != w.Name {
			d.add(Step{Class: ClassSafe, Kind: "rename_table", Description: fmt.Sprintf("Rename table %s to %s", c.Name, w.Name),
				SQL: []string{fmt.Sprintf("ALTER TABLE %s RENAME TO %s", qualified(d.schema, c.Name), ident(w.Name))}})
		}
	}
	// 2. New tables, without foreign keys.
	for i := range d.want.Tables {
		w := &d.want.Tables[i]
		if d.cur.tableByID(w.ID) == nil {
			d.add(Step{Class: ClassSafe, Kind: "create_table", Description: "Create table " + w.Name,
				SQL: append(w.createTable(d.schema), w.policyStatements(d.schema, w.Access, d.schema)...)})
		}
	}
	// 3. Changes to existing tables.
	for i := range d.want.Tables {
		w := &d.want.Tables[i]
		if c := d.cur.tableByID(w.ID); c != nil {
			if err := d.alterTable(c, w); err != nil {
				return nil, err
			}
		}
	}
	// 4. Foreign keys and indexes of new tables, now that every table exists.
	for i := range d.want.Tables {
		w := &d.want.Tables[i]
		if d.cur.tableByID(w.ID) != nil {
			continue
		}
		for j := range w.Columns {
			col := &w.Columns[j]
			if col.Type == TypeRelation {
				d.add(Step{Class: ClassSafe, Kind: "add_relation", Description: fmt.Sprintf("Link %s.%s to %s", w.Name, col.Name, d.want.tableByID(col.Config.Target).Name),
					SQL: col.foreignKeyStatements(d.schema, w.Name, d.want.tableByID(col.Config.Target).Name)})
			}
		}
		for _, ix := range w.Indexes {
			d.addIndex(w, ix)
		}
	}
	// 5. Removed columns, then removed tables (so a table's inbound foreign keys are gone first).
	for i := range d.cur.Tables {
		c := &d.cur.Tables[i]
		w := d.want.tableByID(c.ID)
		if w == nil {
			continue
		}
		for j := range c.Columns {
			if w.columnByID(c.Columns[j].ID) == nil {
				d.trashColumn(w.Name, &c.Columns[j])
			}
		}
	}
	for i := range d.cur.Tables {
		c := &d.cur.Tables[i]
		if d.want.tableByID(c.ID) == nil {
			d.trashTable(c)
		}
	}
	return d.steps, nil
}

func (d *differ) addIndex(t *Table, ix Index) {
	s := Step{Class: ClassSafe, Kind: "create_index", Description: fmt.Sprintf("Add %sindex on %s", map[bool]string{true: "unique ", false: ""}[ix.Unique], t.Name),
		SQL: []string{t.createIndex(d.schema, ix)}}
	if ix.Unique {
		cols := t.indexColumnNames(ix)
		s.Class = ClassGuarded
		s.Check = &Check{
			SQL:     duplicatesCheck(d.schema, t.Name, cols),
			Message: fmt.Sprintf("%s has duplicate values in (%s); a unique index cannot be added", t.Name, strings.Join(cols, ", ")),
		}
	}
	d.add(s)
}

func (t *Table) indexColumnNames(ix Index) []string {
	out := make([]string, len(ix.Columns))
	for i, id := range ix.Columns {
		out[i] = t.columnByID(id).Name
	}
	return out
}

// duplicatesCheck counts groups of rows that share the same non-null values in cols.
func duplicatesCheck(schema, table string, cols []string) string {
	q := make([]string, len(cols))
	notNull := make([]string, len(cols))
	for i, c := range cols {
		q[i] = ident(c)
		notNull[i] = ident(c) + " IS NOT NULL"
	}
	return fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s WHERE %s GROUP BY %s HAVING count(*) > 1) d",
		qualified(schema, table), strings.Join(notNull, " AND "), strings.Join(q, ", "))
}

func (d *differ) alterTable(c, w *Table) error {
	// Removed indexes first, so a column they cover can change.
	for _, ix := range c.Indexes {
		if !containsIndex(w.Indexes, ix) {
			d.add(Step{Class: ClassSafe, Kind: "drop_index", Description: "Drop an index on " + w.Name,
				SQL: []string{fmt.Sprintf("DROP INDEX IF EXISTS %s.%s", ident(d.schema), ident(ix.indexName()))}})
		}
	}
	if !c.Access.equal(w.Access) {
		d.add(Step{Class: ClassSafe, Kind: "set_access", Description: "Change who can read and write " + w.Name,
			SQL: w.policyStatements(d.schema, w.Access, d.schema)})
	}
	// Column renames before anything that refers to the new name.
	for i := range w.Columns {
		wc := &w.Columns[i]
		if cc := c.columnByID(wc.ID); cc != nil && cc.Name != wc.Name {
			d.add(Step{Class: ClassSafe, Kind: "rename_column", Description: fmt.Sprintf("Rename %s.%s to %s", w.Name, cc.Name, wc.Name),
				SQL: []string{fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", qualified(d.schema, w.Name), ident(cc.Name), ident(wc.Name))}})
		}
	}
	for i := range w.Columns {
		wc := &w.Columns[i]
		cc := c.columnByID(wc.ID)
		if cc == nil {
			d.addColumn(w, wc)
			continue
		}
		if err := d.alterColumn(w, cc, wc); err != nil {
			return err
		}
	}
	for _, ix := range w.Indexes {
		if !containsIndex(c.Indexes, ix) {
			d.addIndex(w, ix)
		}
	}
	return nil
}

func containsIndex(list []Index, ix Index) bool {
	for _, o := range list {
		if o.ID == ix.ID && o.Unique == ix.Unique && strings.Join(o.Columns, ",") == strings.Join(ix.Columns, ",") {
			return true
		}
	}
	return false
}

func (d *differ) addColumn(t *Table, c *Column) {
	q := qualified(d.schema, t.Name)
	s := Step{Class: ClassSafe, Kind: "add_column", Description: fmt.Sprintf("Add column %s.%s (%s)", t.Name, c.Name, c.Type),
		SQL: []string{fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", q, c.definition())}}
	if !c.Nullable && c.Default == nil {
		// Existing rows would have no value.
		s.Class = ClassGuarded
		s.Check = &Check{SQL: fmt.Sprintf("SELECT count(*) FROM %s", q),
			Message: fmt.Sprintf("%s already has rows, so the required column %s needs a default value", t.Name, c.Name)}
	}
	s.SQL = append(s.SQL, c.constraintStatements(d.schema, t.Name)...)
	if c.Type == TypeRelation {
		target := d.want.tableByID(c.Config.Target)
		s.SQL = append(s.SQL, c.foreignKeyStatements(d.schema, t.Name, target.Name)...)
	}
	if c.Unique && s.Check == nil {
		// A new column holds only its default, so a unique one with a non-null default breaks
		// as soon as there is more than one row.
		if c.Default != nil {
			s.Class = ClassGuarded
			s.Check = &Check{SQL: fmt.Sprintf("SELECT CASE WHEN count(*) > 1 THEN 1 ELSE 0 END FROM %s", q),
				Message: fmt.Sprintf("%s has several rows, so a unique column %s cannot get one default for all of them", t.Name, c.Name)}
		}
	}
	d.add(s)
}

func (d *differ) alterColumn(t *Table, old, c *Column) error {
	q := qualified(d.schema, t.Name)
	col := ident(c.Name)
	name := t.Name + "." + c.Name

	// Type changes: only the ones that are exact or lossless.
	if old.Type != c.Type {
		switch {
		case old.Type == TypeInt && c.Type == TypeBigint:
			d.add(Step{Class: ClassGuarded, Kind: "alter_type", Description: fmt.Sprintf("Widen %s to bigint (rewrites the table)", name),
				SQL: []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE bigint", q, col)}})
		case old.Type == TypeText && c.Type == TypeLongText, old.Type == TypeLongText && c.Type == TypeText:
			// Same Postgres type; only the length check may change, handled below.
		default:
			return unsupported("%s: changing the type from %s to %s", name, old.Type, c.Type)
		}
	}
	switch c.Type {
	case TypeDecimal:
		if old.Type == TypeDecimal && (old.Config.Precision != c.Config.Precision || old.Config.Scale != c.Config.Scale) {
			if c.Config.Scale != old.Config.Scale || c.Config.Precision < old.Config.Precision {
				return unsupported("%s: decimal precision may only grow, with the same scale", name)
			}
			d.add(Step{Class: ClassSafe, Kind: "alter_type", Description: fmt.Sprintf("Widen %s to numeric(%d,%d)", name, c.Config.Precision, c.Config.Scale),
				SQL: []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s", q, col, c.sqlType())}})
		}
	case TypeMoney:
		if old.Config.Currency != c.Config.Currency {
			return unsupported("%s: changing the currency of existing amounts", name)
		}
	case TypeRelation:
		if old.Config.Target != c.Config.Target {
			return unsupported("%s: pointing a relation at another table (remove it and add a new one)", name)
		}
		if old.Config.OnDelete != c.Config.OnDelete {
			target := d.want.tableByID(c.Config.Target)
			d.add(Step{Class: ClassSafe, Kind: "alter_relation", Description: fmt.Sprintf("Change what happens to %s when the linked row is deleted", name),
				SQL: []string{
					fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", q, ident(old.fkName())),
					fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s", q, ident(c.fkName()), col, qualified(d.schema, target.Name), ident("id"), c.onDeleteSQL()),
				}})
		}
	}

	// Nullability.
	switch {
	case old.Nullable && !c.Nullable:
		d.add(Step{Class: ClassGuarded, Kind: "set_not_null", Description: "Make " + name + " required",
			SQL:   []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", q, col)},
			Check: &Check{SQL: fmt.Sprintf("SELECT count(*) FROM %s WHERE %s IS NULL", q, col), Message: name + " has empty values, so it cannot become required"}})
	case !old.Nullable && c.Nullable:
		d.add(Step{Class: ClassSafe, Kind: "drop_not_null", Description: "Make " + name + " optional",
			SQL: []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL", q, col)}})
	}

	// Default.
	if fmt.Sprint(old.Default) != fmt.Sprint(c.Default) {
		stmt := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", q, col)
		if c.Default != nil {
			expr, _ := c.defaultSQL()
			stmt = fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s", q, col, expr)
		}
		d.add(Step{Class: ClassSafe, Kind: "set_default", Description: "Change the default of " + name, SQL: []string{stmt}})
	}

	// Unique.
	switch {
	case !old.Unique && c.Unique:
		d.add(Step{Class: ClassGuarded, Kind: "add_unique", Description: "Make " + name + " unique",
			SQL:   []string{fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s UNIQUE (%s)", q, ident(c.uniqueName()), col)},
			Check: &Check{SQL: duplicatesCheck(d.schema, t.Name, []string{c.Name}), Message: name + " has duplicate values, so it cannot become unique"}})
	case old.Unique && !c.Unique:
		d.add(Step{Class: ClassSafe, Kind: "drop_unique", Description: "Allow duplicates in " + name,
			SQL: []string{fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s", q, ident(old.uniqueName()))}})
	}

	// Enum values and text length: replace the CHECK constraint.
	if strings.Join(old.Config.EnumValues, "\x00") != strings.Join(c.Config.EnumValues, "\x00") {
		d.replaceCheck(t, old.enumName(), c.enumName(), c.enumCheck(), old.enumCheck() != "",
			fmt.Sprintf("SELECT count(*) FROM %s WHERE %s IS NOT NULL AND NOT (%s)", q, col, c.enumCheck()),
			name+" has values that are not in the new list", "Change the allowed values of "+name)
	}
	if old.lengthCheck() == "" != (c.lengthCheck() == "") || old.Config.MaxLength != c.Config.MaxLength {
		d.replaceCheck(t, old.lengthName(), c.lengthName(), c.lengthCheck(), old.lengthCheck() != "",
			fmt.Sprintf("SELECT count(*) FROM %s WHERE %s IS NOT NULL AND NOT (%s)", q, col, c.lengthCheck()),
			name+" has values longer than the new limit", "Change the length limit of "+name)
	}
	return nil
}

// replaceCheck drops the old CHECK, adds the new one if any, and classifies the step: adding or
// tightening needs the data pre-check, removing does not.
func (d *differ) replaceCheck(t *Table, oldName, newName, newExpr string, hadOld bool, checkSQL, message, description string) {
	q := qualified(d.schema, t.Name)
	var sql []string
	if hadOld {
		sql = append(sql, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s", q, ident(oldName)))
	}
	s := Step{Class: ClassSafe, Kind: "replace_check", Description: description}
	if newExpr != "" {
		sql = append(sql, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", q, ident(newName), newExpr))
		s.Class = ClassGuarded
		s.Check = &Check{SQL: checkSQL, Message: message}
	}
	s.SQL = sql
	d.add(s)
}

// trashColumn hides a column: its constraints and indexes are dropped (they only describe live
// data), and the column is renamed and made optional so inserts keep working. The values stay
// until a purge removes the _trash_ column.
func (d *differ) trashColumn(tableName string, c *Column) {
	q := qualified(d.schema, tableName)
	stmts := []string{}
	for _, name := range []string{c.uniqueName(), c.fkName(), c.enumName(), c.lengthName()} {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s", q, ident(name)))
	}
	stmts = append(stmts,
		fmt.Sprintf("DROP INDEX IF EXISTS %s.%s", ident(d.schema), ident(c.fkIndexName())),
		fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", q, ident(c.Name), ident(d.trashName(c.Name))),
		fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL", q, ident(d.trashName(c.Name))),
		fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", q, ident(d.trashName(c.Name))),
	)
	d.add(Step{Class: ClassDestructive, Kind: "drop_column", Description: fmt.Sprintf("Remove column %s.%s (kept hidden for the trash period)", tableName, c.Name),
		SQL: stmts,
	})
	d.steps[len(d.steps)-1].countSQL = fmt.Sprintf("SELECT count(*) FROM %s WHERE %s IS NOT NULL", q, ident(c.Name))
}

func (d *differ) trashTable(t *Table) {
	q := qualified(d.schema, t.Name)
	d.add(Step{Class: ClassDestructive, Kind: "drop_table", Description: fmt.Sprintf("Remove table %s (kept hidden for the trash period)", t.Name),
		SQL: []string{fmt.Sprintf("ALTER TABLE %s RENAME TO %s", q, ident(d.trashName(t.Name)))}})
	d.steps[len(d.steps)-1].countSQL = fmt.Sprintf("SELECT count(*) FROM %s", q)
}

// Highest is the riskiest class among steps (safe for none).
func Highest(steps []Step) Class {
	h := ClassSafe
	for _, s := range steps {
		if s.Class > h {
			h = s.Class
		}
	}
	return h
}
