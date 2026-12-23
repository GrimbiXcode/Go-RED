package sqldb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// How a message value is given to the database.
const (
	AsIs   = ""     // numbers, texts, booleans and buffers as they are, objects as JSON
	AsTime = "time" // milliseconds since 1970 or a text with a date and time
	AsJSON = "json"
)

// Argument turns a message value into a parameter.
func (d Dialect) Argument(value any, as string) (any, error) {
	switch as {
	case AsIs:
	case AsTime:
		if value == nil {
			return nil, nil
		}
		t, err := toTime(value)
		if err != nil {
			return nil, err
		}
		value = t
	case AsJSON:
		if value == nil {
			return nil, nil
		}
		return jsonText(value)
	default:
		return nil, fmt.Errorf("unknown type %q", as)
	}
	switch v := value.(type) {
	case nil:
		return nil, nil
	case string, []byte:
		return v, nil
	case bool:
		if d == Postgres {
			return strconv.FormatBool(v), nil
		}
		return v, nil
	case time.Time:
		return d.timeArgument(v), nil
	case float64:
		return d.number(v)
	case float32:
		return d.number(float64(v))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		if d == Postgres {
			return fmt.Sprint(v), nil
		}
		return v, nil
	}
	return jsonText(value)
}

// number makes a whole number an integer. PostgreSQL gets numbers as text and
// reads them as the type it needs: its driver would cut 5.5 to 5 for an
// integer without a word.
func (d Dialect) number(v float64) (any, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("%v is not a number a database can store", v)
	}
	whole := v == math.Trunc(v) && math.Abs(v) < 1<<53
	switch {
	case whole && d == Postgres:
		return strconv.FormatInt(int64(v), 10), nil
	case whole:
		return int64(v), nil
	case d == Postgres:
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	}
	return v, nil
}

func (d Dialect) timeArgument(t time.Time) any {
	t = t.UTC()
	switch d {
	case Postgres:
		return t.Format(time.RFC3339Nano)
	case SQLite:
		return t.Format("2006-01-02 15:04:05.000")
	}
	return t
}

func jsonText(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("cannot be written as JSON: %w", err)
	}
	return string(data), nil
}

var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02"}

// toTime reads a time. A text without a zone is UTC.
func toTime(value any) (time.Time, error) {
	switch v := value.(type) {
	case time.Time:
		return v, nil
	case string:
		for _, layout := range timeLayouts {
			if t, err := time.Parse(layout, strings.TrimSpace(v)); err == nil {
				return t, nil
			}
		}
	case float64:
		if math.Abs(v) < 1<<53 {
			return time.UnixMicro(int64(math.Round(v * 1000))), nil
		}
	case int64:
		return time.UnixMilli(v), nil
	case int:
		return time.UnixMilli(int64(v)), nil
	}
	return time.Time{}, fmt.Errorf("%v is not a time (milliseconds since 1970, or a text like 2026-01-31T12:00:00Z)", value)
}

// Rows reads all rows as objects. More than most are an error; 0 is no limit.
func (d Dialect) Rows(rows *sql.Rows, most int) ([]any, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := []any{}
	values, targets := make([]any, len(types)), make([]any, len(types))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if most > 0 && len(out) == most {
			return nil, fmt.Errorf("the result has more than %d rows", most)
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(types))
		for i, t := range types {
			if row[t.Name()], err = d.value(values[i], strings.ToUpper(t.DatabaseTypeName())); err != nil {
				return nil, fmt.Errorf("column %s: %w", t.Name(), err)
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// value turns the value of a column into a message value.
func (d Dialect) value(v any, kind string) (any, error) {
	if d == SQLite {
		return fromSQLite(v, kind), nil
	}
	switch v := v.(type) {
	case int64:
		if v > 1<<53 || v < -1<<53 {
			return v, nil // a float64 would change it
		}
		return float64(v), nil
	case float32:
		return shortest(float64(v)), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil
		}
		if kind == "FLOAT4" || kind == "REAL" {
			return shortest(v), nil
		}
		return v, nil
	case time.Time:
		return d.timeText(v, kind), nil
	case string:
		return d.fromText(v, kind)
	case []byte:
		switch kind {
		case "BYTEA", "BINARY", "VARBINARY", "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "IMAGE", "GEOMETRY", "TIMESTAMP", "ROWVERSION", "UDT":
			return append([]byte(nil), v...), nil
		case "BIT":
			n := 0.0
			for _, b := range v {
				n = n*256 + float64(b)
			}
			return n, nil
		case "UNIQUEIDENTIFIER":
			var id mssql.UniqueIdentifier
			if err := id.Scan(append([]byte(nil), v...)); err != nil {
				return nil, err
			}
			return id.String(), nil
		}
		return d.fromText(string(v), kind)
	}
	return v, nil
}

func (d Dialect) fromText(s, kind string) (any, error) {
	switch kind {
	case "NUMERIC", "DECIMAL", "MONEY", "SMALLMONEY", "UNSIGNED BIGINT":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			if d == Postgres && kind == "MONEY" { // "$1,234.50"
				return s, nil
			}
			return nil, nil
		}
		return f, nil
	case "JSON", "JSONB":
		var out any
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return nil, fmt.Errorf("the JSON cannot be read: %w", err)
		}
		return out, nil
	}
	return s, nil
}

// shortest is the number with the fewest digits that is the same as a
// float32: 1.1 and not 1.10000002384.
func shortest(v float64) float64 {
	f, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', -1, 32), 64)
	if err != nil || math.IsInf(f, 0) {
		return v
	}
	return f
}

// timeText writes a time that has a zone as UTC with a Z, others without.
func (d Dialect) timeText(t time.Time, kind string) any {
	if t.IsZero() { // 0000-00-00 of MySQL
		return nil
	}
	if d == MySQL && kind == "TIMESTAMP" { // the connection uses UTC
		kind = "TIMESTAMPTZ"
	}
	switch kind {
	case "DATE":
		return t.Format("2006-01-02")
	case "TIME":
		return t.Format("15:04:05.999999999")
	case "TIMESTAMPTZ", "DATETIMEOFFSET":
		return t.UTC().Format(time.RFC3339Nano)
	}
	return t.Format("2006-01-02T15:04:05.999999999")
}

// fromSQLite turns a column value into a message value. The driver reads the
// text of DATE, DATETIME and TIMESTAMP columns as a time; it becomes text
// again, in SQLite's own format.
func fromSQLite(v any, declared string) any {
	switch v := v.(type) {
	case int64:
		return float64(v)
	case time.Time:
		layout := "2006-01-02 15:04:05.999999999"
		if declared == "DATE" && v.Equal(v.Truncate(24*time.Hour)) {
			layout = "2006-01-02"
		}
		if _, offset := v.Zone(); offset != 0 {
			layout += "-07:00"
		}
		return v.Format(layout)
	}
	return v
}
