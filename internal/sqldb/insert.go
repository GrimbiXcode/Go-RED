package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// What happens to a row whose key is in the table already.
const (
	ConflictError  = "error"
	ConflictIgnore = "ignore"
	ConflictUpdate = "update"
)

// maxRows is how many rows go into one statement.
const maxRows = 1000

// Row has the arguments (see Dialect.Argument) by column.
type Row map[string]any

// Insert describes where rows go.
type Insert struct {
	Table    string
	Conflict string
	Keys     []string // columns that make a row unique
}

// Check reports what the database cannot do.
func (in Insert) Check(d Dialect) error {
	switch in.Conflict {
	case ConflictError:
		return nil
	case ConflictIgnore, ConflictUpdate:
	default:
		return fmt.Errorf("unknown choice %q", in.Conflict)
	}
	if len(in.Keys) == 0 && (d == SQLServer || d != MySQL && in.Conflict == ConflictUpdate) {
		return fmt.Errorf("the columns of the key are needed to find rows that exist")
	}
	return nil
}

// Run inserts all rows or none.
func (in Insert) Run(ctx context.Context, conn *sql.Conn, d Dialect, rows []Row) error {
	statements, err := in.statements(d, rows)
	if err != nil {
		return err
	}
	if len(statements) == 1 {
		_, err := conn.ExecContext(ctx, statements[0].sql, statements[0].args...)
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, s := range statements {
		if _, err := tx.ExecContext(ctx, s.sql, s.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type statement struct {
	sql  string
	args []any
}

// statements puts rows that follow each other and have the same columns into
// one statement, as far as the database allows.
func (in Insert) statements(d Dialect, rows []Row) ([]statement, error) {
	var out []statement
	for len(rows) > 0 {
		columns := slices.Sorted(maps.Keys(rows[0]))
		if len(columns) == 0 {
			return nil, fmt.Errorf("a row has no values")
		}
		if in.Conflict != ConflictError {
			for _, k := range in.Keys {
				if !slices.Contains(columns, k) {
					return nil, fmt.Errorf("a row has no value for %q, a column of the key", k)
				}
			}
		}
		most := max(1, min(maxRows, d.maxParameters()/len(columns)))
		if d == SQLServer && in.Conflict != ConflictError {
			most = 1
		}
		n := 1
		for n < len(rows) && n < most && sameColumns(rows[n], columns) {
			n++
		}
		group := rows[:n]
		rows = rows[n:]
		if d == Postgres && in.Conflict == ConflictUpdate {
			group = in.lastOfEachKey(group)
		}
		s := statement{sql: in.sql(d, columns, len(group))}
		for _, r := range group {
			for _, c := range columns {
				s.args = append(s.args, r[c])
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func sameColumns(r Row, columns []string) bool {
	if len(r) != len(columns) {
		return false
	}
	for _, c := range columns {
		if _, ok := r[c]; !ok {
			return false
		}
	}
	return true
}

// lastOfEachKey drops rows that a later one would overwrite: PostgreSQL does
// not update a row twice in one statement.
func (in Insert) lastOfEachKey(rows []Row) []Row {
	last := map[string]int{}
	keys := make([]string, len(rows))
	for i, r := range rows {
		values := make([]any, len(in.Keys))
		for j, k := range in.Keys {
			values[j] = r[k]
			if r[k] == nil { // never equal to another one
				values[j] = []int{i}
			}
		}
		keys[i] = fmt.Sprintf("%#v", values)
		last[keys[i]] = i
	}
	out := make([]Row, 0, len(last))
	for i, r := range rows {
		if last[keys[i]] == i {
			out = append(out, r)
		}
	}
	return out
}

func (in Insert) sql(d Dialect, columns []string, rows int) string {
	names := make([]string, len(columns))
	var set []string // without the key
	for i, c := range columns {
		names[i] = d.quote(c)
		if !slices.Contains(in.Keys, c) {
			set = append(set, names[i])
		}
	}
	keys := make([]string, len(in.Keys))
	for i, k := range in.Keys {
		keys[i] = d.quote(k)
	}
	table, list := d.quoteTable(in.Table), strings.Join(names, ", ")
	each := func(names []string, format, separator string) string {
		parts := make([]string, len(names))
		for i, n := range names {
			parts[i] = strings.ReplaceAll(format, "%", n)
		}
		return strings.Join(parts, separator)
	}

	var values strings.Builder
	for r := range rows {
		if r > 0 {
			values.WriteString(", ")
		}
		values.WriteByte('(')
		for i := range columns {
			if i > 0 {
				values.WriteString(", ")
			}
			values.WriteString(d.placeholder(r*len(columns) + i + 1))
		}
		values.WriteByte(')')
	}
	insert := "INSERT INTO " + table + " (" + list + ") VALUES " + values.String()
	if in.Conflict == ConflictError {
		return insert
	}
	update := in.Conflict == ConflictUpdate && len(set) > 0
	switch d {
	case MySQL:
		if update {
			return insert + " ON DUPLICATE KEY UPDATE " + each(set, "% = VALUES(%)", ", ")
		}
		return insert + " ON DUPLICATE KEY UPDATE " + names[0] + " = " + table + "." + names[0]
	case SQLServer:
		on := each(keys, "old.% = new.%", " AND ")
		merge := "MERGE INTO " + table + " WITH (HOLDLOCK) AS old USING (VALUES " + values.String() + ") AS new (" + list + ") ON " + on
		if update {
			merge += " WHEN MATCHED THEN UPDATE SET " + each(set, "% = new.%", ", ")
		}
		return merge + " WHEN NOT MATCHED THEN INSERT (" + list + ") VALUES (" + each(names, "new.%", ", ") + ");"
	}
	target := ""
	if len(keys) > 0 {
		target = " (" + strings.Join(keys, ", ") + ")"
	}
	if update {
		return insert + " ON CONFLICT" + target + " DO UPDATE SET " + each(set, "% = excluded.%", ", ")
	}
	return insert + " ON CONFLICT" + target + " DO NOTHING"
}
