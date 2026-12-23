package modbus

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		tag  Tag
		data []byte
		want any
	}{
		{Tag{Type: Uint16}, []byte{0xff, 0xfe}, 65534.0},
		{Tag{Type: Int16}, []byte{0xff, 0xfe}, -2.0},
		{Tag{Type: Int16, Order: DCBA}, []byte{0xff, 0xfe}, -2.0}, // only longer numbers have an order
		{Tag{Type: Uint32, Order: ABCD}, []byte{1, 2, 3, 4}, float64(0x01020304)},
		{Tag{Type: Uint32, Order: CDAB}, []byte{3, 4, 1, 2}, float64(0x01020304)},
		{Tag{Type: Uint32, Order: BADC}, []byte{2, 1, 4, 3}, float64(0x01020304)},
		{Tag{Type: Uint32, Order: DCBA}, []byte{4, 3, 2, 1}, float64(0x01020304)},
		{Tag{Type: Int32, Order: ABCD}, []byte{0xff, 0xff, 0xff, 0xff}, -1.0},
		{Tag{Type: Uint64, Order: CDAB}, []byte{7, 8, 5, 6, 3, 4, 0, 0}, float64(0x030405060708)},
		{Tag{Type: Uint64, Order: ABCD}, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, uint64(math.MaxUint64)},
		{Tag{Type: Int64, Order: DCBA}, []byte{1, 0, 0, 0, 0, 0, 0, 0x80}, int64(math.MinInt64 + 1)},
		{Tag{Type: Float32, Order: ABCD}, []byte{0x41, 0xb8, 0xcc, 0xcd}, 23.1},
		{Tag{Type: Float32, Order: CDAB}, []byte{0xcc, 0xcd, 0x41, 0xb8}, 23.1},
		{Tag{Type: Float32, Order: ABCD}, []byte{0x7f, 0xc0, 0, 0}, nil},
		{Tag{Type: Float64, Order: ABCD}, []byte{0x3f, 0xb9, 0x99, 0x99, 0x99, 0x99, 0x99, 0x9a}, 0.1},
		{Tag{Type: Uint16, Scale: 0.1}, []byte{0, 3}, 0.3},
		{Tag{Type: Uint16, Scale: 0.001, Offset: -1}, []byte{0x07, 0xd0}, 1.0},
		{Tag{Type: Int16, Scale: 2.5, Offset: 10}, []byte{0, 4}, 20.0},
		{Tag{Type: Int16, Scale: -1}, []byte{0, 4}, -4.0},
		{Tag{Type: Bit, Bit: 3}, []byte{0, 8}, true},
		{Tag{Type: Bit, Bit: 11}, []byte{0, 8}, false},
		{Tag{Type: String}, []byte("PM 1\x00x"), "PM 1"},
		{Tag{Type: String}, []byte("PM 1  "), "PM 1"},
		{Tag{Type: String}, []byte{'2', 0xb0, 'C', ' '}, "2°C"},
	} {
		if c.tag.Scale == 0 {
			c.tag.Scale = 1
		}
		assert.Equal(t, c.want, c.tag.decode(c.data), "%+v %x", c.tag, c.data)
	}
}

func TestEncodeIsTheReverse(t *testing.T) {
	for _, typ := range []string{Int16, Uint16, Int32, Uint32, Int64, Uint64, Float32, Float64} {
		for _, order := range []string{ABCD, CDAB, BADC, DCBA} {
			for _, scale := range []float64{1, 0.1, 5} {
				tag := Tag{Name: "x", Type: typ, Order: order, Scale: scale, Offset: 5}
				for _, v := range []float64{5, 25, 1005} {
					data, err := tag.encodeNumber(v)
					require.NoError(t, err)
					assert.Len(t, data, 2*sizes[typ])
					assert.Equal(t, v, tag.decode(data), "%+v", tag)
				}
			}
		}
	}
	tag := Tag{Name: "x", Type: Int16, Scale: 1}
	data, err := tag.encodeNumber(-2)
	require.NoError(t, err)
	assert.Equal(t, []byte{0xff, 0xfe}, data)
}

func TestEncodeRefusesWhatDoesNotFit(t *testing.T) {
	for typ, values := range map[string][]float64{
		Uint16: {-1, 65536, math.NaN(), math.Inf(1)}, Int16: {-32769, 32768}, Uint32: {-1, 1 << 32}, Int32: {-1<<31 - 1, 1 << 31},
		Uint64: {-1, 1 << 60, 1e20}, Int64: {-1 << 60, 1e19}, Float32: {1e39},
	} {
		for _, v := range values {
			_, err := Tag{Name: "x", Type: typ, Scale: 1}.encodeNumber(v)
			assert.Error(t, err, "%s %v", typ, v)
		}
	}
	for typ, v := range map[string]float64{Uint16: 65535, Int16: -32768, Uint32: 1<<32 - 1, Int32: -1 << 31, Uint64: maxExact} {
		_, err := Tag{Name: "x", Type: typ, Scale: 1}.encodeNumber(v)
		assert.NoError(t, err, "%s %v", typ, v)
	}
	text := Tag{Name: "x", Type: String, Length: 2}
	_, err := text.encodeString("12345")
	assert.Error(t, err)
	data, err := text.encodeString("123")
	require.NoError(t, err)
	assert.Equal(t, []byte("123\x00"), data)
}

func TestCheckAndPrepare(t *testing.T) {
	good := Tag{Name: "x", Area: Holding, Type: Uint16, Scale: 1}
	require.NoError(t, good.Check())
	for _, change := range []func(*Tag){
		func(t *Tag) { t.Name = "" }, func(t *Tag) { t.Area = "x" }, func(t *Tag) { t.Type = "x" }, func(t *Tag) { t.Address = -1 },
		func(t *Tag) { t.Address = 65536 }, func(t *Tag) { t.Address, t.Type = 65535, Uint32 }, func(t *Tag) { t.Scale = 0 },
		func(t *Tag) { t.Type = String }, func(t *Tag) { t.Type, t.Length = String, 124 }, func(t *Tag) { t.Type, t.Bit = Bit, 16 },
	} {
		bad := good
		change(&bad)
		assert.Error(t, bad.Check(), "%+v", bad)
	}
	for _, c := range []struct {
		area, typ string
		value     any
	}{{Input, Uint16, 1.0}, {Discrete, "", true}, {Coil, "", 1.0}, {Holding, Uint16, "1"}, {Holding, String, 1.0}, {Holding, Uint16, true}, {Holding, Bit, 1.0}, {Holding, Uint16, nil}} {
		tag := good
		tag.Area, tag.Type, tag.Length = c.area, c.typ, 1
		_, err := tag.Prepare(c.value)
		assert.Error(t, err, "%+v", c)
	}
	w, err := good.Prepare(1.0)
	require.NoError(t, err)
	line := NewLine(nil, false, 0)
	line.Close()
	err = (&Client{Line: line}).Write(context.Background(), []Write{w})
	assert.ErrorContains(t, err, "writing x: not connected")
}

func TestCRC(t *testing.T) {
	assert.Equal(t, []byte{1, 3, 0, 0, 0, 10, 0xc5, 0xcd}, appendCRC([]byte{1, 3, 0, 0, 0, 10})) // an example in the specification of many devices
}
