package unit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestConvert(t *testing.T) {
	for _, c := range []struct {
		value    float64
		from, to string
		want     float64
	}{
		{100, "psi", "bar", 6.894757293168}, {1, "bar", "mbar", 1000}, {1013.25, "hPa", "atm", 1}, {25, "°C", "°F", 77}, {-40, "°F", "°C", -40},
		{0, "°C", "K", 273.15}, {21.5, "°C", "°C", 21.5}, {0.1, "°C", "K", 273.25}, {32, "°F", "°C", 0},
		{3.6, "m³/h", "l/s", 1}, {60, "l/min", "m3/h", 3.6}, {1, "gpm", "l/min", 3.785411784}, {90, "km/h", "m/s", 25}, {60, "mph", "km/h", 96.56064},
		{1, "kWh", "MJ", 3.6}, {1, "MWh", "kWh", 1000}, {1500, "rpm", "Hz", 25}, {25, "1/s", "1/min", 1500}, {25, "1/s", "min⁻¹", 1500}, {1, "min-1", "rpm", 1},
		{1, "kWh/m²", "MJ/m2", 3.6}, {5, "kWh/(m²·d)", "Wh/(m²·d)", 5000}, {1, "kNm", "N·m", 1000}, {1, "Nm³/h", "Nl/min", 1000.0 / 60},
		{2, "m²", "cm²", 20000}, {1, "t/h", "kg/s", 1.0 / 3.6}, {5, "%", "ppm", 50000}, {1, "μm", "um", 1}, {1, "Ah", "mAh", 1000}, {0.1, "kW", "W", 100}, {1, "V·A", "W", 1},
	} {
		from, err := parse(c.from)
		require.NoError(t, err, c.from)
		to, err := parse(c.to)
		require.NoError(t, err, c.to)
		assert.Equal(t, from.dim, to.dim, "%s %s", c.from, c.to)
		assert.InEpsilon(t, c.want+1000, convert(c.value, from, to)+1000, 1e-12, "%v %s in %s", c.value, c.from, c.to)
	}
	psi, _ := parse("mbar")
	bar, _ := parse("bar")
	assert.Equal(t, 0.3, convert(300, psi, bar), "no digits that only come from the calculation")
	assert.Zero(t, convert(0, psi, bar))
	for _, bad := range []string{"", "pcs", "m/", "m³/x", "°C/h", "bar(g)", "2"} {
		_, err := parse(bad)
		assert.Error(t, err, bad)
	}
	assert.NotContains(t, names(), "")
}

// Quantities that only look alike.
func TestDifferentDimensions(t *testing.T) {
	for a, b := range map[string]string{"Nm³": "m³", "bar": "°C", "m": "m²", "kW": "kWh", "A": "V", "mN": "Nm"} {
		x, err := parse(a)
		require.NoError(t, err)
		y, err := parse(b)
		require.NoError(t, err)
		assert.NotEqual(t, x.dim, y.dim, "%s %s", a, b)
	}
}

func run(t *testing.T, config map[string]any, msg registry.Msg) (registry.Msg, error) {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	return nodetest.Single(t, t.Context(), n, msg)
}

func TestNode(t *testing.T) {
	to := map[string]any{"to": []any{"bar", " °C"}}
	msg, err := run(t, to, registry.Msg{"payload": "100", "unit": "psi"})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": 6.894757293168, "unit": "bar"}, msg)

	msg, err = run(t, map[string]any{"to": []any{"kPa"}, "from": "bar", "value": map[string]any{"type": "msg", "path": "payload.p"}}, registry.Msg{"payload": map[string]any{"p": 2.0}})
	require.NoError(t, err)
	assert.Equal(t, registry.Msg{"payload": map[string]any{"p": 200.0}, "unit": "kPa"}, msg)

	msg, err = run(t, to, registry.Msg{
		"payload": map[string]any{"p": 1000.0, "t": 68.0, "n": 3.0, "on": true, "gone": nil},
		"units":   map[string]any{"p": "mbar", "t": "°F", "n": "pcs", "gone": "bar", "missing": "bar", "on": ""},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"p": 1.0, "t": 20.0, "n": 3.0, "on": true, "gone": nil}, msg["payload"])
	assert.Equal(t, map[string]any{"p": "bar", "t": "°C", "n": "pcs", "gone": "bar", "missing": "bar", "on": ""}, msg["units"])

	for want, msg := range map[string]registry.Msg{
		"has no msg.unit": {"payload": 1.0}, "not a number": {"payload": "x", "unit": "psi"}, `"pcs" is not a known`: {"payload": 1.0, "unit": "pcs"},
		"m cannot be converted into bar or °C": {"payload": 1.0, "unit": "m"}, "does not exist": {}, "in msg.units": {"payload": map[string]any{}},
		"p is not a number": {"payload": map[string]any{"p": "x"}, "units": map[string]any{"p": "psi"}},
	} {
		n := &Node{}
		require.NoError(t, n.SetConfig(to))
		_, err := nodetest.Run(t.Context(), n, msg)
		assert.ErrorContains(t, err, want)
	}
}

func TestMistakes(t *testing.T) {
	for want, config := range map[string]map[string]any{
		"is required": {}, "not a known unit": {"to": []any{"x"}}, "measure the same": {"to": []any{"bar", "psi"}}, `"y" is not`: {"to": []any{"bar"}, "from": "y"},
	} {
		assert.ErrorContains(t, (&Node{}).SetConfig(config), want)
	}
}
