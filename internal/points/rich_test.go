package points

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const png = "\x89PNG\r\n\x1a\n rest"

func TestTables(t *testing.T) {
	rows := []any{map[string]any{"name": "a", "n": 1.0}}
	for _, v := range []any{rows, []map[string]any{{"name": "a", "n": 1}}, `[{"name":"a","n":1}]`, map[string]any{"name": "a", "n": 1}} {
		got, kind, err := normalize(KindTable, v)
		require.NoError(t, err)
		assert.Equal(t, KindTable, kind)
		assert.JSONEq(t, `[{"name":"a","n":1}]`, string(got.(Table)))
	}
	for _, v := range []any{"text", 5, []any{1}, []any{nil}, "null", strings.Repeat("x", 10)} {
		_, _, err := normalize(KindTable, v)
		assert.Error(t, err, "%v", v)
	}
	_, _, err := normalize(KindTable, make([]map[string]any, maxRows+1))
	assert.Error(t, err)
	_, kind, _ := normalize(KindAuto, rows)
	assert.Equal(t, KindTable, kind)
	_, kind, _ = normalize(KindAuto, []any{1.0, 2.0})
	assert.Equal(t, KindText, kind)

	// The same rows again are no change, and nothing panics.
	m := NewManager()
	require.NoError(t, m.WritePoint("t", rows, registry.PointSource{}))
	require.NoError(t, m.WritePoint("t", rows, registry.PointSource{}))
	p, _ := m.Get("t")
	data, err := json.Marshal(p.Value)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"name":"a","n":1}]`, string(data))
}

func TestImages(t *testing.T) {
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(png))
	for _, c := range []struct {
		kind Kind
		v    any
	}{{KindImage, []byte(png)}, {KindAuto, []byte(png)}, {KindImage, url}} {
		got, kind, err := normalize(c.kind, c.v)
		require.NoError(t, err)
		assert.Equal(t, KindImage, kind)
		assert.Equal(t, "image/png", got.(*Image).Type)
		data, _ := json.Marshal(got)
		assert.Equal(t, `"`+got.(*Image).ID+`"`, string(data), "only the ID goes to the dashboard")
	}
	for _, v := range []any{"https://example.com/x.png", "data:image/svg+xml;base64,PHN2Zz4=", []byte("<svg></svg>"), []byte("<html>"), 5, append([]byte(png), make([]byte, maxImageSize)...)} {
		_, _, err := normalize(KindImage, v)
		assert.Error(t, err)
	}
}

func TestForm(t *testing.T) {
	fields := []registry.FormField{
		{Name: "name", Kind: registry.FieldText, Required: true}, {Name: "n", Kind: registry.FieldNumber}, {Name: "on", Kind: registry.FieldBoolean},
		{Name: "size", Kind: registry.FieldSelect, Options: []string{"S", "M"}}, {Name: "day", Kind: registry.FieldDate},
	}
	require.NoError(t, ValidateFields(fields))
	got, err := AcceptForm(fields, map[string]any{"name": "x", "n": 2.0, "size": "M", "day": "2026-02-28", "other": 1})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "x", "n": 2.0, "on": false, "size": "M", "day": "2026-02-28"}, got)
	for _, v := range []any{nil, true, map[string]any{}, map[string]any{"name": " "}, map[string]any{"name": "x", "n": "2"}, map[string]any{"name": "x", "size": "L"}, map[string]any{"name": "x", "day": "2026-02-30"}, map[string]any{"name": "x", "on": 1.0}} {
		_, err := AcceptForm(fields, v)
		assert.ErrorIs(t, err, ErrValue, "%v", v)
	}
	for _, bad := range [][]registry.FormField{nil, {{Name: "", Kind: registry.FieldText}}, {{Name: "a", Kind: "x"}}, {{Name: "a", Kind: registry.FieldSelect}}, {{Name: "a", Kind: registry.FieldText}, {Name: "a", Kind: registry.FieldText}}} {
		assert.Error(t, ValidateFields(bad))
	}

	// The content goes to the flow and nowhere else.
	m, taken, stop := operable(t, Control{Kind: ControlForm, Fields: fields})
	defer stop()
	_, err = m.Operate("p", map[string]any{"name": "secret"}, "ada")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "secret", "on": false}, (<-taken).Value)
	p, _ := m.Get("p")
	assert.Equal(t, true, p.Command.Value)
	// The same form twice is one command, another one replaces it.
	_, err = m.Operate("p", map[string]any{"name": "secret"}, "ada")
	assert.ErrorIs(t, err, ErrPending)
	assert.Empty(t, taken)
	_, err = m.Operate("p", map[string]any{"name": "other"}, "ada")
	require.NoError(t, err)
	assert.Len(t, taken, 1)
}

func TestColumns(t *testing.T) {
	assert.NoError(t, (&Definition{Path: "p", Columns: []Column{{Key: "a"}, {Key: "b", Label: "B"}}}).Validate())
	assert.Error(t, (&Definition{Path: "p", Columns: []Column{{Key: "a"}, {Key: "a"}}}).Validate())
	assert.Error(t, (&Definition{Path: "p", Columns: []Column{{}}}).Validate())
}
