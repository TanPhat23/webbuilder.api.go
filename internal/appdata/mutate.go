package appdata

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"
)

// Row is one result row as decoded JSON.
type Row map[string]any

// QueryResult is the outcome of a query.
type QueryResult struct {
	Rows  []Row
	Total *int64 // set when the query asked for a count
}

// CompileInsert builds an INSERT. Clients may set user columns only: id, timestamps and owner_id
// are never taken from the request. ownerID, normally the signed-in user, is stored in owner_id.
func CompileInsert(schemaName string, s Schema, table string, values map[string]any, ownerID string) (SQL, error) {
	t, err := s.tableByName(table)
	if err != nil {
		return SQL{}, err
	}
	names, args, err := userValues(t, values)
	if err != nil {
		return SQL{}, err
	}
	cols := make([]string, 0, len(names)+1)
	marks := make([]string, 0, len(names)+1)
	for _, n := range names {
		c, _ := t.resolve(n)
		cols = append(cols, c.sql)
		marks = append(marks, "?")
	}
	if ownerID != "" {
		cols = append(cols, `"owner_id"`)
		marks = append(marks, "?")
		args = append(args, ownerID)
	}
	var text string
	if len(cols) == 0 {
		text = fmt.Sprintf(`INSERT INTO %s DEFAULT VALUES RETURNING to_jsonb(%s.*)`, qualified(schemaName, t.Name), ident(t.Name))
	} else {
		text = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) RETURNING to_jsonb(%s.*)`,
			qualified(schemaName, t.Name), strings.Join(cols, ", "), strings.Join(marks, ", "), ident(t.Name))
	}
	return SQL{Text: text, Args: args}, nil
}

// CompileUpdate builds an UPDATE of the rows matching where. A filter is required, so a request
// cannot rewrite a whole table by leaving it out.
func CompileUpdate(schemaName string, s Schema, table string, where *Filter, values map[string]any) (SQL, error) {
	t, err := s.tableByName(table)
	if err != nil {
		return SQL{}, err
	}
	if where == nil {
		return SQL{}, badQuery("an update needs a filter")
	}
	names, vargs, err := userValues(t, values)
	if err != nil {
		return SQL{}, err
	}
	if len(names) == 0 {
		return SQL{}, badQuery("an update needs at least one value")
	}
	sets := make([]string, len(names))
	for i, n := range names {
		c, _ := t.resolve(n)
		sets[i] = c.sql + " = ?"
	}
	sets = append(sets, `"updated_at" = now()`)
	nodes := 0
	wtext, wargs, err := compileFilter(t, *where, 0, &nodes)
	if err != nil {
		return SQL{}, err
	}
	text := fmt.Sprintf(`UPDATE %s AS "t" SET %s WHERE %s RETURNING to_jsonb("t".*)`, qualified(schemaName, t.Name), strings.Join(sets, ", "), wtext)
	return SQL{Text: text, Args: append(vargs, wargs...)}, nil
}

// CompileDelete builds a DELETE of the rows matching where; a filter is required.
func CompileDelete(schemaName string, s Schema, table string, where *Filter) (SQL, error) {
	t, err := s.tableByName(table)
	if err != nil {
		return SQL{}, err
	}
	if where == nil {
		return SQL{}, badQuery("a delete needs a filter")
	}
	nodes := 0
	wtext, wargs, err := compileFilter(t, *where, 0, &nodes)
	if err != nil {
		return SQL{}, err
	}
	return SQL{Text: fmt.Sprintf(`DELETE FROM %s AS "t" WHERE %s RETURNING to_jsonb("t".*)`, qualified(schemaName, t.Name), wtext), Args: wargs}, nil
}

// userValues validates a request's values against the table: only user columns, each coerced to
// its type. A null is allowed for nullable columns. Names come back sorted for stable SQL.
func userValues(t *Table, values map[string]any) ([]string, []any, error) {
	names := make([]string, 0, len(values))
	for n := range values {
		names = append(names, n)
	}
	sort.Strings(names)
	args := make([]any, 0, len(names))
	for _, n := range names {
		if _, isSystem := systemColumn(n); isSystem {
			return nil, nil, badQuery("column %q is managed by the system and cannot be set", n)
		}
		c, err := t.resolve(n)
		if err != nil {
			return nil, nil, err
		}
		v := values[n]
		if v == nil {
			if !c.column.Nullable {
				return nil, nil, badQuery("column %q cannot be null", n)
			}
			args = append(args, nil)
			continue
		}
		cv, err := coerce(c, v)
		if err != nil {
			return nil, nil, err
		}
		args = append(args, cv)
	}
	return names, args, nil
}

// RunQuery compiles and runs a read inside an app session transaction.
func RunQuery(tx *gorm.DB, schemaName string, s Schema, q Query) (QueryResult, error) {
	rows, count, err := CompileQuery(schemaName, s, q)
	if err != nil {
		return QueryResult{}, err
	}
	res, err := runRows(tx, rows)
	if err != nil {
		return QueryResult{}, err
	}
	out := QueryResult{Rows: res}
	if count != nil {
		var n int64
		if err := tx.Raw(count.Text, count.Args...).Scan(&n).Error; err != nil {
			return QueryResult{}, err
		}
		out.Total = &n
	}
	return out, nil
}

// RunMutation runs a compiled INSERT, UPDATE or DELETE and returns the affected rows.
func RunMutation(tx *gorm.DB, q SQL) ([]Row, error) { return runRows(tx, q) }

func runRows(tx *gorm.DB, q SQL) ([]Row, error) {
	rs, err := tx.Raw(q.Text, q.Args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []Row{}
	for rs.Next() {
		var raw []byte
		if err := rs.Scan(&raw); err != nil {
			return nil, err
		}
		var r Row
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}
