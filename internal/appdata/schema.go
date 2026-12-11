package appdata

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Limits on one app's schema (design document, section 7).
const (
	MaxTables          = 100
	MaxColumnsPerTable = 100
	MaxEnumValues      = 100
	MaxLabelLength     = 120
)

// ColumnType is the user-facing type of a column.
type ColumnType string

const (
	TypeText      ColumnType = "text"
	TypeLongText  ColumnType = "longtext"
	TypeInt       ColumnType = "int"
	TypeBigint    ColumnType = "bigint"
	TypeDecimal   ColumnType = "decimal"
	TypeMoney     ColumnType = "money" // bigint minor units, in Config.Currency
	TypeBool      ColumnType = "bool"
	TypeDate      ColumnType = "date"
	TypeTimestamp ColumnType = "timestamptz"
	TypeUUID      ColumnType = "uuid"
	TypeJSON      ColumnType = "json"
	TypeEnum      ColumnType = "enum"
	TypeFile      ColumnType = "file" // a reference (storage key or URL) to stored media
	TypeRelation  ColumnType = "relation"
)

// OnDelete is the referential action of a relation column.
type OnDelete string

const (
	OnDeleteRestrict OnDelete = "restrict"
	OnDeleteCascade  OnDelete = "cascade"
	OnDeleteSetNull  OnDelete = "set_null"
)

// Config holds the type-specific settings of a column.
type Config struct {
	MaxLength  int      `json:"maxLength,omitempty"`  // text
	Precision  int      `json:"precision,omitempty"`  // decimal
	Scale      int      `json:"scale,omitempty"`      // decimal
	Currency   string   `json:"currency,omitempty"`   // money, ISO 4217
	EnumValues []string `json:"enumValues,omitempty"` // enum
	Target     string   `json:"target,omitempty"`     // relation: ID of the target table
	OnDelete   OnDelete `json:"onDelete,omitempty"`   // relation
}

// Column is one user-defined column. ID is stable across renames.
type Column struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Label    string     `json:"label,omitempty"`
	Type     ColumnType `json:"type"`
	Nullable bool       `json:"nullable"`
	Unique   bool       `json:"unique,omitempty"`
	Default  any        `json:"default,omitempty"`
	Config   Config     `json:"config,omitempty"`
}

// Index is a (possibly unique, possibly composite) index over user columns, by column ID.
type Index struct {
	ID      string   `json:"id"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
}

// Table is one user-defined table. ID is stable across renames.
type Table struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Label   string   `json:"label,omitempty"`
	Columns []Column `json:"columns"`
	Indexes []Index  `json:"indexes,omitempty"`
	Access  Access   `json:"access"`
}

// Schema is the desired (or stored) shape of one app's data.
type Schema struct {
	Tables []Table `json:"tables"`
}

// SystemColumns exist on every table, are created by the layer, and cannot be redefined.
var SystemColumns = []string{"id", "created_at", "updated_at", "owner_id"}

var (
	idPattern       = regexp.MustCompile(`^[a-f0-9]{32}$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	decimalPattern  = regexp.MustCompile(`^-?[0-9]{1,30}(\.[0-9]{1,30})?$`)

	// ErrInvalidSchema wraps every validation failure.
	ErrInvalidSchema = errors.New("appdata: invalid schema")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidSchema, fmt.Sprintf(format, args...))
}

func isSystemColumn(name string) bool {
	for _, s := range SystemColumns {
		if s == name {
			return true
		}
	}
	return false
}

// shortID is the part of an ID used in generated constraint and index names, so those names do
// not change when a table or column is renamed.
func shortID(id string) string { return id[:12] }

// Validate checks the whole schema. A schema that passes can be turned into SQL by Diff.
func (s Schema) Validate() error {
	if len(s.Tables) > MaxTables {
		return invalid("at most %d tables, got %d", MaxTables, len(s.Tables))
	}
	tableByID := map[string]*Table{}
	tableNames := map[string]bool{}
	allIDs := map[string]string{}
	claim := func(id, what string) error {
		if !idPattern.MatchString(id) {
			return invalid("%s id %q must be 32 lower-case hex characters", what, id)
		}
		if prev, dup := allIDs[id]; dup {
			return invalid("id %q is used by both %s and %s", id, prev, what)
		}
		allIDs[id] = what
		return nil
	}
	for i := range s.Tables {
		t := &s.Tables[i]
		if err := claim(t.ID, "table "+t.Name); err != nil {
			return err
		}
		if err := ValidateName(t.Name); err != nil {
			return invalid("table name: %v", err)
		}
		if tableNames[t.Name] {
			return invalid("duplicate table name %q", t.Name)
		}
		tableNames[t.Name] = true
		tableByID[t.ID] = t
	}
	for i := range s.Tables {
		if err := s.Tables[i].validate(tableByID, claim); err != nil {
			return err
		}
	}
	return nil
}

func (t *Table) validate(tables map[string]*Table, claim func(id, what string) error) error {
	if len(t.Label) > MaxLabelLength {
		return invalid("table %q: label longer than %d", t.Name, MaxLabelLength)
	}
	if len(t.Columns) > MaxColumnsPerTable {
		return invalid("table %q: at most %d columns", t.Name, MaxColumnsPerTable)
	}
	if err := t.Access.validate(); err != nil {
		return invalid("table %q access: %v", t.Name, err)
	}
	byID := map[string]*Column{}
	names := map[string]bool{}
	for i := range t.Columns {
		c := &t.Columns[i]
		what := "column " + t.Name + "." + c.Name
		if err := claim(c.ID, what); err != nil {
			return err
		}
		if err := ValidateName(c.Name); err != nil {
			return invalid("%s: %v", what, err)
		}
		if isSystemColumn(c.Name) {
			return invalid("%s: %q is a system column", what, c.Name)
		}
		if names[c.Name] {
			return invalid("table %q: duplicate column name %q", t.Name, c.Name)
		}
		names[c.Name] = true
		byID[c.ID] = c
		if len(c.Label) > MaxLabelLength {
			return invalid("%s: label longer than %d", what, MaxLabelLength)
		}
		if err := c.validate(what, tables); err != nil {
			return err
		}
	}
	for _, ix := range t.Indexes {
		what := "index on " + t.Name
		if err := claim(ix.ID, what); err != nil {
			return err
		}
		if len(ix.Columns) == 0 || len(ix.Columns) > 8 {
			return invalid("%s: needs between 1 and 8 columns", what)
		}
		seen := map[string]bool{}
		for _, cid := range ix.Columns {
			if byID[cid] == nil {
				return invalid("%s: unknown column id %q", what, cid)
			}
			if seen[cid] {
				return invalid("%s: column %q listed twice", what, byID[cid].Name)
			}
			seen[cid] = true
		}
	}
	return nil
}

func (c *Column) validate(what string, tables map[string]*Table) error {
	cfg := c.Config
	switch c.Type {
	case TypeText:
		if cfg.MaxLength < 0 || cfg.MaxLength > 10000 {
			return invalid("%s: maxLength must be between 0 and 10000", what)
		}
	case TypeDecimal:
		if cfg.Precision < 1 || cfg.Precision > 38 || cfg.Scale < 0 || cfg.Scale > cfg.Precision {
			return invalid("%s: decimal needs 1 <= precision <= 38 and 0 <= scale <= precision", what)
		}
	case TypeMoney:
		if !currencyPattern.MatchString(cfg.Currency) {
			return invalid("%s: money needs a three-letter upper-case currency code", what)
		}
	case TypeEnum:
		if len(cfg.EnumValues) == 0 || len(cfg.EnumValues) > MaxEnumValues {
			return invalid("%s: enum needs between 1 and %d values", what, MaxEnumValues)
		}
		seen := map[string]bool{}
		for _, v := range cfg.EnumValues {
			if v == "" || len(v) > 100 || strings.ContainsRune(v, 0) {
				return invalid("%s: enum value %q is empty, too long or contains NUL", what, v)
			}
			if seen[v] {
				return invalid("%s: duplicate enum value %q", what, v)
			}
			seen[v] = true
		}
	case TypeRelation:
		if tables[cfg.Target] == nil {
			return invalid("%s: relation target %q is not a table", what, cfg.Target)
		}
		switch cfg.OnDelete {
		case OnDeleteRestrict, OnDeleteCascade:
		case OnDeleteSetNull:
			if !c.Nullable {
				return invalid("%s: set_null needs a nullable column", what)
			}
		default:
			return invalid("%s: onDelete must be restrict, cascade or set_null", what)
		}
	case TypeInt, TypeBigint, TypeBool, TypeDate, TypeTimestamp, TypeUUID, TypeJSON, TypeFile, TypeLongText:
	default:
		return invalid("%s: unknown type %q", what, c.Type)
	}
	if c.Type != TypeText && cfg.MaxLength != 0 {
		return invalid("%s: maxLength only applies to text", what)
	}
	if c.Type != TypeDecimal && (cfg.Precision != 0 || cfg.Scale != 0) {
		return invalid("%s: precision and scale only apply to decimal", what)
	}
	if c.Type != TypeMoney && cfg.Currency != "" {
		return invalid("%s: currency only applies to money", what)
	}
	if c.Type != TypeEnum && len(cfg.EnumValues) != 0 {
		return invalid("%s: enum values only apply to enum", what)
	}
	if c.Type != TypeRelation && (cfg.Target != "" || cfg.OnDelete != "") {
		return invalid("%s: target and onDelete only apply to relation", what)
	}
	if c.Type == TypeJSON && c.Unique {
		return invalid("%s: a json column cannot be unique", what)
	}
	if c.Default != nil {
		if _, err := c.defaultSQL(); err != nil {
			return invalid("%s: default: %v", what, err)
		}
	}
	return nil
}

// defaultSQL renders the column default as a SQL expression. Only literals and a few fixed
// functions are possible, so a default can never carry SQL from the user.
func (c *Column) defaultSQL() (string, error) {
	v := c.Default
	switch c.Type {
	case TypeText, TypeLongText, TypeFile:
		s, ok := v.(string)
		if !ok {
			return "", errors.New("must be a string")
		}
		if c.Type == TypeText && c.Config.MaxLength > 0 && len([]rune(s)) > c.Config.MaxLength {
			return "", errors.New("longer than maxLength")
		}
		return quoteLiteral(s)
	case TypeEnum:
		s, ok := v.(string)
		if !ok {
			return "", errors.New("must be a string")
		}
		for _, allowed := range c.Config.EnumValues {
			if s == allowed {
				return quoteLiteral(s)
			}
		}
		return "", errors.New("not one of the enum values")
	case TypeInt, TypeBigint, TypeMoney:
		n, ok := integerValue(v)
		if !ok {
			return "", errors.New("must be a whole number")
		}
		if c.Type == TypeInt && (n < math.MinInt32 || n > math.MaxInt32) {
			return "", errors.New("out of range for int")
		}
		return strconv.FormatInt(n, 10), nil
	case TypeDecimal:
		var text string
		switch x := v.(type) {
		case string:
			text = x
		case float64:
			text = strconv.FormatFloat(x, 'f', -1, 64)
		case int:
			text = strconv.Itoa(x)
		case int64:
			text = strconv.FormatInt(x, 10)
		default:
			return "", errors.New("must be a number")
		}
		if !decimalPattern.MatchString(text) {
			return "", errors.New("not a plain decimal number")
		}
		return text, nil
	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return "", errors.New("must be true or false")
		}
		return strconv.FormatBool(b), nil
	case TypeDate:
		s, ok := v.(string)
		if !ok {
			return "", errors.New("must be a string")
		}
		if s == "now" {
			return "CURRENT_DATE", nil
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return "", errors.New(`must be "now" or YYYY-MM-DD`)
		}
		return "'" + s + "'::date", nil
	case TypeTimestamp:
		s, ok := v.(string)
		if !ok {
			return "", errors.New("must be a string")
		}
		if s == "now" {
			return "now()", nil
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return "", errors.New(`must be "now" or an RFC 3339 timestamp`)
		}
		return "'" + s + "'::timestamptz", nil
	case TypeUUID:
		s, ok := v.(string)
		if !ok {
			return "", errors.New("must be a string")
		}
		if s == "generate" {
			return "gen_random_uuid()", nil
		}
		if !uuidPattern.MatchString(s) {
			return "", errors.New(`must be "generate" or a UUID`)
		}
		return "'" + s + "'::uuid", nil
	case TypeJSON:
		raw, err := marshalJSONDefault(v)
		if err != nil {
			return "", err
		}
		lit, err := quoteLiteral(raw)
		if err != nil {
			return "", err
		}
		return lit + "::jsonb", nil
	case TypeRelation:
		return "", errors.New("a relation column cannot have a default")
	}
	return "", fmt.Errorf("no default for type %q", c.Type)
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func integerValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < 1<<53 {
			return int64(n), true
		}
	}
	return 0, false
}

// quoteLiteral renders s as a SQL string literal. NUL cannot appear in a Postgres string.
func quoteLiteral(s string) (string, error) {
	if strings.ContainsRune(s, 0) {
		return "", errors.New("contains a NUL character")
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'", nil
}
