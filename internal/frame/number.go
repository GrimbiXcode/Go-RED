// Package frame turns bytes into named values and back: the fields of a
// telegram, with their type, byte order and factor. The numbers are also those
// of internal/modbus.
package frame

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Types of numbers.
const (
	Uint8   = "uint8"
	Int8    = "int8"
	Uint16  = "uint16"
	Int16   = "int16"
	Uint24  = "uint24"
	Int24   = "int24"
	Uint32  = "uint32"
	Int32   = "int32"
	Uint64  = "uint64"
	Int64   = "int64"
	Float32 = "float32"
	Float64 = "float64"
)

var sizes = map[string]int{Uint8: 1, Int8: 1, Uint16: 2, Int16: 2, Uint24: 3, Int24: 3, Uint32: 4, Int32: 4, Uint64: 8, Int64: 8, Float32: 4, Float64: 8}

// Size is the number of bytes of a type, 0 if it is none of a number.
func Size(typ string) int { return sizes[typ] }

// Number is a number in bytes, the highest first. Its value is what the
// bytes hold times Scale plus Offset.
type Number struct {
	Type          string
	Scale, Offset float64
}

// maxExact is the largest integer up to which float64 holds all of them.
const maxExact = 1 << 53

func (n Number) plain() bool { return n.Scale == 1 && n.Offset == 0 }

// Decode returns the value, or nil for a floating-point number that is none
// (devices say so that they have no value). It is a float64, except whole
// numbers of 64 bits that would lose digits.
func (n Number) Decode(data []byte) any {
	var raw uint64
	for _, b := range data {
		raw = raw<<8 | uint64(b)
	}
	var v float64
	switch {
	case n.Type == Float32:
		// 23.1 and not 23.100000381469727, which is the same number here.
		v, _ = strconv.ParseFloat(strconv.FormatFloat(float64(math.Float32frombits(uint32(raw))), 'g', -1, 32), 64)
	case n.Type == Float64:
		v = math.Float64frombits(raw)
	case strings.HasPrefix(n.Type, "i"):
		shift := 64 - 8*len(data)
		whole := int64(raw<<shift) >> shift
		if n.plain() && (whole > maxExact || whole < -maxExact) {
			return whole
		}
		v = float64(whole)
	default:
		if n.plain() && raw > maxExact {
			return raw
		}
		v = float64(raw)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return n.scaled(v)
}

// scaled applies the factor. One like 0.1 divides by 10 instead: 3 tenths
// are 0.3 and not 0.30000000000000004.
func (n Number) scaled(v float64) float64 {
	if n.plain() {
		return v
	}
	if inverse := math.Round(1 / n.Scale); math.Abs(inverse) > 1 && math.Abs(1/n.Scale-inverse) < 1e-9 {
		return v/inverse + n.Offset
	}
	return v*n.Scale + n.Offset
}

// Encode returns the bytes for v, a float64, int64 or uint64. It must fit the
// type: it is an error and not cut off if it does not.
func (n Number) Encode(v any) ([]byte, error) {
	size := sizes[n.Type]
	number := 0.0
	switch v := v.(type) {
	case float64:
		number = v
	case int64:
		if n.Type == Int64 && n.plain() || n.Type == Uint64 && n.plain() && v >= 0 {
			return binary.BigEndian.AppendUint64(nil, uint64(v)), nil
		}
		number = float64(v)
	case uint64:
		if n.Type == Uint64 && n.plain() {
			return binary.BigEndian.AppendUint64(nil, v), nil
		}
		number = float64(v)
	default:
		return nil, fmt.Errorf("cannot write %T", v)
	}
	raw := (number - n.Offset) / n.Scale
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return nil, errors.New("this is not a number")
	}
	switch n.Type {
	case Float32:
		if math.Abs(raw) > math.MaxFloat32 {
			return nil, fmt.Errorf("%v is out of range", number)
		}
		return binary.BigEndian.AppendUint32(nil, math.Float32bits(float32(raw))), nil
	case Float64:
		return binary.BigEndian.AppendUint64(nil, math.Float64bits(raw)), nil
	}
	raw = math.Round(raw)
	low, high := 0.0, math.Ldexp(1, 8*size)
	if strings.HasPrefix(n.Type, "i") {
		low, high = -math.Ldexp(1, 8*size-1), math.Ldexp(1, 8*size-1)
	}
	if raw < low || raw >= high {
		return nil, fmt.Errorf("%v is out of range", number)
	}
	if math.Abs(raw) > maxExact {
		return nil, fmt.Errorf("%v has more digits than a message can carry exactly", number)
	}
	whole := uint64(raw)
	if raw < 0 {
		whole = uint64(int64(raw))
	}
	return binary.BigEndian.AppendUint64(nil, whole)[8-size:], nil
}

// CheckScale reports a factor that cannot be undone.
func (n Number) CheckScale() error {
	if n.Scale == 0 || math.IsNaN(n.Scale+n.Offset) || math.IsInf(n.Scale+n.Offset, 0) {
		return errors.New("the factor must not be 0")
	}
	return nil
}

// Text returns the text in data, up to the first zero byte and without
// spaces at the end. What is not UTF-8 is taken for Latin-1.
func Text(data []byte) string {
	for i, b := range data {
		if b == 0 {
			data = data[:i]
			break
		}
	}
	if utf8.Valid(data) {
		return strings.TrimRight(string(data), " ")
	}
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return strings.TrimRight(string(runes), " ")
}
