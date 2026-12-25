package nodes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The nodes that parse text take it from a buffer too, because that is what
// file in and tcp in deliver.
func TestParsersTakeBuffers(t *testing.T) {
	for typ, c := range map[string]struct {
		config map[string]any
		text   string
	}{
		"json": {map[string]any{}, `{"a":1}`},
		"yaml": {map[string]any{}, "a: 1"},
		"csv":  {map[string]any{"header": true}, "a,b\n1,2\n"},
		"xml":  {map[string]any{}, "<a>1</a>"},
		"html": {map[string]any{"selector": "p", "tag": "p"}, "<div><p>x</p></div>"},
	} {
		parse := func(payload any) any {
			node, err := registry.GetGlobalRegistry().InitializeNode(typ, c.config)
			require.NoError(t, err)
			out, err := nodetest.Single(t, context.Background(), node.(registry.InputNode), registry.Msg{"payload": payload})
			require.NoError(t, err, typ)
			return out["payload"]
		}
		want := parse(c.text)
		assert.NotEqual(t, c.text, want, typ)
		assert.Equal(t, want, parse([]byte(c.text)), typ)
	}
}
