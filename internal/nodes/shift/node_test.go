package shift

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestShift(t *testing.T) {
	c := &workcalendar.Node{}
	require.NoError(t, c.SetConfig(map[string]any{"zone": "Asia/Tokyo",
		"holidays": []any{map[string]any{"name": "New Year", "day": "01-01"}},
		"shifts":   []any{map[string]any{"name": "night", "from": "22:00", "to": "06:00"}}}))
	n := &Node{now: func() time.Time { return time.Date(2027, 1, 4, 20, 0, 0, 0, time.UTC) }}
	assert.Error(t, n.SetConfig(nil))
	require.NoError(t, n.SetConfig(map[string]any{"calendar": "c"}))
	ctx := nodetest.Context(nodetest.Nodes(map[string]registry.Node{"c": c}))

	out, err := nodetest.Ports(ctx, n, registry.Msg{"payload": 1.0})
	require.NoError(t, err)
	assert.Equal(t, "night", out["0"]["shift"].(map[string]any)["name"])
	assert.Equal(t, "2027-01-04", out["0"]["shift"].(map[string]any)["day"])
	assert.Equal(t, map[string]any{"day": "2027-01-05", "workday": true, "holiday": ""}, out["0"]["calendar"])

	out, err = nodetest.Ports(ctx, n, registry.Msg{"timestamp": "2027-01-01T03:00:00Z", "shift": "old"})
	require.NoError(t, err)
	assert.NotContains(t, out["1"], "shift")
	assert.Equal(t, map[string]any{"day": "2027-01-01", "workday": false, "holiday": "New Year"}, out["1"]["calendar"])

	_, err = nodetest.Ports(ctx, n, registry.Msg{"timestamp": "x"})
	assert.Error(t, err)
	_, err = nodetest.Ports(nodetest.Context(nodetest.Nodes(nil)), n, registry.Msg{})
	assert.ErrorContains(t, err, "does not exist")
}
