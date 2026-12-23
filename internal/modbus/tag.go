package modbus

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Types of values in registers.
const (
	Int16   = "int16"
	Uint16  = "uint16"
	Int32   = "int32"
	Uint32  = "uint32"
	Int64   = "int64"
	Uint64  = "uint64"
	Float32 = "float32"
	Float64 = "float64"
	Bit     = "bit"
	String  = "string"
)

var sizes = map[string]int{Int16: 1, Uint16: 1, Bit: 1, Int32: 2, Uint32: 2, Float32: 2, Int64: 4, Uint64: 4, Float64: 4}

// Orders of the bytes of a value of 32 bits, ABCD being the highest first.
// Values of 64 bits follow the same pattern.
const (
	ABCD = "ABCD"
	CDAB = "CDAB" // registers swapped
	BADC = "BADC" // bytes in each register swapped
	DCBA = "DCBA" // both
)

// Tag is a value of a device with a name.
type Tag struct {
	Name    string
	Area    string
	Address int    // counted from 0
	Type    string // in registers; coils and discrete inputs are booleans
	Length  int    // of a String, in registers
	Bit     int    // of a Bit, 0 is the lowest
	Order   string
	// The value is the number in the device times Scale plus Offset.
	Scale, Offset float64
	Unit          string
}

func (t Tag) bits() bool { return t.Area == Coil || t.Area == Discrete }

// Count is the number of registers or bits of the tag.
func (t Tag) Count() int {
	switch {
	case t.bits():
		return 1
	case t.Type == String:
		return t.Length
	}
	return sizes[t.Type]
}

// Check reports what is wrong with the tag.
func (t Tag) Check() error {
	_, known := functions[t.Area]
	switch {
	case t.Name == "":
		return fmt.Errorf("a value has no name")
	case !known:
		return fmt.Errorf("%s: unknown kind %q", t.Name, t.Area)
	case !t.bits() && t.Type != String && sizes[t.Type] == 0:
		return fmt.Errorf("%s: unknown type %q", t.Name, t.Type)
	case !t.bits() && t.Type == String && (t.Length < 1 || t.Length > MaxWriteRegisters):
		return fmt.Errorf("%s: a text has 1 to %d registers", t.Name, MaxWriteRegisters)
	case !t.bits() && t.Type == Bit && (t.Bit < 0 || t.Bit > 15):
		return fmt.Errorf("%s: a register has the bits 0 to 15", t.Name)
	case t.Address < 0 || t.Address+t.Count() > 1<<16:
		return fmt.Errorf("%s: there is no such address", t.Name)
	case t.Scale == 0 || math.IsNaN(t.Scale+t.Offset) || math.IsInf(t.Scale+t.Offset, 0):
		return fmt.Errorf("%s: the factor must not be 0", t.Name)
	}
	return nil
}

// arrange turns the bytes of a value from the device's order into ABCD and
// back.
func arrange(data []byte, order string) []byte {
	out := slices.Clone(data)
	if len(data) < 4 {
		return out
	}
	if order == CDAB || order == DCBA {
		for i, j := 0, len(out)-2; i < j; i, j = i+2, j-2 {
			out[i], out[i+1], out[j], out[j+1] = out[j], out[j+1], out[i], out[i+1]
		}
	}
	if order == BADC || order == DCBA {
		for i := 0; i < len(out); i += 2 {
			out[i], out[i+1] = out[i+1], out[i]
		}
	}
	return out
}

const maxExact = 1 << 53

// decode returns the value of the tag's registers: a number, a boolean for a
// Bit, a string, or nil for a floating-point number that is none (devices
// say so that they have no value). Numbers are float64, except whole ones of
// 64 bits that would lose digits.
func (t Tag) decode(data []byte) any {
	switch t.Type {
	case String:
		if i := slices.Index(data, 0); i >= 0 {
			data = data[:i]
		}
		if utf8.Valid(data) {
			return strings.TrimRight(string(data), " ")
		}
		runes := make([]rune, len(data)) // Latin-1
		for i, b := range data {
			runes[i] = rune(b)
		}
		return strings.TrimRight(string(runes), " ")
	case Bit:
		return binary.BigEndian.Uint16(data)>>t.Bit&1 == 1
	}
	data = arrange(data, t.Order)
	plain := t.Scale == 1 && t.Offset == 0
	var v float64
	switch t.Type {
	case Int16:
		v = float64(int16(binary.BigEndian.Uint16(data)))
	case Uint16:
		v = float64(binary.BigEndian.Uint16(data))
	case Int32:
		v = float64(int32(binary.BigEndian.Uint32(data)))
	case Uint32:
		v = float64(binary.BigEndian.Uint32(data))
	case Int64:
		n := int64(binary.BigEndian.Uint64(data))
		if plain && (n > maxExact || n < -maxExact) {
			return n
		}
		v = float64(n)
	case Uint64:
		n := binary.BigEndian.Uint64(data)
		if plain && n > maxExact {
			return n
		}
		v = float64(n)
	case Float32:
		// 23.1 and not 23.100000381469727, which is the same number here.
		f := math.Float32frombits(binary.BigEndian.Uint32(data))
		v, _ = strconv.ParseFloat(strconv.FormatFloat(float64(f), 'g', -1, 32), 64)
	case Float64:
		v = math.Float64frombits(binary.BigEndian.Uint64(data))
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	if plain {
		return v
	}
	return t.scaled(v)
}

// scaled applies the factor. One like 0.1 divides by 10 instead: 3 tenths
// are 0.3 and not 0.30000000000000004.
func (t Tag) scaled(v float64) float64 {
	if inverse := math.Round(1 / t.Scale); math.Abs(inverse) > 1 && math.Abs(1/t.Scale-inverse) < 1e-9 {
		return v/inverse + t.Offset
	}
	return v*t.Scale + t.Offset
}

// encodeNumber returns the registers for v, which must fit the tag's type: it
// is an error and not cut off if it does not.
func (t Tag) encodeNumber(v float64) ([]byte, error) {
	raw := (v - t.Offset) / t.Scale
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return nil, fmt.Errorf("%s: this is not a number", t.Name)
	}
	var data []byte
	switch t.Type {
	case Float32:
		if math.Abs(raw) > math.MaxFloat32 {
			return nil, fmt.Errorf("%s: %v is out of range", t.Name, v)
		}
		data = binary.BigEndian.AppendUint32(nil, math.Float32bits(float32(raw)))
	case Float64:
		data = binary.BigEndian.AppendUint64(nil, math.Float64bits(raw))
	default:
		raw = math.Round(raw)
		bits := 16 * sizes[t.Type]
		low, high := 0.0, math.Ldexp(1, bits)
		if t.Type[0] == 'i' {
			low, high = -math.Ldexp(1, bits-1), math.Ldexp(1, bits-1)
		}
		if raw < low || raw >= high {
			return nil, fmt.Errorf("%s: %v is out of range", t.Name, v)
		}
		if math.Abs(raw) > maxExact {
			return nil, fmt.Errorf("%s: %v has more digits than a message can carry exactly", t.Name, v)
		}
		whole := uint64(raw)
		if raw < 0 {
			whole = uint64(int64(raw))
		}
		data = binary.BigEndian.AppendUint64(nil, whole)[8-2*sizes[t.Type]:]
	}
	return arrange(data, t.Order), nil
}

func (t Tag) encodeString(s string) ([]byte, error) {
	if len(s) > 2*t.Length {
		return nil, fmt.Errorf("%s: the text is longer than %d bytes", t.Name, 2*t.Length)
	}
	return append([]byte(s), make([]byte, 2*t.Length-len(s))...), nil
}

// block is what one request reads.
type block struct {
	area           string
	address, count int
	tags           []Tag
}

// plan groups tags into requests of up to limit registers. Tags with no more
// than gap unused registers between them share one.
func plan(tags []Tag, limit, gap int) []block {
	sorted := slices.Clone(tags)
	slices.SortStableFunc(sorted, func(a, b Tag) int {
		return cmp.Or(cmp.Compare(a.Area, b.Area), cmp.Compare(a.Address, b.Address))
	})
	var blocks []block
	for _, t := range sorted {
		most := limit
		if t.bits() {
			most = MaxReadBits
		}
		if n := len(blocks); n > 0 {
			b := &blocks[n-1]
			end := max(b.address+b.count, t.Address+t.Count())
			if b.area == t.Area && t.Address <= b.address+b.count+gap && end-b.address <= most {
				b.count, b.tags = end-b.address, append(b.tags, t)
				continue
			}
		}
		blocks = append(blocks, block{area: t.Area, address: t.Address, count: t.Count(), tags: []Tag{t}})
	}
	return blocks
}

// Read reads tags with as few requests of up to limit registers as possible;
// for gap see plan. If one request fails, all of them do.
func (c *Client) Read(ctx context.Context, tags []Tag, limit, gap int) (map[string]any, error) {
	values := make(map[string]any, len(tags))
	for _, b := range plan(tags, limit, gap) {
		if bits, _ := IsBits(b.area); bits {
			data, err := c.ReadBits(ctx, b.area, b.address, b.count)
			if err != nil {
				return nil, b.failed(err)
			}
			for _, t := range b.tags {
				values[t.Name] = data[t.Address-b.address]
			}
			continue
		}
		data, err := c.ReadRegisters(ctx, b.area, b.address, b.count)
		if err != nil {
			return nil, b.failed(err)
		}
		for _, t := range b.tags {
			start := 2 * (t.Address - b.address)
			values[t.Name] = t.decode(data[start : start+2*t.Count()])
		}
	}
	return values, nil
}

func (b block) failed(err error) error {
	names := b.tags[0].Name
	if n := len(b.tags); n > 1 {
		names = fmt.Sprintf("%s to %s", names, b.tags[n-1].Name)
	}
	return fmt.Errorf("reading %s: %w", names, err)
}

// Write is a value on its way to a device, already checked.
type Write struct {
	Name string
	do   func(ctx context.Context, c *Client) error
}

// Prepare checks that value (a float64, bool or string) fits the tag and
// returns the write.
func (t Tag) Prepare(value any) (Write, error) {
	if t.Area != Coil && t.Area != Holding {
		return Write{}, fmt.Errorf("%s: inputs can only be read", t.Name)
	}
	if t.bits() || t.Type == Bit {
		on, ok := value.(bool)
		if !ok {
			return Write{}, fmt.Errorf("%s: needs true or false", t.Name)
		}
		return Write{Name: t.Name, do: func(ctx context.Context, c *Client) error {
			if t.bits() {
				return c.WriteCoils(ctx, t.Address, []bool{on})
			}
			return c.WriteBit(ctx, t.Address, t.Bit, on)
		}}, nil
	}
	var data []byte
	var err error
	switch v := value.(type) {
	case string:
		if t.Type != String {
			return Write{}, fmt.Errorf("%s: needs a number", t.Name)
		}
		data, err = t.encodeString(v)
	case float64:
		if t.Type == String {
			return Write{}, fmt.Errorf("%s: needs a text", t.Name)
		}
		data, err = t.encodeNumber(v)
	default:
		err = fmt.Errorf("%s: cannot write %T", t.Name, value)
	}
	if err != nil {
		return Write{}, err
	}
	return Write{Name: t.Name, do: func(ctx context.Context, c *Client) error { return c.WriteRegisters(ctx, t.Address, data) }}, nil
}

// IsText reports whether the tag holds a text, IsBool whether it holds a
// boolean; any other is a number.
func (t Tag) IsText() bool { return !t.bits() && t.Type == String }

// IsBool: see IsText.
func (t Tag) IsBool() bool { return t.bits() || t.Type == Bit }

// Write carries out writes in their order and stops at the first that fails.
func (c *Client) Write(ctx context.Context, writes []Write) error {
	for i, w := range writes {
		if err := w.do(ctx, c); err != nil {
			err = fmt.Errorf("writing %s: %w", w.Name, err)
			if i > 0 {
				err = fmt.Errorf("%w (%d of %d values were written before)", err, i, len(writes))
			}
			return err
		}
	}
	return nil
}
