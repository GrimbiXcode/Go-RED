package influx

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Language is a language for queries.
type Language string

// The languages. All versions understand InfluxQL.
const (
	InfluxQL Language = "influxql"
	Flux     Language = "flux" // version 2
	SQL      Language = "sql"  // version 3
)

// Speaks reports whether a version understands a language.
func (v Version) Speaks(l Language) bool {
	return l == InfluxQL || l == Flux && v == V2 || l == SQL && v == V3
}

// measurementKey is the property with the name of the measurement in rows of
// every language. Flux calls it so.
const measurementKey = "_measurement"

// Query is a query with its parameters: float64, int64, bool, string,
// time.Time or, for Flux, an array of these. InfluxQL and SQL name them $name,
// Flux params.name.
type Query struct {
	Language   Language
	Text       string
	Parameters map[string]any
	Most       int // rows; more are an error; 0: no limit
}

// ErrTooMany is the error if there are more rows than allowed.
var ErrTooMany = errors.New("the result has too many rows")

// Query runs a query and returns the rows as objects.
func (c *Client) Query(ctx context.Context, via *http.Client, q Query) ([]any, error) {
	rows := &rows{list: []any{}, most: q.Most}
	var err error
	switch {
	case q.Language == Flux:
		err = c.flux(ctx, via, q, rows)
	case c.Version == V3:
		err = c.version3(ctx, via, q, rows)
	default:
		err = c.influxQL(ctx, via, q, rows)
	}
	if err != nil {
		return nil, err
	}
	return rows.list, nil
}

type rows struct {
	list []any
	most int
}

func (r *rows) add(row map[string]any) error {
	if r.most > 0 && len(r.list) == r.most {
		return fmt.Errorf("%w: more than %d", ErrTooMany, r.most)
	}
	r.list = append(r.list, row)
	return nil
}

// plain makes the parameters for InfluxQL and SQL.
func plain(parameters map[string]any) map[string]any {
	out := make(map[string]any, len(parameters))
	for name, value := range parameters {
		if t, ok := value.(time.Time); ok {
			value = t.UTC().Format(time.RFC3339Nano)
		}
		out[name] = value
	}
	return out
}

func (c *Client) influxQL(ctx context.Context, via *http.Client, q Query, rows *rows) error {
	form := url.Values{"db": {c.Database}, "q": {q.Text}}
	if c.Retention != "" && c.Version == V1 {
		form.Set("rp", c.Retention)
	}
	if len(q.Parameters) > 0 {
		data, err := json.Marshal(plain(q.Parameters))
		if err != nil {
			return err
		}
		form.Set("params", string(data))
	}
	var query url.Values
	if c.Version == V2 {
		query = url.Values{"org": {c.Org}}
	}
	data, err := c.post(ctx, via, "query", query, http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, []byte(form.Encode()))
	if err != nil {
		return err
	}
	var answer struct {
		Results []struct {
			Error  string
			Series []struct {
				Name    string
				Tags    map[string]string
				Columns []string
				Values  [][]any
				Partial bool
			}
		}
	}
	if err := decode(data, &answer); err != nil {
		return err
	}
	for _, result := range answer.Results {
		if result.Error != "" {
			return &Error{Status: http.StatusOK, Message: result.Error}
		}
		for _, series := range result.Series {
			for _, values := range series.Values {
				row := map[string]any{measurementKey: series.Name}
				for name, value := range series.Tags {
					row[name] = value
				}
				for i, name := range series.Columns {
					if i < len(values) {
						row[name] = number(values[i])
					}
				}
				if err := rows.add(row); err != nil {
					return err
				}
			}
			if series.Partial {
				return fmt.Errorf("%w for the settings of InfluxDB", ErrTooMany)
			}
		}
	}
	return nil
}

// bare is a time as version 3 writes it: UTC, but it does not say so.
var bare = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?$`)

func (c *Client) version3(ctx context.Context, via *http.Client, q Query, rows *rows) error {
	body, err := json.Marshal(map[string]any{"db": c.Database, "q": q.Text, "format": "json", "params": plain(q.Parameters)})
	if err != nil {
		return err
	}
	data, err := c.post(ctx, via, "api/v3/query_"+string(q.Language), nil, http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}}, body)
	if err != nil {
		return err
	}
	var list []map[string]any
	if err := decode(data, &list); err != nil {
		return err
	}
	for _, row := range list {
		for name, value := range row {
			row[name] = number(value)
		}
		if text, ok := row["time"].(string); ok && bare.MatchString(text) {
			row["time"] = text + "Z"
		}
		if name, ok := row["iox::measurement"]; ok {
			delete(row, "iox::measurement")
			row[measurementKey] = name
		}
		if err := rows.add(row); err != nil {
			return err
		}
	}
	return nil
}

func decode(data []byte, to any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(to); err != nil {
		return fmt.Errorf("InfluxDB's answer cannot be read: %w", err)
	}
	return nil
}

// number makes a number of a message, a float64 unless that would change it.
func number(v any) any {
	n, ok := v.(json.Number)
	if !ok {
		return v
	}
	if i, err := n.Int64(); err == nil {
		return whole(i)
	}
	f, err := n.Float64()
	if err != nil {
		return n.String()
	}
	return f
}

func whole(i int64) any {
	if i > 1<<53 || i < -1<<53 {
		return i
	}
	return float64(i)
}

func (c *Client) flux(ctx context.Context, via *http.Client, q Query, rows *rows) error {
	request := map[string]any{"query": q.Text, "type": "flux", "dialect": map[string]any{"annotations": []string{"datatype", "default"}, "header": true}}
	if len(q.Parameters) > 0 {
		params, err := literal(q.Parameters)
		if err != nil {
			return err
		}
		request["extern"] = map[string]any{"type": "File", "package": nil, "imports": nil, "body": []any{map[string]any{
			"type": "VariableAssignment", "id": map[string]any{"type": "Identifier", "name": "params"}, "init": params}}}
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	data, err := c.post(ctx, via, "api/v2/query", url.Values{"org": {c.Org}}, http.Header{"Content-Type": {"application/json"}, "Accept": {"application/csv"}}, body)
	if err != nil {
		return err
	}
	return readCSV(data, rows)
}

// literal writes a value as a part of Flux's syntax tree, so that no text can
// become a part of the query.
func literal(value any) (map[string]any, error) {
	simple := func(kind string, value any) (map[string]any, error) {
		return map[string]any{"type": kind + "Literal", "value": value}, nil
	}
	switch v := value.(type) {
	case string:
		return simple("String", v)
	case bool:
		return simple("Boolean", v)
	case float64:
		return simple("Float", v)
	case int64:
		return simple("Integer", strconv.FormatInt(v, 10))
	case time.Time:
		return simple("DateTime", v.UTC().Format(time.RFC3339Nano))
	case []any:
		elements := make([]any, len(v))
		for i := range v {
			var err error
			if elements[i], err = literal(v[i]); err != nil {
				return nil, err
			}
		}
		return map[string]any{"type": "ArrayExpression", "elements": elements}, nil
	case map[string]any:
		properties := make([]any, 0, len(v))
		for _, name := range keys(v) {
			value, err := literal(v[name])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			properties = append(properties, map[string]any{"type": "Property", "key": map[string]any{"type": "StringLiteral", "value": name}, "value": value})
		}
		return map[string]any{"type": "ObjectExpression", "properties": properties}, nil
	}
	return nil, fmt.Errorf("Flux has no way to write %v", value) //nolint:staticcheck // Flux is a name
}

// readCSV reads the annotated CSV of a Flux query. Its tables follow each
// other, each with its own columns.
func readCSV(data []byte, rows *rows) error {
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	var types, defaults, names []string
	for {
		record, err := reader.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("InfluxDB's answer cannot be read: %w", err)
		}
		switch {
		case record[0] == "#datatype":
			types, defaults, names = record, nil, nil
			continue
		case record[0] == "#default":
			defaults = record
			continue
		case strings.HasPrefix(record[0], "#"):
			continue
		case names == nil:
			names = record
			continue
		}
		row := make(map[string]any, len(names))
		for i := 1; i < len(names) && i < len(record); i++ {
			text := record[i]
			if text == "" && i < len(defaults) {
				text = defaults[i]
			}
			kind := ""
			if i < len(types) {
				kind = types[i]
			}
			row[names[i]] = fluxValue(text, kind)
		}
		// An error after the first rows comes as a table.
		if text, ok := row["error"].(string); ok && len(names) == 3 && names[2] == "reference" {
			return &Error{Status: http.StatusOK, Message: text}
		}
		delete(row, "table")
		if row["result"] == "_result" { // the only one, without a name
			delete(row, "result")
		}
		if err := rows.add(row); err != nil {
			return err
		}
	}
}

func fluxValue(text, kind string) any {
	if text == "" && kind != "string" {
		return nil
	}
	switch kind {
	case "long", "unsignedLong":
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			return whole(i)
		}
	case "double":
		f, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		return f
	case "boolean":
		return text == "true"
	case "base64Binary":
		if data, err := base64.StdEncoding.DecodeString(text); err == nil {
			return data
		}
	}
	return text
}
