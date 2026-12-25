package frame

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Types of fields besides the numbers.
const (
	Bits   = "bits"   // of Length bytes: a boolean, or a number if there are several
	BCD    = "bcd"    // a number with two decimal digits in each byte
	String = "string" // text
	Hex    = "hex"    // bytes as hexadecimal text
	Buffer = "buffer"
	Fixed  = "fixed" // always the same bytes, without a value
	Unused = "unused"
)

// Orders of the bytes of a number, ABCD being the highest first.
const (
	ABCD = "ABCD"
	CDAB = "CDAB" // pairs swapped
	BADC = "BADC" // bytes in each pair swapped
	DCBA = "DCBA" // both: the lowest first
)

// Next is the position of a field that follows the one before.
const Next = -1

const (
	// maxFrame is the longest frame, in case a length is wrong.
	maxFrame = 16 << 20
	// maxDigitBytes is how long a BCD number may be, to be exact.
	maxDigitBytes = 7
)

// Field is a part of a frame.
type Field struct {
	Name string
	Type string
	At   int // the first byte, or Next
	// Length is the number of bytes of a type without a size. 0 is up to the
	// end of the frame.
	Length int
	// LengthOf names a field before this one that holds the length instead.
	LengthOf string
	// Bit is the lowest of Count bits, 0 being the lowest of all. Fields of
	// bits next to each other are in the same bytes until a bit is taken
	// twice.
	Bit, Count    int
	Order         string
	Scale, Offset float64
	Value         []byte // of a Fixed
}

// Layout describes a frame.
type Layout struct {
	Fields   []Field
	Checksum Checksum
	// Exact makes bytes after the last field an error.
	Exact bool
}

func (f Field) label(i int) string {
	if f.Name != "" {
		return f.Name
	}
	return fmt.Sprintf("field %d", i+1)
}

// HasValue is false for bytes that mean nothing to a flow.
func (f Field) HasValue() bool { return f.Type != Fixed && f.Type != Unused }

func (f Field) isNumber() bool {
	return sizes[f.Type] > 0 || f.Type == BCD || f.Type == Bits && f.Count > 1
}

func (f Field) number() Number { return Number{Type: f.Type, Scale: f.Scale, Offset: f.Offset} }

// size is the number of bytes, if it does not depend on the frame.
func (f Field) size() (n int, known bool) {
	switch {
	case sizes[f.Type] > 0:
		return sizes[f.Type], true
	case f.Type == Fixed:
		return len(f.Value), true
	case f.LengthOf != "":
		return 0, false
	}
	return f.Length, f.Length > 0
}

func (f Field) mask() uint64 { return (1<<f.Count - 1) << f.Bit }

// Check reports what is wrong with the layout.
func (l *Layout) Check() error {
	if len(l.Fields) == 0 {
		return errors.New("there are no fields")
	}
	names := map[string]Field{}
	open := false // the field before goes up to the end
	for i, f := range l.Fields {
		if err := f.check(names); err != nil {
			return fmt.Errorf("%s: %w", f.label(i), err)
		}
		if open && f.At == Next {
			return fmt.Errorf("%s: the field before takes all bytes up to the end; give it a length", f.label(i))
		}
		_, known := f.size()
		open = !known && f.LengthOf == ""
		if f.HasValue() {
			names[f.Name] = f
		}
	}
	if len(names) == 0 {
		return errors.New("no field has a value")
	}
	return l.Checksum.check()
}

func (f Field) check(before map[string]Field) error {
	_, twice := before[f.Name]
	switch {
	case f.HasValue() && f.Name == "":
		return errors.New("it needs a name")
	case f.HasValue() && twice:
		return errors.New("there are two with this name")
	case f.At < Next || f.At > maxFrame:
		return errors.New("there is no such position")
	case f.Length < 0 || f.Length > maxFrame:
		return errors.New("there is no such length")
	case !slices.Contains([]string{ABCD, CDAB, BADC, DCBA}, f.Order):
		return fmt.Errorf("unknown byte order %q", f.Order)
	}
	switch f.Type {
	case Bits:
		if f.Length < 1 || f.Length > 8 || f.LengthOf != "" {
			return errors.New("bits are in 1 to 8 bytes")
		}
		if f.Bit < 0 || f.Count < 1 || f.Count > 53 || f.Bit+f.Count > 8*f.Length {
			return fmt.Errorf("%d bytes have the bits 0 to %d", f.Length, 8*f.Length-1)
		}
		if f.Count > 1 {
			return f.number().CheckScale()
		}
	case BCD:
		if f.LengthOf == "" && f.Length < 1 || f.Length > maxDigitBytes {
			return fmt.Errorf("a BCD number has 1 to %d bytes", maxDigitBytes)
		}
		if err := f.number().CheckScale(); err != nil {
			return err
		}
	case Fixed:
		if len(f.Value) == 0 {
			return errors.New("it needs its bytes, such as 02 FF")
		}
	case String, Hex, Buffer, Unused:
	default:
		if sizes[f.Type] == 0 {
			return fmt.Errorf("unknown type %q", f.Type)
		}
		return f.number().CheckScale()
	}
	if f.LengthOf != "" {
		if of, ok := before[f.LengthOf]; !ok || !of.isNumber() {
			return fmt.Errorf("its length %q is neither a number nor the name of a number before it", f.LengthOf)
		}
	}
	return nil
}

// arrange turns the bytes of a number from order into ABCD and back.
func arrange(data []byte, order string) []byte {
	out := bytes.Clone(data)
	if order == DCBA {
		slices.Reverse(out)
		return out
	}
	if len(out)%2 != 0 {
		return out // there are no pairs
	}
	if order == CDAB {
		slices.Reverse(out)
	}
	if order == CDAB || order == BADC {
		for i := 0; i < len(out); i += 2 {
			out[i], out[i+1] = out[i+1], out[i]
		}
	}
	return out
}

// cursor finds the place of each field.
type cursor struct {
	next, end int
	// The bytes the bit fields before this one share.
	bitsAt, bitsLength int
	taken              uint64
}

func (c *cursor) place(f Field, length func(at int) int) (at, n int) {
	at = f.At
	if at == Next {
		at = c.next
		if f.Type == Bits && c.bitsLength == f.Length && c.taken&f.mask() == 0 {
			at = c.bitsAt
		}
	}
	n = length(at)
	switch {
	case f.Type != Bits:
		c.bitsLength = 0
	case c.bitsLength == n && c.bitsAt == at:
		c.taken |= f.mask()
	default:
		c.bitsAt, c.bitsLength, c.taken = at, n, f.mask()
	}
	c.next = at + n
	c.end = max(c.end, c.next)
	return at, n
}

// Parse returns the values of a frame by name.
func (l *Layout) Parse(data []byte) (map[string]any, error) {
	data, err := l.Checksum.split(data)
	if err != nil {
		return nil, err
	}
	values, used, err := l.parse(data)
	if err == nil && l.Exact && used < len(data) {
		err = fmt.Errorf("%d bytes came, %d are described", len(data), used)
	}
	return values, err
}

// ParseAll reads a frame that has the fields over and over up to its end.
// Positions count from the start of each repetition.
func (l *Layout) ParseAll(data []byte) ([]map[string]any, error) {
	data, err := l.Checksum.split(data)
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	for len(data) > 0 {
		values, used, err := l.parse(data)
		if err == nil && used == 0 {
			err = errors.New("it has no bytes")
		}
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", len(all)+1, err)
		}
		all = append(all, values)
		data = data[used:]
	}
	return all, nil
}

func (l *Layout) parse(data []byte) (values map[string]any, used int, err error) {
	values = make(map[string]any, len(l.Fields))
	var c cursor
	for i, f := range l.Fields {
		var wrong error
		at, n := c.place(f, func(at int) int {
			if n, known := f.size(); known {
				return n
			}
			if f.LengthOf == "" {
				return max(0, len(data)-at)
			}
			n, ok := toLength(values[f.LengthOf])
			if !ok {
				wrong = fmt.Errorf("%s says a length of %v", f.LengthOf, values[f.LengthOf])
			}
			return n
		})
		if wrong == nil && at+n > len(data) {
			wrong = fmt.Errorf("%d bytes are too few, it ends at byte %d", len(data), at+n)
		}
		if wrong == nil && f.Type == BCD && (n < 1 || n > maxDigitBytes) {
			wrong = fmt.Errorf("a BCD number has 1 to %d bytes", maxDigitBytes)
		}
		var v any
		if wrong == nil {
			v, wrong = f.decode(data[at : at+n])
		}
		if wrong != nil {
			return nil, 0, fmt.Errorf("%s: %w", f.label(i), wrong)
		}
		if f.HasValue() {
			values[f.Name] = v
		}
	}
	return values, c.end, nil
}

func toLength(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > maxFrame || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

func (f Field) decode(data []byte) (any, error) {
	switch f.Type {
	case Bits:
		v := joined(arrange(data, f.Order)) & f.mask() >> f.Bit
		if f.Count == 1 {
			return v == 1, nil
		}
		return f.number().scaled(float64(v)), nil
	case BCD:
		v := 0.0
		for _, b := range arrange(data, f.Order) {
			if b>>4 > 9 || b&15 > 9 {
				return nil, fmt.Errorf("%x is not a BCD number", data)
			}
			v = v*100 + float64(b>>4*10+b&15)
		}
		return f.number().scaled(v), nil
	case String:
		return Text(data), nil
	case Hex:
		return hex.EncodeToString(data), nil
	case Buffer:
		return bytes.Clone(data), nil
	case Fixed:
		if !bytes.Equal(data, f.Value) {
			return nil, fmt.Errorf("%x came, %x belongs here", data, f.Value)
		}
		return nil, nil
	case Unused:
		return nil, nil
	}
	return f.number().Decode(arrange(data, f.Order)), nil
}

func joined(data []byte) (v uint64) {
	for _, b := range data {
		v = v<<8 | uint64(b)
	}
	return v
}

// Build makes a frame. values holds a float64, int64, uint64, bool, string or
// []byte for each field with a value, except for those that hold the length of
// another one: these are worked out.
func (l *Layout) Build(values map[string]any) ([]byte, error) {
	data, err := l.build(values)
	if err != nil {
		return nil, err
	}
	return l.Checksum.add(data)
}

// BuildAll makes a frame with the fields once for each of records.
func (l *Layout) BuildAll(records []map[string]any) ([]byte, error) {
	var all []byte
	for i, values := range records {
		data, err := l.build(values)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i+1, err)
		}
		if all = append(all, data...); len(all) > maxFrame {
			return nil, fmt.Errorf("it is longer than %d bytes", maxFrame)
		}
	}
	return l.Checksum.add(all)
}

// lengths returns the values of the fields that hold a length.
func (l *Layout) lengths(values map[string]any) (map[string]float64, error) {
	lengths := map[string]float64{}
	for i, f := range l.Fields {
		if _, known := f.size(); known || f.LengthOf == "" {
			continue
		}
		data, err := f.encode(values[f.Name], 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.label(i), err)
		}
		n := float64(len(data))
		if other, ok := lengths[f.LengthOf]; ok && other != n {
			return nil, fmt.Errorf("%s: it must be as long as the other field with the length %s", f.label(i), f.LengthOf)
		}
		lengths[f.LengthOf] = n
	}
	return lengths, nil
}

func (l *Layout) build(values map[string]any) ([]byte, error) {
	lengths, err := l.lengths(values)
	if err != nil {
		return nil, err
	}
	var out, taken []byte // taken has the bits that belong to a field
	var c cursor
	for i, f := range l.Fields {
		value := any(nil)
		if f.HasValue() {
			value = values[f.Name]
		}
		if n, ok := lengths[f.Name]; ok && f.HasValue() {
			value = n
		}
		size, _ := f.size()
		data, err := f.encode(value, size)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.label(i), err)
		}
		if n, ok := lengths[f.Name]; ok && f.HasValue() {
			// With a factor, not every length can be told.
			if told, err := f.decode(data); err != nil || told != any(n) {
				return nil, fmt.Errorf("%s: a length of %v cannot be written", f.label(i), n)
			}
		}
		at, n := c.place(f, func(int) int { return len(data) })
		if c.end > maxFrame {
			return nil, fmt.Errorf("%s: it is longer than %d bytes", f.label(i), maxFrame)
		}
		if missing := c.end - len(out); missing > 0 {
			out, taken = append(out, make([]byte, missing)...), append(taken, make([]byte, missing)...)
		}
		mask := bytes.Repeat([]byte{0xFF}, n)
		if f.Type == Bits {
			mask = arrange(binary.BigEndian.AppendUint64(nil, f.mask())[8-n:], f.Order)
		}
		for j := range data {
			if taken[at+j]&mask[j] != 0 {
				return nil, fmt.Errorf("%s: byte %d belongs to another field already", f.label(i), at+j)
			}
			out[at+j] |= data[j]
			taken[at+j] |= mask[j]
		}
	}
	return out, nil
}

// encode returns the bytes of a value, size of them if that is not 0.
func (f Field) encode(value any, size int) ([]byte, error) {
	if f.HasValue() && value == nil {
		return nil, errors.New("there is no value")
	}
	var data []byte
	switch f.Type {
	case Fixed:
		return f.Value, nil
	case Unused:
		return make([]byte, size), nil
	case Bits:
		return f.encodeBits(value)
	case BCD:
		return f.encodeBCD(value, size)
	case String:
		s, ok := value.(string)
		if !ok {
			return nil, errors.New("needs a text")
		}
		data = []byte(s)
	case Hex:
		s, ok := value.(string)
		if !ok {
			return nil, errors.New("needs hexadecimal text")
		}
		var err error
		if data, err = ParseHex(s); err != nil {
			return nil, err
		}
	case Buffer:
		b, ok := value.([]byte)
		if !ok {
			return nil, errors.New("needs a buffer")
		}
		data = b
	default:
		data, err := f.number().Encode(value)
		if err != nil {
			return nil, err
		}
		return arrange(data, f.Order), nil
	}
	if size > 0 && len(data) > size {
		return nil, fmt.Errorf("%d bytes are too long, there is room for %d", len(data), size)
	}
	if missing := size - len(data); missing > 0 {
		if f.Type != String {
			return nil, fmt.Errorf("needs %d bytes, not %d", size, len(data))
		}
		data = append(bytes.Clone(data), make([]byte, missing)...)
	}
	return data, nil
}

func (f Field) encodeBits(value any) ([]byte, error) {
	var v uint64
	if on, ok := value.(bool); ok && f.Count == 1 {
		if on {
			v = 1
		}
	} else {
		number := Number{Type: Uint64, Scale: f.Scale, Offset: f.Offset}
		if f.Count == 1 {
			number.Scale, number.Offset = 1, 0
		}
		data, err := number.Encode(value)
		if err != nil {
			return nil, err
		}
		if v = joined(data); v > 1<<f.Count-1 {
			return nil, fmt.Errorf("%v does not fit into %d bits", value, f.Count)
		}
	}
	return arrange(binary.BigEndian.AppendUint64(nil, v<<f.Bit)[8-f.Length:], f.Order), nil
}

func (f Field) encodeBCD(value any, size int) ([]byte, error) {
	data, err := Number{Type: Uint64, Scale: f.Scale, Offset: f.Offset}.Encode(value)
	if err != nil {
		return nil, err
	}
	digits := fmt.Sprint(joined(data))
	if size == 0 {
		size = (len(digits) + 1) / 2
	}
	if len(digits) > 2*size || size > maxDigitBytes {
		return nil, fmt.Errorf("%v has too many digits", value)
	}
	out, _ := hex.DecodeString(strings.Repeat("0", 2*size-len(digits)) + digits)
	return arrange(out, f.Order), nil
}

// ParseHex reads hexadecimal text, with or without spaces, colons, commas and
// 0x between the bytes.
func ParseHex(s string) ([]byte, error) {
	var out []byte
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" \t\r\n:,-", r) }) {
		part = strings.TrimPrefix(strings.TrimPrefix(part, "0x"), "0X")
		if len(part) == 1 {
			part = "0" + part
		}
		b, err := hex.DecodeString(part)
		if err != nil {
			return nil, fmt.Errorf("%q is not hexadecimal", s)
		}
		out = append(out, b...)
	}
	return out, nil
}
