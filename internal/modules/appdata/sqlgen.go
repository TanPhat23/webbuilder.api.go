package appdata

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// trashPattern is the name a removed table or column is renamed to: _trash_<unix seconds>_<name>.
var trashPattern = regexp.MustCompile(`^_trash_[0-9]{1,12}_[a-z][a-z0-9_]{0,40}$`)

func marshalJSONDefault(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", errors.New("not valid JSON")
	}
	if len(b) > 10000 {
		return "", errors.New("longer than 10000 bytes")
	}
	return string(b), nil
}

// ident quotes a generated or validated identifier. Every name in generated SQL goes through
// here, so a name that is not a safe slug or a generated app name can never reach a statement.
func ident(name string) string {
	if generatedPattern.MatchString(name) || trashPattern.MatchString(name) || isSystemColumn(name) {
		return `"` + name + `"`
	}
	q, err := QuoteName(name)
	if err != nil {
		// Diff validates the schema first, so this is a programming error, not user input.
		panic(fmt.Sprintf("appdata: unvalidated identifier %q reached SQL generation", name))
	}
	return q
}

// Qualified returns "schema"."table" after validating both identifiers.
func Qualified(schema, table string) string { return ident(schema) + "." + ident(table) }

// qualified is "schema"."table".
func qualified(schema, table string) string { return Qualified(schema, table) }

// sqlType is the PostgreSQL type of a column.
func (c *Column) sqlType() string {
	switch c.Type {
	case TypeText, TypeLongText, TypeEnum, TypeFile:
		return "text"
	case TypeInt:
		return "integer"
	case TypeBigint, TypeMoney:
		return "bigint"
	case TypeDecimal:
		return fmt.Sprintf("numeric(%d,%d)", c.Config.Precision, c.Config.Scale)
	case TypeBool:
		return "boolean"
	case TypeDate:
		return "date"
	case TypeTimestamp:
		return "timestamptz"
	case TypeUUID, TypeRelation:
		return "uuid"
	case TypeJSON:
		return "jsonb"
	}
	panic("appdata: sqlType of unvalidated column type " + string(c.Type))
}

// definition is the column clause of CREATE TABLE and ADD COLUMN.
func (c *Column) definition() string {
	var b strings.Builder
	b.WriteString(ident(c.Name) + " " + c.sqlType())
	if !c.Nullable {
		b.WriteString(" NOT NULL")
	}
	if c.Default != nil {
		expr, _ := c.defaultSQL() // validated
		b.WriteString(" DEFAULT " + expr)
	}
	return b.String()
}

// enumCheck and lengthCheck are the CHECK constraints a column needs; "" means none.
func (c *Column) enumCheck() string {
	if c.Type != TypeEnum {
		return ""
	}
	vals := make([]string, len(c.Config.EnumValues))
	for i, v := range c.Config.EnumValues {
		vals[i], _ = quoteLiteral(v) // validated
	}
	return fmt.Sprintf("%s IN (%s)", ident(c.Name), strings.Join(vals, ", "))
}

func (c *Column) lengthCheck() string {
	if c.Type != TypeText || c.Config.MaxLength == 0 {
		return ""
	}
	return fmt.Sprintf("char_length(%s) <= %d", ident(c.Name), c.Config.MaxLength)
}

func (c *Column) uniqueName() string  { return "uq_" + shortID(c.ID) }
func (c *Column) fkName() string      { return "fk_" + shortID(c.ID) }
func (c *Column) fkIndexName() string { return "fkix_" + shortID(c.ID) }
func (c *Column) enumName() string    { return "ck_" + shortID(c.ID) }
func (c *Column) lengthName() string  { return "ckl_" + shortID(c.ID) }
func (ix Index) indexName() string    { return "ix_" + shortID(ix.ID) }

func (c *Column) onDeleteSQL() string {
	switch c.Config.OnDelete {
	case OnDeleteCascade:
		return "CASCADE"
	case OnDeleteSetNull:
		return "SET NULL"
	default:
		return "RESTRICT"
	}
}

// constraints are the statements that add a column's constraints (not its foreign key) to an
// existing table.
func (c *Column) constraintStatements(schema, table string) []string {
	t := qualified(schema, table)
	var out []string
	if c.Unique {
		out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s UNIQUE (%s)", t, ident(c.uniqueName()), ident(c.Name)))
	}
	if chk := c.enumCheck(); chk != "" {
		out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", t, ident(c.enumName()), chk))
	}
	if chk := c.lengthCheck(); chk != "" {
		out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", t, ident(c.lengthName()), chk))
	}
	return out
}

func (c *Column) foreignKeyStatements(schema, table, targetTable string) []string {
	t := qualified(schema, table)
	return []string{
		fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s",
			t, ident(c.fkName()), ident(c.Name), qualified(schema, targetTable), ident("id"), c.onDeleteSQL()),
		fmt.Sprintf("CREATE INDEX %s ON %s (%s)", ident(c.fkIndexName()), t, ident(c.Name)),
	}
}

// createTable creates the table with its system columns, its own constraints and row-level
// security switched on. With no policy, row-level security denies the app role every row until
// access rules are generated, so a new table is private by default. Foreign keys come later.
func (t *Table) createTable(schema string) []string {
	var cols, cons []string
	cols = append(cols,
		`"id" uuid PRIMARY KEY DEFAULT gen_random_uuid()`,
		`"created_at" timestamptz NOT NULL DEFAULT now()`,
		`"updated_at" timestamptz NOT NULL DEFAULT now()`,
		`"owner_id" text`,
	)
	for i := range t.Columns {
		c := &t.Columns[i]
		cols = append(cols, c.definition())
		if c.Unique {
			cons = append(cons, fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", ident(c.uniqueName()), ident(c.Name)))
		}
		if chk := c.enumCheck(); chk != "" {
			cons = append(cons, fmt.Sprintf("CONSTRAINT %s CHECK (%s)", ident(c.enumName()), chk))
		}
		if chk := c.lengthCheck(); chk != "" {
			cons = append(cons, fmt.Sprintf("CONSTRAINT %s CHECK (%s)", ident(c.lengthName()), chk))
		}
	}
	q := qualified(schema, t.Name)
	return []string{
		fmt.Sprintf("CREATE TABLE %s (\n  %s\n)", q, strings.Join(append(cols, cons...), ",\n  ")),
		fmt.Sprintf("ALTER TABLE %s ENABLE ROW LEVEL SECURITY", q),
	}
}

func (t *Table) columnByID(id string) *Column {
	for i := range t.Columns {
		if t.Columns[i].ID == id {
			return &t.Columns[i]
		}
	}
	return nil
}

func (s Schema) tableByID(id string) *Table {
	for i := range s.Tables {
		if s.Tables[i].ID == id {
			return &s.Tables[i]
		}
	}
	return nil
}

func (t *Table) createIndex(schema string, ix Index) string {
	cols := make([]string, len(ix.Columns))
	for i, id := range ix.Columns {
		cols[i] = ident(t.columnByID(id).Name)
	}
	unique := ""
	if ix.Unique {
		unique = "UNIQUE "
	}
	return fmt.Sprintf("CREATE %sINDEX %s ON %s (%s)", unique, ident(ix.indexName()), qualified(schema, t.Name), strings.Join(cols, ", "))
}
