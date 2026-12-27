package s7

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAddress(t *testing.T) {
	for text, want := range map[string]struct {
		area           Area
		db, byte_, bit int
		typ            string
	}{
		"DB1.DBD4":            {DataBlock, 1, 4, 0, DWord},
		"%db12.dbw10":         {DataBlock, 12, 10, 0, Word},
		"DB1.DBX0.7":          {DataBlock, 1, 0, 7, Bool},
		"DB1.DBB3":            {DataBlock, 1, 3, 0, Byte},
		"DB1.4":               {DataBlock, 1, 4, 0, ""},
		"DB1.4.0":             {DataBlock, 1, 4, 0, ""},
		" DB65535 . DBB65535": {DataBlock, 65535, 65535, 0, Byte},
		"M10.1":               {Memory, 0, 10, 1, Bool},
		"MD20":                {Memory, 0, 20, 0, DWord},
		"E0.3":                {Inputs, 0, 0, 3, Bool},
		"IW64":                {Inputs, 0, 64, 0, Word},
		"AB2":                 {Outputs, 0, 2, 0, Byte},
		"Q0.0":                {Outputs, 0, 0, 0, Bool},
		"DB5,REAL8":           {DataBlock, 5, 8, 0, Real},
		"DB5,X1.2":            {DataBlock, 5, 1, 2, Bool},
		"DB5,STRING20.30":     {DataBlock, 5, 20, 0, String},
	} {
		a, err := ParseAddress(text)
		require.NoError(t, err, text)
		assert.Equal(t, []any{want.area, want.db, want.byte_, want.bit, want.typ}, []any{a.Area, a.DB, a.Byte, a.Bit, a.Type()}, text)
	}
	for _, bad := range []string{"", "DB1", "DB0.DBW0", "DB70000.DBW0", "DB1.DBW70000", "DB1.DBX0", "DB1.DBX0.8", "DB1.DBW0.1", "M10", "X1.0", "MW", "T5", "DB1,REAL4.3", "DB1,NIX4", "DB1,X4", "DB1.DBD-4", "DB1.DBD4;"} {
		_, err := ParseAddress(bad)
		assert.Error(t, err, bad)
	}
}

func tagOf(t *testing.T, address, typ string, length int) Tag {
	t.Helper()
	a, err := ParseAddress(address)
	require.NoError(t, err)
	tag := Tag{Name: address, Address: a, Type: typ, Length: length, Scale: 1}
	require.NoError(t, tag.Complete())
	return tag
}

func TestCompleteFindsMistakes(t *testing.T) {
	for _, c := range []struct {
		address, typ string
		length       int
	}{
		{"DB1.4", "", 0}, {"DB1.DBW2", Real, 0}, {"DB1.DBD2", Int, 0}, {"M0.0", Int, 0}, {"MB0", Bool, 0}, {"DB1.DBX0.1", Real, 0},
		{"DB1.0", String, 0}, {"DB1.0", String, 255}, {"DB1.0", "text", 0}, {"DB1,INT2", Real, 0}, {"DB1.DBB65535", Int, 0},
	} {
		a, err := ParseAddress(c.address)
		require.NoError(t, err)
		tag := Tag{Name: "x", Address: a, Type: c.typ, Length: c.length, Scale: 1}
		assert.Error(t, tag.Complete(), "%+v", c)
	}
	assert.Equal(t, Real, tagOf(t, "DB1.DBD4", Real, 0).Type)
	assert.Equal(t, 30, tagOf(t, "DB1,STRING20.30", "", 0).Length)
	assert.Equal(t, String, tagOf(t, "DB1.DBX20.0", String, 5).Type, "as the offset is shown")
	zero := Tag{Name: "x", Address: Address{Area: Memory, size: 'W'}}
	assert.Error(t, zero.Complete(), "a factor of 0")
}
