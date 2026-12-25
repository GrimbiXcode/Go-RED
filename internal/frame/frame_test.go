package frame

import (
	"bytes"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// field fills in what the nodes always set.
func field(f Field) Field {
	if f.At == 0 {
		f.At = Next
	}
	if f.Order == "" {
		f.Order = ABCD
	}
	if f.Scale == 0 {
		f.Scale = 1
	}
	return f
}

func layout(t *testing.T, fields ...Field) *Layout {
	t.Helper()
	l := &Layout{}
	for _, f := range fields {
		l.Fields = append(l.Fields, field(f))
	}
	require.NoError(t, l.Check())
	return l
}

func TestFields_BothWays(t *testing.T) {
	for _, c := range []struct {
		field Field
		data  string
		want  any
	}{
		{Field{Type: Uint8}, "FF", 255.0},
		{Field{Type: Int8}, "FF", -1.0},
		{Field{Type: Uint16}, "12 34", 4660.0},
		{Field{Type: Uint16, Order: DCBA}, "34 12", 4660.0},
		{Field{Type: Uint16, Order: BADC}, "34 12", 4660.0},
		{Field{Type: Uint16, Order: CDAB}, "12 34", 4660.0},
		{Field{Type: Int16, Scale: 0.1}, "FF 9C", -10.0},
		{Field{Type: Int16, Scale: 0.1, Offset: -40}, "02 6C", 22.0},
		{Field{Type: Int24}, "FF FF FE", -2.0},
		{Field{Type: Uint24, Order: DCBA}, "03 02 01", 66051.0},
		{Field{Type: Int32, Order: CDAB}, "03 04 01 02", 16909060.0},
		{Field{Type: Int32, Order: BADC}, "02 01 04 03", 16909060.0},
		{Field{Type: Float32}, "41 B8 CC CD", 23.1},
		{Field{Type: Float64, Order: DCBA}, "00 00 00 00 00 00 F8 3F", 1.5},
		{Field{Type: Int64}, "80 00 00 00 00 00 00 00", int64(math.MinInt64)},
		{Field{Type: Uint64}, "FF FF FF FF FF FF FF FF", uint64(math.MaxUint64)},
		{Field{Type: Bits, Length: 1, Bit: 7, Count: 1}, "80", true},
		{Field{Type: Bits, Length: 2, Bit: 4, Count: 8}, "0A B0", 171.0},
		{Field{Type: Bits, Length: 2, Bit: 4, Count: 8, Order: DCBA}, "B0 0A", 171.0},
		{Field{Type: BCD, Length: 3}, "01 23 45", 12345.0},
		{Field{Type: BCD, Length: 3, Order: DCBA, Scale: 0.01}, "45 23 01", 123.45},
		{Field{Type: String, Length: 4}, "4F 4B 00 00", "OK"},
		{Field{Type: String}, "32 30 C2 B0", "20°"},
		{Field{Type: Hex, Length: 2}, "0A FF", "0aff"},
		{Field{Type: Buffer}, "0A FF", []byte{10, 255}},
	} {
		c.field.Name = "x"
		l := layout(t, c.field)
		data, err := ParseHex(c.data)
		require.NoError(t, err)
		got, err := l.Parse(data)
		require.NoError(t, err, "%+v", c.field)
		assert.Equal(t, c.want, got["x"], "%+v", c.field)
		back, err := l.Build(got)
		require.NoError(t, err, "%+v", c.field)
		assert.Equal(t, data, back, "%+v", c.field)
	}

	nan, err := layout(t, Field{Name: "x", Type: Float32}).Parse([]byte{0x7F, 0xC0, 0, 0})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"x": nil}, nan)
	latin, err := layout(t, Field{Name: "x", Type: String}).Parse([]byte{'2', 0xB0})
	require.NoError(t, err)
	assert.Equal(t, "2°", latin["x"])
}

func TestLayout_Telegram(t *testing.T) {
	l := layout(t,
		Field{Type: Fixed, Value: []byte{2}},
		Field{Name: "running", Type: Bits, Length: 1, Bit: 0, Count: 1},
		Field{Name: "mode", Type: Bits, Length: 1, Bit: 4, Count: 3},
		Field{Name: "fault", Type: Bits, Length: 1, Bit: 0, Count: 1}, // taken, so the next byte
		Field{Type: Unused, Length: 1},
		Field{Name: "length", Type: Uint8},
		Field{Name: "text", Type: String, LengthOf: "length"},
		Field{Name: "count", Type: Uint16},
	)
	l.Checksum = Checksum{Method: XOR8, From: 1}
	data, err := l.Build(map[string]any{"running": true, "mode": 5.0, "fault": false, "text": "abc", "count": 258.0, "more": 1.0})
	require.NoError(t, err)
	assert.Equal(t, []byte{2, 0x51, 0, 0, 3, 'a', 'b', 'c', 1, 2, 0x51 ^ 3 ^ 'a' ^ 'b' ^ 'c' ^ 1 ^ 2}, data)
	got, err := l.Parse(data)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"running": true, "mode": 5.0, "fault": false, "length": 3.0, "text": "abc", "count": 258.0}, got)

	broken := bytes.Clone(data)
	broken[5]++
	_, err = l.Parse(broken)
	assert.ErrorContains(t, err, "checksum is wrong")
	l.Checksum = Checksum{}
	broken = data[:len(data)-1]
	_, err = l.Parse(broken[:9])
	assert.ErrorContains(t, err, "count: 9 bytes are too few, it ends at byte 10")
	broken[0] = 3
	_, err = l.Parse(broken)
	assert.ErrorContains(t, err, "field 1: 03 came, 02 belongs here")
	_, err = l.Build(map[string]any{"running": true})
	assert.ErrorContains(t, err, "text: there is no value")
}

func TestLayout_PositionsAndRest(t *testing.T) {
	l := layout(t, Field{Name: "b", Type: Uint8, At: 3}, Field{Name: "a", Type: Uint8, At: 1}, Field{Name: "next", Type: Uint8})
	data := []byte{0, 7, 8, 9, 1, 1}
	got, err := l.Parse(data)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"b": 9.0, "a": 7.0, "next": 8.0}, got)
	back, err := l.Build(got)
	require.NoError(t, err)
	assert.Equal(t, data[:4], back)
	l.Exact = true
	_, err = l.Parse(data)
	assert.ErrorContains(t, err, "6 bytes came, 4 are described")

	l = layout(t, Field{Name: "a", Type: Uint16}, Field{Name: "b", Type: Uint16, At: 1})
	_, err = l.Build(map[string]any{"a": 1.0, "b": 1.0})
	assert.ErrorContains(t, err, "b: byte 1 belongs to another field already")
}

// A length may count words, or the header as well.
func TestLayout_LengthWithAFactor(t *testing.T) {
	l := layout(t, Field{Name: "words", Type: Uint8, Scale: 2, Offset: -2}, Field{Name: "data", Type: Buffer, LengthOf: "words"})
	data, err := l.Build(map[string]any{"data": []byte{1, 2, 3, 4}})
	require.NoError(t, err)
	assert.Equal(t, []byte{3, 1, 2, 3, 4}, data)
	_, err = l.Build(map[string]any{"data": []byte{1}})
	assert.ErrorContains(t, err, "a length of 1 cannot be written")
	_, err = l.Parse([]byte{0, 1})
	assert.ErrorContains(t, err, "words says a length of -2")
}

func TestLayout_Records(t *testing.T) {
	l := layout(t, Field{Name: "id", Type: Uint8}, Field{Name: "v", Type: Int16})
	l.Checksum = Checksum{Method: CRC16Modbus}
	records := []map[string]any{{"id": 1.0, "v": -1.0}, {"id": 2.0, "v": 5.0}}
	data, err := l.BuildAll(records)
	require.NoError(t, err)
	assert.Len(t, data, 8)
	got, err := l.ParseAll(data)
	require.NoError(t, err)
	assert.Equal(t, records, got)
	l.Checksum = Checksum{}
	_, err = l.ParseAll(data[:5])
	assert.ErrorContains(t, err, "record 2: v: 2 bytes are too few")
	records[1]["v"] = 1e6
	_, err = l.BuildAll(records)
	assert.ErrorContains(t, err, "record 2: v: 1e+06 is out of range")
	l.Fields = []Field{field(Field{Name: "rest", Type: Buffer, LengthOf: ""})}
	got, err = l.ParseAll(nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestLayout_Check(t *testing.T) {
	for want, fields := range map[string][]Field{
		"there are no fields":         nil,
		"no field has a value":        {{Type: Unused, Length: 1}},
		"field 1: it needs a name":    {{Type: Uint8}},
		"two with this name":          {{Name: "x", Type: Uint8}, {Name: "x", Type: Uint8}},
		"unknown type":                {{Name: "x", Type: "uint128"}},
		"unknown byte order":          {{Name: "x", Type: Uint8, Order: "ACBD"}},
		"bits 0 to 7":                 {{Name: "x", Type: Bits, Length: 1, Bit: 7, Count: 2}},
		"BCD number has 1 to 7":       {{Name: "x", Type: BCD, Length: 8}},
		"such as 02 FF":               {{Type: Fixed}},
		"give it a length":            {{Name: "x", Type: Buffer}, {Name: "y", Type: Uint8}},
		"neither a number":            {{Name: "x", Type: Buffer, LengthOf: "y"}, {Name: "y", Type: Uint8}},
		"no such position":            {{Name: "x", Type: Uint8, At: -2}},
		"no such length":              {{Name: "x", Type: Buffer, Length: -1}},
		"x: the factor must not be 0": {{Name: "x", Type: Uint8, Scale: math.NaN()}},
	} {
		l := &Layout{}
		for _, f := range fields {
			l.Fields = append(l.Fields, field(f))
		}
		assert.ErrorContains(t, l.Check(), want)
	}
}

func TestBuild_WhatDoesNotFitIsAnError(t *testing.T) {
	for _, c := range []struct {
		field Field
		value any
		want  string
	}{
		{Field{Type: Uint8}, 256.0, "out of range"},
		{Field{Type: Int8}, -129.0, "out of range"},
		{Field{Type: Uint8}, "7", "cannot write string"},
		{Field{Type: Bits, Length: 1, Count: 2}, 4.0, "does not fit into 2 bits"},
		{Field{Type: Bits, Length: 1, Count: 1}, 2.0, "does not fit into 1 bits"},
		{Field{Type: BCD, Length: 1}, 100.0, "too many digits"},
		{Field{Type: BCD, Length: 1}, -1.0, "out of range"},
		{Field{Type: String, Length: 2}, "abc", "3 bytes are too long"},
		{Field{Type: Buffer, Length: 2}, []byte{1}, "needs 2 bytes, not 1"},
		{Field{Type: Hex, Length: 2}, "xy", "not hexadecimal"},
	} {
		c.field.Name = "x"
		_, err := layout(t, c.field).Build(map[string]any{"x": c.value})
		assert.ErrorContains(t, err, c.want, "%+v", c.field)
	}
}

// The check values of the catalogue of CRC algorithms, for "123456789".
func TestChecksums(t *testing.T) {
	for method, want := range map[string][]byte{
		CRC16Modbus: {0x37, 0x4B},
		CRC16CCITT:  {0x29, 0xB1},
		CRC16XModem: {0x31, 0xC3},
		CRC32:       {0xCB, 0xF4, 0x39, 0x26},
		CRC8:        {0xF4},
		Sum8:        {0xDD},
		LRC:         {0x23},
		XOR8:        {0x31},
	} {
		got, err := Checksum{Method: method}.add([]byte("123456789"))
		require.NoError(t, err)
		assert.Equal(t, want, got[9:], method)
		for _, order := range []string{AsUsual, HighFirst, LowFirst} {
			c := Checksum{Method: method, Order: order, From: 2}
			data, err := c.add([]byte("123456789"))
			require.NoError(t, err)
			body, err := c.split(data)
			require.NoError(t, err)
			assert.Equal(t, "123456789", string(body))
		}
	}
	_, err := Checksum{Method: CRC32}.split([]byte{1})
	assert.ErrorContains(t, err, "too few")
	_, err = Checksum{Method: Sum8, From: 5}.split([]byte{1, 2})
	assert.ErrorContains(t, err, "starts at byte 5")
}

func TestParseHex(t *testing.T) {
	for _, s := range []string{"02 ff 10", "02FF10", "0x02, 0xFF, 0x10", "2:ff:10"} {
		got, err := ParseHex(s)
		require.NoError(t, err, s)
		assert.Equal(t, []byte{2, 255, 16}, got, s)
	}
	_, err := ParseHex("02 F10")
	assert.Error(t, err)
}

// Whatever comes, Parse neither panics nor reads what is not there, and Build
// makes the same values of it again.
func FuzzLayout(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, uint8(3))
	f.Add([]byte{0xFF, 0x20, 0x99, 1, 'a', 0, 0, 0, 1}, uint8(1))
	l := &Layout{}
	for _, x := range []Field{
		{Name: "flag", Type: Bits, Length: 2, Bit: 9, Count: 1, Order: DCBA},
		{Name: "code", Type: Bits, Length: 2, Bit: 0, Count: 7, Order: DCBA},
		{Name: "n", Type: Uint8},
		{Name: "body", Type: Hex, LengthOf: "n"},
		{Name: "v", Type: Int24, Order: DCBA, Scale: 0.01},
		{Name: "rest", Type: Buffer},
	} {
		l.Fields = append(l.Fields, field(x))
	}
	if err := l.Check(); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, data []byte, _ uint8) {
		values, err := l.Parse(data)
		if err != nil {
			return
		}
		built, err := l.Build(values)
		require.NoError(t, err)
		again, err := l.Parse(built)
		require.NoError(t, err)
		assert.Equal(t, values, again)
		assert.Len(t, built, len(data))
	})
}
