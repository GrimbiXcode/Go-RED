// Package csvnode provides the CSV node implementation (Node-RED type ID
// "csv" - named csvnode here to avoid shadowing the imported
// encoding/csv package within this file).
//
// CSV converts msg.payload bidirectionally based on its current type: a
// string is parsed into an array of rows, an array is serialized into a
// CSV string.
package csvnode

import (
	"context"
	"encoding/csv"
	"fmt"
	"sort"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds a CSV node's configuration.
type Node struct {
	// HasHeaderRow, when parsing, treats the first row as field names and
	// produces an array of objects instead of an array of arrays; when
	// serializing, writes Columns (or an object's keys) as a header row.
	HasHeaderRow bool
	// Columns, if set, is used as parse headers (instead of the first row)
	// or as the explicit column order when serializing. If unset when
	// serializing objects, keys are taken from the first row and sorted for
	// determinism (map iteration order is not stable).
	Columns []string
	// Delimiter is a single character, default ","; `\t` is a tab.
	Delimiter string
}

// Receive parses msg.payload if it's a string, or serializes it to a CSV
// string if it's an array, and sends the message on.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	switch payload := msg["payload"].(type) {
	case string, []byte:
		text, _ := base.AsText(payload)
		parsed, err := n.parse(text)
		if err != nil {
			return fmt.Errorf("csv: %w", err)
		}
		msg["payload"] = parsed
	case []interface{}:
		serialized, err := n.serialize(payload)
		if err != nil {
			return fmt.Errorf("csv: %w", err)
		}
		msg["payload"] = serialized
	default:
		return fmt.Errorf("csv: payload must be a string (to parse) or an array (to serialize), got %T", payload)
	}
	out.Send(0, msg)
	return nil
}

// comma is the first character of Delimiter, which may be written as an
// escape (\t).
func (n *Node) comma() (rune, bool) {
	for _, c := range base.Unescape(n.Delimiter) {
		return c, true
	}
	return 0, false
}

func (n *Node) reader(text string) *csv.Reader {
	r := csv.NewReader(strings.NewReader(text))
	if c, ok := n.comma(); ok {
		r.Comma = c
	}
	return r
}

func (n *Node) parse(text string) (interface{}, error) {
	rows, err := n.reader(text).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []interface{}{}, nil
	}

	headers := n.Columns
	dataRows := rows
	if n.HasHeaderRow {
		headers = rows[0]
		dataRows = rows[1:]
	}

	result := make([]interface{}, len(dataRows))
	if len(headers) == 0 {
		for i, row := range dataRows {
			arr := make([]interface{}, len(row))
			for j, cell := range row {
				arr[j] = cell
			}
			result[i] = arr
		}
		return result, nil
	}

	for i, row := range dataRows {
		obj := make(map[string]interface{}, len(headers))
		for j, h := range headers {
			if j < len(row) {
				obj[h] = row[j]
			} else {
				obj[h] = ""
			}
		}
		result[i] = obj
	}
	return result, nil
}

func (n *Node) serialize(rows []interface{}) (string, error) {
	var buf strings.Builder
	w := csv.NewWriter(&buf)
	if c, ok := n.comma(); ok {
		w.Comma = c
	}

	headers := n.Columns
	if len(headers) == 0 && len(rows) > 0 {
		if obj, ok := rows[0].(map[string]interface{}); ok {
			for k := range obj {
				headers = append(headers, k)
			}
			sort.Strings(headers)
		}
	}

	if n.HasHeaderRow && len(headers) > 0 {
		if err := w.Write(headers); err != nil {
			return "", err
		}
	}

	for i, item := range rows {
		var record []string
		switch v := item.(type) {
		case map[string]interface{}:
			record = make([]string, len(headers))
			for j, h := range headers {
				record[j] = fmt.Sprintf("%v", v[h])
			}
		case []interface{}:
			record = make([]string, len(v))
			for j, cell := range v {
				record[j] = fmt.Sprintf("%v", cell)
			}
		default:
			return "", fmt.Errorf("row %d: unsupported type %T, expected an object or array", i, item)
		}
		if err := w.Write(record); err != nil {
			return "", err
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if h, ok := config["hasHeaderRow"].(bool); ok {
		n.HasHeaderRow = h
	}
	n.Columns = nil
	if raw, ok := config["columns"].([]interface{}); ok {
		for _, v := range raw {
			if s, ok := v.(string); ok {
				n.Columns = append(n.Columns, s)
			}
		}
	}
	if d, ok := config["delimiter"].(string); ok {
		n.Delimiter = d
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("csv", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "csv",
		Type:        "csv",
		Name:        "CSV",
		Description: "Converts msg.payload between a CSV string and an array of rows, based on its current type",
		Category:    "parser",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message with a CSV string or an array payload", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message with the converted payload", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"delimiter": {
					Type:    "string",
					Default: ",",
					Label:   "Delimiter",
					Order:   1,
					Widget:  "text",
				},
				"hasHeaderRow": {
					Type:    "boolean",
					Default: false,
					Label:   "First row is the header",
					Order:   2,
					Widget:  "boolean",
				},
				"columns": {
					Type:        "array",
					Default:     []interface{}{},
					Label:       "Column names",
					Placeholder: "name",
					Order:       3,
					Widget:      "stringList",
				},
			},
		},
		Help: "**Converts between CSV text and objects.** A CSV string or buffer becomes an array of objects; an array of objects becomes CSV text.\n\nWith *First row is the header* the names come from the first row, and a header row is written; otherwise *Column names* are used. When writing, *Column names* also set the order. `\\t` as the delimiter is a tab.",
		Icon: "table",
		Tags: []string{"parser", "csv"},
	})
	if err != nil {
		panic(err)
	}
}
