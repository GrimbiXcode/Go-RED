package knx_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/knx"
)

func TestAddresses(t *testing.T) {
	for text, want := range map[string]knx.Group{"1/2/3": 0x0a03, " 1/515 ": 0x0a03, "2563": 0x0a03, "31/7/255": 0xffff} {
		g, err := knx.ParseGroup(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, g, text)
	}
	assert.Equal(t, "1/2/3", knx.Group(0x0a03).String())
	for _, bad := range []string{"", "0/0/0", "0", "32/0/0", "1/8/0", "1/0/256", "1/2048", "65536", "1/2/3/4", "a", "-1", "1/+2/3"} {
		_, err := knx.ParseGroup(bad)
		assert.Error(t, err, bad)
	}
	i, err := knx.ParseIndividual("15.15.250")
	require.NoError(t, err)
	assert.Equal(t, "15.15.250", i.String())
	for _, bad := range []string{"", "16.0.0", "1.16.1", "1.1.256", "0.0.0", "1/1/1"} {
		_, err := knx.ParseIndividual(bad)
		assert.Error(t, err, bad)
	}
}

func TestTypes(t *testing.T) {
	for text, want := range map[string]knx.Type{"": {}, "9.001": {Main: 9, Sub: 1}, "9": {Main: 9}, "DPST-9-1": {Main: 9, Sub: 1}, "dpt-1": {Main: 1}, "DPT 5.010": {}, "14.056": {Main: 14, Sub: 56}} {
		got, err := knx.ParseType(text)
		if text == "DPT 5.010" {
			assert.Error(t, err)
			continue
		}
		require.NoError(t, err, text)
		assert.Equal(t, want, got, text)
	}
	assert.Equal(t, "9.001", knx.Type{Main: 9, Sub: 1}.String())
	assert.Equal(t, "°C", knx.Type{Main: 9, Sub: 1}.Unit())
	for _, bad := range []string{"x", "21.001", "9.", "1.2.3"} {
		_, err := knx.ParseType(bad)
		assert.Error(t, err, bad)
	}
}

func small(v uint8) knx.Data     { return knx.Data{Small: v} }
func bytes(b ...byte) knx.Data   { return knx.Data{Bytes: b} }
func typ(main, sub int) knx.Type { return knx.Type{Main: main, Sub: sub} }

func TestValuesBothWays(t *testing.T) {
	for _, c := range []struct {
		t     knx.Type
		value any
		data  knx.Data
	}{
		{typ(1, 1), true, small(1)}, {typ(1, 8), false, small(0)},
		{typ(2, 1), map[string]any{"control": true, "value": false}, small(2)},
		{typ(3, 7), map[string]any{"control": true, "step": 3.0}, small(11)},
		{typ(4, 1), "A", bytes('A')}, {typ(4, 2), "é", bytes(0xe9)},
		{typ(5, 1), 100.0, bytes(255)}, {typ(5, 1), 50.2, bytes(128)}, {typ(5, 3), 180.7, bytes(128)}, {typ(5, 10), 200.0, bytes(200)},
		{typ(6, 10), -3.0, bytes(0xfd)}, {typ(7, 13), 1000.0, bytes(3, 0xe8)}, {typ(7, 3), 1230.0, bytes(0, 123)}, {typ(8, 10), -12.34, bytes(0xfb, 0x2e)},
		{typ(9, 1), 21.5, bytes(0x0c, 0x33)}, {typ(9, 1), -30.0, bytes(0x8a, 0x24)}, {typ(9, 4), 670433.28, bytes(0x7f, 0xfe)}, {typ(9, 1), 0.0, bytes(0, 0)},
		{typ(11, 1), "2026-12-31", bytes(31, 12, 26)}, {typ(11, 1), "1995-01-02", bytes(2, 1, 95)},
		{typ(12, 1), 4294967295.0, bytes(255, 255, 255, 255)}, {typ(13, 10), -1.0, bytes(255, 255, 255, 255)}, {typ(14, 56), 23.1, bytes(0x41, 0xb8, 0xcc, 0xcd)},
		{typ(16, 1), "Tür auf", bytes('T', 0xfc, 'r', ' ', 'a', 'u', 'f', 0, 0, 0, 0, 0, 0, 0)},
		{typ(17, 1), 1.0, bytes(0)}, {typ(18, 1), map[string]any{"scene": 64.0, "learn": true}, bytes(0xbf)},
		{typ(20, 102), 3.0, bytes(3)}, {typ(29, 10), int64(9007199254740993), bytes(0, 32, 0, 0, 0, 0, 0, 1)}, {typ(232, 600), "#ff8800", bytes(255, 0x88, 0)},
		{typ(0, 0), 5.0, small(5)}, {typ(0, 0), []byte{1, 2}, bytes(1, 2)},
	} {
		data, err := c.t.Encode(c.value)
		require.NoError(t, err, "%s %v", c.t, c.value)
		assert.Equal(t, c.data, data, "%s %v", c.t, c.value)
		value, err := c.t.Decode(c.data)
		require.NoError(t, err)
		assert.Equal(t, c.value, value, "%s %v", c.t, c.data)
	}
}

func TestEveryPercentAndFloatComesBack(t *testing.T) {
	for _, typ := range []knx.Type{typ(5, 1), typ(5, 3)} {
		for b := range 256 {
			v, err := typ.Decode(bytes(byte(b)))
			require.NoError(t, err)
			back, err := typ.Encode(v)
			require.NoError(t, err)
			assert.Equal(t, bytes(byte(b)), back, "%v", v)
		}
	}
	// The same number can have several forms, so compare the numbers.
	for raw := range 0x10000 {
		v, err := typ(9, 1).Decode(bytes(byte(raw>>8), byte(raw)))
		require.NoError(t, err)
		if v == nil {
			assert.Equal(t, 0x7fff, raw)
			continue
		}
		data, err := typ(9, 1).Encode(v)
		require.NoError(t, err)
		if back, _ := typ(9, 1).Decode(data); back != v {
			t.Fatalf("%v became %v", v, back)
		}
	}
}

func TestTimes(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	old := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = old })
	at := time.Date(2026, 7, 1, 13, 45, 30, 0, zone) // a Wednesday
	for _, value := range []any{float64(at.UnixMilli()), at.UTC().Format(time.RFC3339), at.UTC()} {
		data, err := typ(10, 1).Encode(value)
		require.NoError(t, err)
		assert.Equal(t, bytes(3<<5|13, 45, 30), data)
		data, err = typ(11, 1).Encode(value)
		require.NoError(t, err)
		assert.Equal(t, bytes(1, 7, 26), data)
		data, err = typ(19, 1).Encode(value)
		require.NoError(t, err)
		assert.Equal(t, bytes(126, 7, 1, 3<<5|13, 45, 30, 0x21, 0), data)
		text, err := typ(19, 1).Decode(data)
		require.NoError(t, err)
		assert.Equal(t, "2026-07-01T13:45:30", text)
	}
	data, err := typ(10, 1).Encode("13:45")
	require.NoError(t, err)
	assert.Equal(t, bytes(13, 45, 0), data, "without a day")
	text, _ := typ(10, 1).Decode(bytes(3<<5|13, 45, 30))
	assert.Equal(t, "13:45:30", text)
	none, err := typ(19, 1).Decode(bytes(0, 0, 0, 0, 0, 0, 0x80, 0))
	require.NoError(t, err)
	assert.Nil(t, none, "a clock that is not set")
}

func TestWhatDoesNotFit(t *testing.T) {
	object := func(k string, v any, k2 string, v2 any) map[string]any { return map[string]any{k: v, k2: v2} }
	for _, c := range []struct {
		t     knx.Type
		value any
	}{
		{typ(1, 1), "on"}, {typ(1, 1), 2.0}, {typ(1, 1), nil}, {typ(2, 1), true}, {typ(2, 1), object("control", true, "value", nil)}, {typ(3, 7), object("control", true, "step", 8.0)},
		{typ(4, 1), ""}, {typ(4, 1), "AB"}, {typ(4, 1), "é"}, {typ(5, 1), 101.0}, {typ(5, 1), -1.0}, {typ(5, 1), math.NaN()}, {typ(5, 1), "50"}, {typ(5, 10), 256.0},
		{typ(9, 1), 700000.0}, {typ(9, 1), math.NaN()}, {typ(9, 1), "21"}, {typ(10, 1), "25:00"}, {typ(10, 1), true}, {typ(11, 1), "1980-01-01"}, {typ(11, 1), "31.12.2026"}, {typ(19, 1), "1800-01-01T00:00:00"},
		{typ(16, 0), "Tür"}, {typ(16, 1), "€"}, {typ(16, 1), "fünfzehn Zeichen"}, {typ(16, 1), 5.0}, {typ(17, 1), 0.0}, {typ(17, 1), 65.0}, {typ(18, 1), 5.0},
		{typ(232, 600), "ff8800"}, {typ(232, 600), "#ff880"}, {typ(232, 600), "#gg8800"}, {typ(0, 0), 64.0}, {typ(0, 0), []byte{}}, {typ(0, 0), make([]byte, 15)}, {typ(0, 0), "x"},
	} {
		_, err := c.t.Encode(c.value)
		assert.Error(t, err, "%s %v", c.t, c.value)
	}
	for _, c := range []struct {
		t knx.Type
		d knx.Data
	}{{typ(9, 1), small(1)}, {typ(9, 1), bytes(1)}, {typ(1, 1), bytes(1)}, {typ(14, 1), bytes(1, 2)}, {typ(5, 1), small(0)}} {
		_, err := c.t.Decode(c.d)
		assert.Error(t, err, "%s", c.t)
	}
}

func TestETS(t *testing.T) {
	tags, err := knx.ParseETS("\ufeff" + `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<GroupAddress-Export xmlns="http://knx.org/xml/ga-export/01">
  <GroupRange Name="Licht" RangeStart="1" RangeEnd="2047">
    <GroupRange Name="EG" RangeStart="1" RangeEnd="255">
      <GroupAddress Name="Büro &amp; Flur" Address="0/0/1" DPTs="DPST-1-1" />
      <GroupAddress Name="Status" Address="0/0/2" DPTs="DPST-1-11 DPST-5-1" />
    </GroupRange>
  </GroupRange>
  <GroupRange Name="Klima"><GroupAddress Name="Status" Address="2305" DPTs="DPST-9-1" Description="x" /><GroupAddress Name="" Address="2306"/><GroupAddress Name="Alarm" Address="2307" DPTs="DPST-219-1"/></GroupRange>
</GroupAddress-Export>`)
	require.NoError(t, err)
	assert.Equal(t, []knx.Tag{
		{Name: "Büro & Flur", Group: 1, Type: typ(1, 1)}, {Name: "Status (0/0/2)", Group: 2, Type: typ(1, 11)},
		{Name: "Status (1/1/1)", Group: 2305, Type: typ(9, 1), Unit: "°C"}, {Name: "1/1/2", Group: 2306}, {Name: "Alarm", Group: 2307},
	}, tags)
	for _, bad := range []string{"", "x", "<a/>", "<GroupAddress-Export><GroupAddress", `<GroupAddress-Export><GroupAddress Name="a" Address="x"/></GroupAddress-Export>`,
		`<GroupAddress-Export><GroupAddress Name="a" Address="1"/><GroupAddress Name="b" Address="1"/></GroupAddress-Export>`} {
		_, err := knx.ParseETS(bad)
		assert.Error(t, err, bad)
	}
}
