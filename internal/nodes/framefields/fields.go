// Package framefields is what "buffer parser" and "buffer builder" have in
// common: the table of fields and the checksum. It is not a node.
package framefields

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The records of a frame (property "records").
const (
	OneRecord   = "one"
	ManyRecords = "many"
)

const noChecksum = "none"

// Layout reads the properties fields, order, checksum, checksumOrder and
// checksumFrom.
func Layout(config map[string]any) (*frame.Layout, error) {
	c := base.Config(config)
	l := &frame.Layout{Checksum: frame.Checksum{Method: c.String("checksum", noChecksum), Order: c.String("checksumOrder", ""), From: c.Int("checksumFrom", 0)}}
	if l.Checksum.Method == noChecksum {
		l.Checksum.Method = frame.NoChecksum
	}
	order := c.String("order", frame.ABCD)
	for i, raw := range c.Slice("fields") {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field %d is not an object", i+1)
		}
		f, err := field(m, order)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name(m, i), err)
		}
		l.Fields = append(l.Fields, f)
	}
	return l, l.Check()
}

func name(m map[string]any, i int) string {
	if s := strings.TrimSpace(base.Config(m).String("name", "")); s != "" {
		return s
	}
	return fmt.Sprintf("field %d", i+1)
}

func field(m map[string]any, order string) (frame.Field, error) {
	c := base.Config(m)
	f := frame.Field{
		Name: strings.TrimSpace(c.String("name", "")), Type: c.String("type", frame.Uint16), At: frame.Next,
		Bit: c.Int("bit", 0), Count: c.Int("count", 1), Order: c.String("order", ""),
		Scale: 1,
	}
	if f.Order == "" {
		f.Order = order
	}
	if at := strings.TrimSpace(c.String("at", "")); at != "" {
		n, err := strconv.Atoi(at)
		if err != nil || n < 0 {
			return f, fmt.Errorf("the position %q is not a number from 0", at)
		}
		f.At = n
	}
	// The editor hides what a type does not have, but keeps its value.
	switch f.Type {
	case frame.String, frame.Hex, frame.Buffer, frame.Bits, frame.BCD, frame.Unused:
		length := strings.TrimSpace(c.String("length", ""))
		if n, err := strconv.Atoi(length); err == nil {
			if n < 1 {
				return f, fmt.Errorf("the length must be at least 1")
			}
			f.Length = n
		} else {
			f.LengthOf = length
		}
		if length == "" && (f.Type == frame.Bits || f.Type == frame.BCD) {
			f.Length = 1
		}
	case frame.Fixed:
		value, err := frame.ParseHex(c.String("value", ""))
		if err != nil {
			return f, err
		}
		f.Value = value
	}
	switch f.Type {
	case frame.String, frame.Hex, frame.Buffer, frame.Unused, frame.Fixed:
	default:
		f.Scale, f.Offset = c.Float("scale", 1), c.Float("offset", 0)
	}
	return f, nil
}

// Value turns a value of a message into one frame.Layout.Build takes.
func Value(f frame.Field, v any) any {
	switch t := v.(type) {
	case nil, int64, uint64, bool:
		return v
	case []byte:
		if f.Type == frame.String {
			s, _ := base.AsText(t)
			return s
		}
		return v
	case string:
		switch f.Type {
		case frame.String, frame.Hex:
			return v
		case frame.Buffer:
			return []byte(t)
		}
	}
	if f.Type == frame.String {
		return base.ToString(v)
	}
	if n, ok := base.ParseFloat(v); ok {
		return n
	}
	return v
}

// Properties returns the properties of both nodes; first is the order of the
// first of them, and next that of the one after the last.
func Properties(first int) (properties map[string]registry.Property, next int) {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	orders := []registry.Option{
		{Value: frame.ABCD, Label: "ABCD (big endian)"}, {Value: frame.DCBA, Label: "DCBA (little endian)"},
		{Value: frame.CDAB, Label: "CDAB (pairs swapped)"}, {Value: frame.BADC, Label: "BADC (bytes in pairs swapped)"},
	}
	numbers := []string{frame.Uint8, frame.Int8, frame.Uint16, frame.Int16, frame.Uint24, frame.Int24, frame.Uint32, frame.Int32, frame.Uint64, frame.Int64, frame.Float32, frame.Float64}
	types := make([]registry.Option, 0, len(numbers)+7)
	for _, typ := range numbers {
		types = append(types, registry.Option{Value: typ, Label: typ})
	}
	types = append(types, []registry.Option{
		{Value: frame.Bits, Label: "bits"}, {Value: frame.BCD, Label: "BCD number"}, {Value: frame.String, Label: "text"}, {Value: frame.Hex, Label: "hexadecimal text"},
		{Value: frame.Buffer, Label: "buffer"}, {Value: frame.Fixed, Label: "fixed bytes"}, {Value: frame.Unused, Label: "unused bytes"},
	}...)
	scaled := append([]string{frame.Bits, frame.BCD}, numbers...)
	fields := &registry.Schema{Properties: map[string]registry.Property{
		"name":   {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "temperature"},
		"type":   {Type: "string", Default: frame.Uint16, Label: "Type", Order: 2, Widget: registry.WidgetSelect, Options: types},
		"value":  {Type: "string", Default: "", Label: "Bytes (hexadecimal)", Order: 3, Widget: registry.WidgetText, Placeholder: "02 FF", VisibleWhen: when("type", frame.Fixed)},
		"length": {Type: "string", Default: "", Label: "Bytes, or the field with their number", Order: 4, Widget: registry.WidgetText, Placeholder: "a number or a name", VisibleWhen: when("type", frame.Bits, frame.BCD, frame.String, frame.Hex, frame.Buffer, frame.Unused)},
		"bit":    {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(63), Label: "First bit (0 = lowest)", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when("type", frame.Bits)},
		"count":  {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(53), Label: "Number of bits", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("type", frame.Bits)},
		"scale":  {Type: "number", Default: float64(1), Label: "Factor", Order: 7, Widget: registry.WidgetNumber, VisibleWhen: when("type", scaled...)},
		"offset": {Type: "number", Default: float64(0), Label: "Offset", Order: 8, Widget: registry.WidgetNumber, VisibleWhen: when("type", scaled...)},
		"order":  {Type: "string", Default: "", Label: "Byte order", Order: 9, Widget: registry.WidgetSelect, VisibleWhen: when("type", scaled...), Options: append([]registry.Option{{Value: "", Label: "As set above"}}, orders...)},
		"at":     {Type: "string", Default: "", Label: "Position (first byte is 0)", Order: 10, Widget: registry.WidgetText, Placeholder: "after the field before"},
	}}
	return map[string]registry.Property{
		"order":  {Type: "string", Default: frame.ABCD, Label: "Byte order", Order: first, Widget: registry.WidgetSelect, Options: orders},
		"fields": {Type: "array", Default: []any{map[string]any{"name": "value", "type": frame.Uint16}}, Label: "Fields", Order: first + 1, Widget: registry.WidgetList, Items: fields},
		"checksum": {Type: "string", Default: noChecksum, Label: "At the end", Group: "Checksum", Order: first + 2, Widget: registry.WidgetSelect, Options: []registry.Option{
			{Value: noChecksum, Label: "None"}, {Value: frame.CRC16Modbus, Label: "CRC-16 (Modbus)"}, {Value: frame.CRC16CCITT, Label: "CRC-16 (CCITT, from FFFF)"},
			{Value: frame.CRC16XModem, Label: "CRC-16 (XMODEM, from 0000)"}, {Value: frame.CRC32, Label: "CRC-32"}, {Value: frame.CRC8, Label: "CRC-8 (07)"},
			{Value: frame.Sum8, Label: "Sum of the bytes"}, {Value: frame.LRC, Label: "LRC (sum, negative)"}, {Value: frame.XOR8, Label: "XOR of the bytes (BCC)"}}},
		"checksumOrder": {Type: "string", Default: "", Label: "Order", Group: "Checksum", Order: first + 3, Widget: registry.WidgetSelect, VisibleWhen: when("checksum", frame.CRC16Modbus, frame.CRC16CCITT, frame.CRC16XModem, frame.CRC32), Options: []registry.Option{
			{Value: frame.AsUsual, Label: "As usual"}, {Value: frame.HighFirst, Label: "Highest byte first"}, {Value: frame.LowFirst, Label: "Lowest byte first"}}},
		"checksumFrom": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Counts from byte", Group: "Checksum", Order: first + 4, Widget: registry.WidgetNumber, Description: "1 leaves out a start byte",
			VisibleWhen: when("checksum", frame.CRC16Modbus, frame.CRC16CCITT, frame.CRC16XModem, frame.CRC32, frame.CRC8, frame.Sum8, frame.LRC, frame.XOR8)},
	}, first + 5
}

// Help explains the table.
const Help = "**Fields** are in the order of the data sheet, each after the one before; *Position* puts one somewhere else.\n\n" +
	"- **Factor** and **Offset**: the value in the flow is the number in the bytes times the factor plus the offset. `0.1` turns 215 into 21.5.\n" +
	"- **Byte order**: if a value is absurd, try *DCBA*. *CDAB* and *BADC* are for numbers with 4 and 8 bytes from registers.\n" +
	"- **bits**: fields of bits that follow each other share their bytes, until one of them would take a bit again. Then the next bytes begin. One bit is `true` or `false`, several are a number.\n" +
	"- **Length** of a text or buffer: a number, or the name of a field before it that says how long it is. Factor and offset of that field count, for example 2 if it counts words. Empty means up to the end, and one byte for bits and BCD numbers.\n" +
	"- **fixed bytes**, such as a start byte, are always the same; **unused bytes** mean nothing. Neither needs a name.\n\n" +
	"**Checksum**: it is the last thing in the telegram, behind all fields."
