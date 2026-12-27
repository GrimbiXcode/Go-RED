package logix

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAddress(t *testing.T) {
	for in, want := range map[string]string{
		"Speed":                  "\x91\x05Speed\x00",
		" Program:Main.Go ":      "\x91\x0cProgram:Main\x91\x02Go",
		"Line[3].Motor[300].Amp": "\x91\x04Line\x28\x03\x91\x05Motor\x00\x29\x00\x2c\x01\x91\x03Amp\x00",
		"M[1, 2,70000]":          "\x91\x01M\x00\x28\x01\x28\x02\x2a\x00\x70\x11\x01\x00",
		"Local:1:I.Data.5":       "\x91\x09Local:1:I\x00\x91\x04Data",
		"_x":                     "\x91\x02_x",
	} {
		a, err := ParseAddress(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, string(a.path()), in)
		assert.Equal(t, strings.HasSuffix(in, ".5"), a.bit == 5, in)
	}
	for _, in := range []string{"", " ", ".", "5", "A.", "A..B", "A[", "A[]", "A[-1]", "A[1,2,3,4]", "A[1]B", "A B", "A.64", "A.5.B", "5A", "A[9999999999]", "Größe", "A:", strings.Repeat("a", 201)} {
		_, err := ParseAddress(in)
		assert.Error(t, err, in)
	}
}

func TestParseRoute(t *testing.T) {
	for in, want := range map[string]string{
		"1,0": Slot(0), "1, 3, 2, 10.0.0.5, 1,0": "\x01\x03\x12\x0810.0.0.5\x01\x00", "2,10.0.0.15": "\x12\x0910.0.0.15\x00",
	} {
		route, err := ParseRoute(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, route, in)
	}
	for _, in := range []string{"", "1", "0,1", "15,1", "1,256", "1,x", "x,1", "1,0,2", strings.Repeat("1,0,", 9) + "1,0"} {
		_, err := ParseRoute(in)
		assert.Error(t, err, in)
	}
}

func TestCheck(t *testing.T) {
	for name, change := range map[string]func(*Tag){
		"name": func(t *Tag) { t.Name = "" }, "type": func(t *Tag) { t.Type = "dint" }, "count": func(t *Tag) { t.Count = 0 }, "many": func(t *Tag) { t.Count = 10001 },
		"bits": func(t *Tag) { t.Address.bit, t.Count = 1, 2 }, "factor": func(t *Tag) { t.Scale = 0 },
	} {
		tag := Tag{Name: "a", Address: Address{bit: -1}, Type: Auto, Count: 1, Scale: 1}
		require.NoError(t, tag.Check())
		change(&tag)
		assert.Error(t, tag.Check(), name)
	}
}
