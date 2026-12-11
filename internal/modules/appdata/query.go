package appdata

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Limits on what one request may ask for.
const (
	DefaultLimit   = 100
	MaxLimit       = 1000
	maxFilterDepth = 8
	maxFilterNodes = 50
	maxInValues    = 100
)

// ErrInvalidQuery is returned for a query or mutation that does not fit the app's schema.
var ErrInvalidQuery = errors.New("appdata: invalid query")

func badQuery(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidQuery, fmt.Sprintf(format, args...))
}

// Op is a filter operator.
type Op string

const (
	OpEq         Op = "eq"
	OpNe         Op = "ne"
	OpLt         Op = "lt"
	OpLte        Op = "lte"
	OpGt         Op = "gt"
	OpGte        Op = "gte"
	OpIn         Op = "in"
	OpContains   Op = "contains"
	OpStartsWith Op = "starts_with"
	OpEndsWith   Op = "ends_with"
	OpIsNull     Op = "is_null" // Value is true or false
)

// Filter is a tree: And, Or and Not combine children; a leaf compares one column.
type Filter struct {
	And    []Filter `json:"and,omitempty"`
	Or     []Filter `json:"or,omitempty"`
	Not    *Filter  `json:"not,omitempty"`
	Column string   `json:"column,omitempty"`
	Op     Op       `json:"op,omitempty"`
	Value  any      `json:"value,omitempty"`
}

// Sort orders results by a column.
type Sort struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc,omitempty"`
}

// Query reads rows from one table.
type Query struct {
	Table  string   `json:"table"`
	Select []string `json:"select,omitempty"` // empty means every column
	Where  *Filter  `json:"where,omitempty"`
	Sort   []Sort   `json:"sort,omitempty"`
	Limit  int      `json:"limit,omitempty"`
	Offset int      `json:"offset,omitempty"`
	// Expand replaces a relation column's id with the linked row, one level deep.
	Expand []string `json:"expand,omitempty"`
	// CountTotal also counts the rows that match, ignoring Limit and Offset.
	CountTotal bool `json:"countTotal,omitempty"`
}

// SQL is generated text plus its parameters. The text holds only validated names and "?"
// placeholders; every value travels in Args.
type SQL struct {
	Text string
	Args []any
}

// colRef is a resolved column: the quoted SQL name and how to treat values for it.
type colRef struct {
	name   string
	sql    string
	typ    ColumnType
	column *Column // nil for the four system columns
}

func systemColumn(name string) (colRef, bool) {
	switch name {
	case "id":
		return colRef{name: name, sql: `"id"`, typ: TypeUUID}, true
	case "created_at", "updated_at":
		return colRef{name: name, sql: `"` + name + `"`, typ: TypeTimestamp}, true
	case "owner_id":
		return colRef{name: name, sql: `"owner_id"`, typ: TypeText}, true
	}
	return colRef{}, false
}

// TableByName returns the table with the given name from s, or an ErrInvalidQuery error.
func (s Schema) TableByName(name string) (*Table, error) {
	for i := range s.Tables {
		if s.Tables[i].Name == name {
			return &s.Tables[i], nil
		}
	}
	return nil, badQuery("unknown table %q", name)
}

func (s Schema) tableByName(name string) (*Table, error) {
	return s.TableByName(name)
}

// HasColumn reports whether t defines a system or user column with the given name.
func (t *Table) HasColumn(name string) bool {
	_, err := t.resolve(name)
	return err == nil
}

func (t *Table) resolve(name string) (colRef, error) {
	if c, ok := systemColumn(name); ok {
		return c, nil
	}
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			c := &t.Columns[i]
			return colRef{name: name, sql: ident(name), typ: c.Type, column: c}, nil
		}
	}
	return colRef{}, badQuery("table %q has no column %q", t.Name, name)
}

// allColumns lists every column of t in display order: system columns, then user columns.
func (t *Table) allColumns() []colRef {
	out := make([]colRef, 0, len(t.Columns)+4)
	for _, n := range SystemColumns {
		c, _ := systemColumn(n)
		out = append(out, c)
	}
	for i := range t.Columns {
		c, _ := t.resolve(t.Columns[i].Name)
		out = append(out, c)
	}
	return out
}

// CompileQuery turns q into SQL for the row query and, if requested, the count query.
func CompileQuery(schemaName string, s Schema, q Query) (rows SQL, count *SQL, err error) {
	t, err := s.tableByName(q.Table)
	if err != nil {
		return SQL{}, nil, err
	}
	if q.Limit < 0 || q.Offset < 0 {
		return SQL{}, nil, badQuery("limit and offset must not be negative")
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		return SQL{}, nil, badQuery("limit is at most %d", MaxLimit)
	}

	expand := map[string]*Table{}
	for _, name := range q.Expand {
		c, err := t.resolve(name)
		if err != nil {
			return SQL{}, nil, err
		}
		if c.typ != TypeRelation {
			return SQL{}, nil, badQuery("column %q is not a relation and cannot be expanded", name)
		}
		expand[name] = s.tableByID(c.column.Config.Target)
	}

	cols := t.allColumns()
	if len(q.Select) > 0 {
		cols = cols[:0]
		seen := map[string]bool{}
		for _, name := range q.Select {
			c, err := t.resolve(name)
			if err != nil {
				return SQL{}, nil, err
			}
			if seen[name] {
				return SQL{}, nil, badQuery("column %q selected twice", name)
			}
			seen[name] = true
			cols = append(cols, c)
		}
	}
	list := make([]string, len(cols))
	for i, c := range cols {
		if target := expand[c.name]; target != nil {
			list[i] = fmt.Sprintf(`(SELECT to_jsonb(r) FROM %s AS r WHERE r."id" = "t".%s) AS %s`, qualified(schemaName, target.Name), c.sql, c.sql)
			continue
		}
		list[i] = `"t".` + c.sql
	}
	for name := range expand {
		found := false
		for _, c := range cols {
			found = found || c.name == name
		}
		if !found {
			return SQL{}, nil, badQuery("expanded column %q is not selected", name)
		}
	}

	var args []any
	where := ""
	if q.Where != nil {
		n := 0
		text, wargs, err := compileFilter(t, *q.Where, 0, &n)
		if err != nil {
			return SQL{}, nil, err
		}
		where = " WHERE " + text
		args = append(args, wargs...)
	}

	order := make([]string, 0, len(q.Sort)+1)
	for _, srt := range q.Sort {
		c, err := t.resolve(srt.Column)
		if err != nil {
			return SQL{}, nil, err
		}
		if c.typ == TypeJSON {
			return SQL{}, nil, badQuery("column %q cannot be sorted", srt.Column)
		}
		dir := "ASC"
		if srt.Desc {
			dir = "DESC"
		}
		order = append(order, fmt.Sprintf(`"t".%s %s NULLS LAST`, c.sql, dir))
	}
	order = append(order, `"t"."id"`) // a stable order, so pages do not overlap

	text := fmt.Sprintf(`SELECT to_jsonb(q) FROM (SELECT %s FROM %s AS "t"%s ORDER BY %s LIMIT %d OFFSET %d) q`,
		strings.Join(list, ", "), qualified(schemaName, t.Name), where, strings.Join(order, ", "), limit, q.Offset)
	rows = SQL{Text: text, Args: args}
	if q.CountTotal {
		count = &SQL{Text: fmt.Sprintf(`SELECT count(*) FROM %s AS "t"%s`, qualified(schemaName, t.Name), where), Args: args}
	}
	return rows, count, nil
}

func compileFilter(t *Table, f Filter, depth int, nodes *int) (string, []any, error) {
	if depth > maxFilterDepth {
		return "", nil, badQuery("filters nest at most %d deep", maxFilterDepth)
	}
	*nodes++
	if *nodes > maxFilterNodes {
		return "", nil, badQuery("a filter has at most %d conditions", maxFilterNodes)
	}
	kinds := 0
	for _, present := range []bool{len(f.And) > 0, len(f.Or) > 0, f.Not != nil, f.Column != ""} {
		if present {
			kinds++
		}
	}
	if kinds != 1 {
		return "", nil, badQuery("a filter node must be exactly one of and, or, not, or a column comparison")
	}
	switch {
	case len(f.And) > 0, len(f.Or) > 0:
		children, joiner := f.And, " AND "
		if len(f.Or) > 0 {
			children, joiner = f.Or, " OR "
		}
		parts := make([]string, len(children))
		var args []any
		for i, c := range children {
			text, a, err := compileFilter(t, c, depth+1, nodes)
			if err != nil {
				return "", nil, err
			}
			parts[i] = text
			args = append(args, a...)
		}
		return "(" + strings.Join(parts, joiner) + ")", args, nil
	case f.Not != nil:
		text, a, err := compileFilter(t, *f.Not, depth+1, nodes)
		if err != nil {
			return "", nil, err
		}
		return "(NOT " + text + ")", a, nil
	}
	return compileLeaf(t, f)
}

var comparable = map[ColumnType]bool{
	TypeText: true, TypeLongText: true, TypeEnum: true, TypeInt: true, TypeBigint: true, TypeDecimal: true,
	TypeMoney: true, TypeDate: true, TypeTimestamp: true,
}

var textual = map[ColumnType]bool{TypeText: true, TypeLongText: true, TypeEnum: true, TypeFile: true}

func compileLeaf(t *Table, f Filter) (string, []any, error) {
	c, err := t.resolve(f.Column)
	if err != nil {
		return "", nil, err
	}
	col := `"t".` + c.sql
	if f.Op == OpIsNull {
		b, ok := f.Value.(bool)
		if !ok {
			return "", nil, badQuery("is_null needs true or false")
		}
		if b {
			return col + " IS NULL", nil, nil
		}
		return col + " IS NOT NULL", nil, nil
	}
	if c.typ == TypeJSON {
		return "", nil, badQuery("json column %q can only be tested with is_null", f.Column)
	}
	switch f.Op {
	case OpEq, OpNe:
		v, err := coerce(c, f.Value)
		if err != nil {
			return "", nil, err
		}
		if f.Op == OpEq {
			return col + " = ?", []any{v}, nil
		}
		return col + " IS DISTINCT FROM ?", []any{v}, nil
	case OpLt, OpLte, OpGt, OpGte:
		if !comparable[c.typ] && c.name != "created_at" && c.name != "updated_at" {
			return "", nil, badQuery("column %q (%s) cannot be compared with %s", f.Column, c.typ, f.Op)
		}
		v, err := coerce(c, f.Value)
		if err != nil {
			return "", nil, err
		}
		sym := map[Op]string{OpLt: "<", OpLte: "<=", OpGt: ">", OpGte: ">="}[f.Op]
		return col + " " + sym + " ?", []any{v}, nil
	case OpIn:
		list, ok := f.Value.([]any)
		if !ok || len(list) == 0 || len(list) > maxInValues {
			return "", nil, badQuery("in needs a list of 1 to %d values", maxInValues)
		}
		marks := make([]string, len(list))
		args := make([]any, len(list))
		for i, raw := range list {
			v, err := coerce(c, raw)
			if err != nil {
				return "", nil, err
			}
			marks[i], args[i] = "?", v
		}
		return col + " IN (" + strings.Join(marks, ", ") + ")", args, nil
	case OpContains, OpStartsWith, OpEndsWith:
		if !textual[c.typ] {
			return "", nil, badQuery("column %q (%s) does not support %s", f.Column, c.typ, f.Op)
		}
		s, ok := f.Value.(string)
		if !ok {
			return "", nil, badQuery("%s needs a string", f.Op)
		}
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
		switch f.Op {
		case OpContains:
			esc = "%" + esc + "%"
		case OpStartsWith:
			esc += "%"
		default:
			esc = "%" + esc
		}
		return col + ` ILIKE ? ESCAPE '\'`, []any{esc}, nil
	}
	return "", nil, badQuery("unknown operator %q", f.Op)
}

// coerce checks that v is a legal value for the column and returns the form to pass as a
// parameter. JSON numbers arrive as float64 or json.Number.
func coerce(c colRef, v any) (any, error) {
	if v == nil {
		return nil, badQuery("column %q: a value is required here (use is_null for null)", c.name)
	}
	fail := func(want string) (any, error) {
		return nil, badQuery("column %q expects %s", c.name, want)
	}
	switch c.typ {
	case TypeText, TypeLongText, TypeFile:
		s, ok := v.(string)
		if !ok {
			return fail("a string")
		}
		if strings.ContainsRune(s, 0) {
			return fail("a string without NUL characters")
		}
		if c.typ == TypeText && c.column != nil && c.column.Config.MaxLength > 0 && len([]rune(s)) > c.column.Config.MaxLength {
			return fail(fmt.Sprintf("at most %d characters", c.column.Config.MaxLength))
		}
		return s, nil
	case TypeEnum:
		s, ok := v.(string)
		if !ok {
			return fail("a string")
		}
		for _, allowed := range c.column.Config.EnumValues {
			if s == allowed {
				return s, nil
			}
		}
		return fail("one of the allowed values")
	case TypeInt, TypeBigint, TypeMoney:
		n, ok := wholeNumber(v)
		if !ok {
			return fail("a whole number")
		}
		if c.typ == TypeInt && (n < math.MinInt32 || n > math.MaxInt32) {
			return fail("a 32-bit whole number")
		}
		return n, nil
	case TypeDecimal:
		var text string
		switch x := v.(type) {
		case string:
			text = x
		case float64:
			text = fmt.Sprintf("%v", x)
		case json.Number:
			text = x.String()
		case int:
			text = fmt.Sprint(x)
		case int64:
			text = fmt.Sprint(x)
		default:
			return fail("a number")
		}
		if !decimalPattern.MatchString(text) {
			return fail("a plain decimal number")
		}
		return text, nil
	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return fail("true or false")
		}
		return b, nil
	case TypeDate:
		s, ok := v.(string)
		if !ok {
			return fail("a date (YYYY-MM-DD)")
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return fail("a date (YYYY-MM-DD)")
		}
		return s, nil
	case TypeTimestamp:
		s, ok := v.(string)
		if !ok {
			return fail("an RFC 3339 timestamp")
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return fail("an RFC 3339 timestamp")
		}
		return s, nil
	case TypeUUID, TypeRelation:
		s, ok := v.(string)
		if !ok || !uuidPattern.MatchString(s) {
			return fail("a UUID")
		}
		return strings.ToLower(s), nil
	case TypeJSON:
		raw, err := json.Marshal(v)
		if err != nil || len(raw) > 100_000 {
			return fail("JSON of at most 100000 bytes")
		}
		return string(raw), nil
	}
	return fail("a supported type")
}

func wholeNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return integerValue(v)
	}
}
