package knx

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
)

// Data is the value in a telegram: a number of up to 6 bits, or bytes.
type Data struct {
	Small uint8
	Bytes []byte // nil for a small one
}

// Type is a datapoint type, like 9.001. The zero Type is that of values
// whose type is not known.
type Type struct{ Main, Sub int }

func (t Type) String() string {
	if t == (Type{}) {
		return ""
	}
	return fmt.Sprintf("%d.%03d", t.Main, t.Sub)
}

// numeric are the types that are a number in some bytes.
var numeric = map[int]frame.Number{
	5:  {Type: frame.Uint8, Scale: 1},
	6:  {Type: frame.Int8, Scale: 1},
	7:  {Type: frame.Uint16, Scale: 1},
	8:  {Type: frame.Int16, Scale: 1},
	12: {Type: frame.Uint32, Scale: 1},
	13: {Type: frame.Int32, Scale: 1},
	14: {Type: frame.Float32, Scale: 1},
	20: {Type: frame.Uint8, Scale: 1},
	29: {Type: frame.Int64, Scale: 1},
}

// scales are the types whose numbers stand for others.
var scales = map[Type]float64{{7, 3}: 10, {7, 4}: 100, {8, 3}: 10, {8, 4}: 100, {8, 10}: 0.01}

// lengths are the bytes of the other types; 0 for a small one.
var lengths = map[int]int{1: 0, 2: 0, 3: 0, 4: 1, 9: 2, 10: 3, 11: 3, 16: 14, 17: 1, 18: 1, 19: 8, 232: 3}

var units = map[Type]string{
	{5, 1}: "%", {5, 3}: "°", {5, 4}: "%", {6, 1}: "%",
	{7, 2}: "ms", {7, 3}: "ms", {7, 4}: "ms", {7, 5}: "s", {7, 6}: "min", {7, 7}: "h", {7, 11}: "mm", {7, 12}: "mA", {7, 13}: "lx", {7, 600}: "K",
	{8, 2}: "ms", {8, 3}: "ms", {8, 4}: "ms", {8, 5}: "s", {8, 6}: "min", {8, 7}: "h", {8, 10}: "%", {8, 11}: "°", {8, 12}: "m",
	{9, 1}: "°C", {9, 2}: "K", {9, 3}: "K/h", {9, 4}: "lx", {9, 5}: "m/s", {9, 6}: "Pa", {9, 7}: "%", {9, 8}: "ppm", {9, 9}: "m³/h", {9, 10}: "s", {9, 11}: "ms",
	{9, 20}: "mV", {9, 21}: "mA", {9, 22}: "W/m²", {9, 23}: "K/%", {9, 24}: "kW", {9, 25}: "l/h", {9, 26}: "l/m²", {9, 27}: "°F", {9, 28}: "km/h", {9, 29}: "g/m³", {9, 30}: "µg/m³",
	{12, 100}: "s", {12, 101}: "min", {12, 102}: "h", {12, 1200}: "l", {12, 1201}: "m³",
	{13, 2}: "m³/h", {13, 10}: "Wh", {13, 11}: "VAh", {13, 12}: "varh", {13, 13}: "kWh", {13, 14}: "kVAh", {13, 15}: "kvarh", {13, 16}: "MWh", {13, 100}: "s", {13, 1200}: "l", {13, 1201}: "m³",
	{14, 7}: "°", {14, 19}: "A", {14, 27}: "V", {14, 28}: "V", {14, 31}: "J", {14, 33}: "Hz", {14, 39}: "m", {14, 51}: "kg", {14, 55}: "°", {14, 56}: "W", {14, 58}: "Pa", {14, 60}: "Ω", {14, 65}: "m/s", {14, 68}: "°C", {14, 69}: "K", {14, 70}: "K", {14, 76}: "m³", {14, 77}: "m³/s", {14, 80}: "VA",
	{14, 10}: "m²", {14, 17}: "kg/m³", {14, 32}: "N", {14, 36}: "W", {14, 37}: "J", {14, 38}: "Ω", {14, 42}: "lm", {14, 52}: "kg/s", {14, 66}: "Pa", {14, 74}: "s", {14, 75}: "Nm", {14, 79}: "J", {14, 1200}: "m³/h", {14, 1201}: "l/s",
	{29, 10}: "Wh", {29, 11}: "VAh", {29, 12}: "varh",
}

// Unit is the unit of the values, as far as it is known.
func (t Type) Unit() string { return units[t] }

// IsObject reports whether the values are objects.
func (t Type) IsObject() bool { return t.Main == 2 || t.Main == 3 || t.Main == 18 }

var typeText = regexp.MustCompile(`^(?i:DPS?T-?)?(\d{1,3})(?:[.-](\d{1,5}))?$`)

// ParseType reads a datapoint type: 9.001, 9 or DPST-9-1.
func ParseType(s string) (Type, error) {
	if s = strings.TrimSpace(s); s == "" {
		return Type{}, nil
	}
	m := typeText.FindStringSubmatch(s)
	if m == nil {
		return Type{}, fmt.Errorf("%q is not a datapoint type like 9.001", s)
	}
	t := Type{}
	t.Main, _ = strconv.Atoi(m[1])
	t.Sub, _ = strconv.Atoi(m[2])
	_, number := numeric[t.Main]
	if _, other := lengths[t.Main]; !number && !other {
		return Type{}, fmt.Errorf("the datapoint type %s is not supported; leave it empty to get the bytes", s)
	}
	return t, nil
}

// number is how the numbers of t are written, except for percent and angles.
func (t Type) number() (frame.Number, bool) {
	n, ok := numeric[t.Main]
	if s, has := scales[t]; has {
		n.Scale = s
	}
	return n, ok
}

// full is what 255 stands for in the types of a part of the whole.
func (t Type) full() float64 {
	switch t {
	case Type{5, 1}:
		return 100
	case Type{5, 3}:
		return 360
	}
	return 0
}

const maxFloat16 = 670760.96

// Decode returns a plain value: a float64, bool, string, map[string]any, or
// nil for no value. Of an unknown type it is a float64 for a small one or
// []byte. Whole numbers a float64 cannot hold are an int64.
func (t Type) Decode(d Data) (any, error) {
	if t == (Type{}) {
		if d.Bytes == nil {
			return float64(d.Small), nil
		}
		return d.Bytes, nil
	}
	b := d.Bytes
	n, isNumber := t.number()
	want := lengths[t.Main]
	if isNumber {
		want = frame.Size(n.Type)
	}
	if want != len(b) || want == 0 && b != nil {
		return nil, fmt.Errorf("the telegram has %s, which does not fit the type %s", d.size(), t)
	}
	switch {
	case t.full() > 0:
		return math.Round(float64(b[0])*t.full()/25.5) / 10, nil
	case isNumber:
		return n.Decode(b), nil
	}
	switch t.Main {
	case 1:
		return d.Small&1 == 1, nil
	case 2:
		return map[string]any{"control": d.Small&2 != 0, "value": d.Small&1 != 0}, nil
	case 3:
		return map[string]any{"control": d.Small&8 != 0, "step": float64(d.Small & 7)}, nil
	case 4:
		return string(rune(b[0])), nil
	case 9:
		raw := uint16(b[0])<<8 | uint16(b[1])
		if raw == 0x7fff {
			return nil, nil
		}
		mantissa := int(raw & 0x7ff)
		if raw&0x8000 != 0 {
			mantissa -= 2048
		}
		return float64(mantissa<<(raw>>11&15)) / 100, nil
	case 10:
		return fmt.Sprintf("%02d:%02d:%02d", b[0]&31, b[1]&63, b[2]&63), nil
	case 11:
		year := 2000 + int(b[2]&127)
		if b[2]&127 >= 90 {
			year -= 100
		}
		return fmt.Sprintf("%04d-%02d-%02d", year, b[1]&15, b[0]&31), nil
	case 16:
		var text strings.Builder
		for _, c := range b {
			if c == 0 {
				break
			}
			text.WriteRune(rune(c))
		}
		return text.String(), nil
	case 17:
		return float64(b[0]&63) + 1, nil
	case 18:
		return map[string]any{"scene": float64(b[0]&63) + 1, "learn": b[0]&0x80 != 0}, nil
	case 19:
		if b[6]&(clockFault|noYear|noDate|noTime) != 0 {
			return nil, nil
		}
		return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d", 1900+int(b[0]), b[1]&15, b[2]&31, b[3]&31, b[4]&63, b[5]&63), nil
	}
	return fmt.Sprintf("#%02x%02x%02x", b[0], b[1], b[2]), nil // 232
}

// Flags of the type 19.
const (
	clockFault   = 0x80
	noWorkingDay = 0x20
	noYear       = 0x10
	noDate       = 0x08
	noTime       = 0x02
	summerTime   = 0x01
)

func (d Data) size() string {
	if d.Bytes == nil {
		return "no byte of its own"
	}
	return fmt.Sprintf("%d bytes", len(d.Bytes))
}

// Encode returns what to send for a value.
func (t Type) Encode(value any) (Data, error) {
	bytes := func(b ...byte) (Data, error) { return Data{Bytes: b}, nil }
	if t == (Type{}) {
		if b, ok := value.([]byte); ok && len(b) > 0 && len(b) <= maxData {
			return bytes(b...)
		}
		if v, ok := whole(value, 0, 63); ok {
			return Data{Small: uint8(v)}, nil
		}
		return Data{}, fmt.Errorf("without a datapoint type, only a buffer of 1 to %d bytes or a number from 0 to 63 can be sent", maxData)
	}
	if n, ok := t.number(); ok {
		if full := t.full(); full > 0 {
			v, ok := value.(float64)
			if !ok || !(v >= 0 && v <= full) {
				return Data{}, fmt.Errorf("%s needs a number from 0 to %v", t, full)
			}
			return bytes(byte(math.Round(v * 255 / full)))
		}
		switch value.(type) {
		case float64, int64, uint64:
		default:
			return Data{}, fmt.Errorf("%s needs a number", t)
		}
		b, err := n.Encode(value)
		return Data{Bytes: b}, err
	}
	object, _ := value.(map[string]any)
	switch t.Main {
	case 1:
		if on, ok := truth(value); ok {
			return Data{Small: bit(on, 1)}, nil
		}
		return Data{}, fmt.Errorf("%s needs true or false", t)
	case 2:
		control, ok := truth(object["control"])
		if v, is := truth(object["value"]); ok && is {
			return Data{Small: bit(control, 2) | bit(v, 1)}, nil
		}
		return Data{}, fmt.Errorf("%s needs an object with control and value, each true or false", t)
	case 3:
		control, ok := truth(object["control"])
		if step, is := whole(object["step"], 0, 7); ok && is {
			return Data{Small: bit(control, 8) | uint8(step)}, nil
		}
		return Data{}, fmt.Errorf("%s needs an object with control (true or false) and step (0 to 7)", t)
	case 4, 16:
		return t.encodeText(value)
	case 9:
		if v, ok := value.(float64); ok && v >= -671088.64 && v <= maxFloat16 {
			return bytes(float16(v)...)
		}
		return Data{}, fmt.Errorf("%s needs a number from -671088.64 to %v", t, maxFloat16)
	case 10, 11, 19:
		return t.encodeTime(value)
	case 17:
		if v, ok := whole(value, 1, 64); ok {
			return bytes(byte(v - 1))
		}
		return Data{}, fmt.Errorf("%s needs the number of a scene from 1 to 64", t)
	case 18:
		scene, ok := whole(object["scene"], 1, 64)
		if learn, is := truth(object["learn"]); ok && (is || object["learn"] == nil) {
			return bytes(bit(learn, 0x80) | byte(scene-1))
		}
		return Data{}, fmt.Errorf("%s needs an object with scene (1 to 64) and learn (true or false)", t)
	}
	text, _ := value.(string)
	if colour, err := strconv.ParseUint(strings.TrimPrefix(text, "#"), 16, 24); err == nil && len(text) == 7 && text[0] == '#' {
		return bytes(byte(colour>>16), byte(colour>>8), byte(colour))
	}
	return Data{}, fmt.Errorf("%s needs a colour like #ff8800", t)
}

func bit(on bool, value uint8) uint8 {
	if on {
		return value
	}
	return 0
}

func truth(value any) (on, ok bool) {
	switch v := value.(type) {
	case bool:
		return v, true
	case float64:
		return v == 1, v == 0 || v == 1
	}
	return false, false
}

func whole(value any, low, high float64) (int, bool) {
	v, ok := value.(float64)
	if !ok || !(v >= low && v <= high) || v != math.Trunc(v) {
		return 0, false
	}
	return int(v), true
}

func float16(v float64) []byte {
	mantissa, exponent := math.Round(v*100), uint16(0)
	for scaled := v * 100; mantissa < -2048 || mantissa > 2047; exponent++ {
		scaled /= 2
		mantissa = math.Round(scaled)
	}
	raw := exponent<<11 | uint16(int(mantissa))&0x7ff
	if mantissa < 0 {
		raw |= 0x8000
	}
	if raw == 0x7fff { // stands for no value
		raw--
	}
	return []byte{byte(raw >> 8), byte(raw)}
}

func (t Type) encodeText(value any) (Data, error) {
	text, ok := value.(string)
	if !ok {
		return Data{}, fmt.Errorf("%s needs a text", t)
	}
	size, highest := lengths[t.Main], rune(255)
	if t == (Type{4, 1}) || t == (Type{16, 0}) {
		highest = 127
	}
	b := make([]byte, 0, size)
	for _, c := range text {
		if c > highest || c == 0 {
			return Data{}, fmt.Errorf("%s has no character %q", t, c)
		}
		b = append(b, byte(c))
	}
	if len(b) > size || t.Main == 4 && len(b) == 0 {
		return Data{}, fmt.Errorf("%s takes %d characters, not %d", t, size, len(b))
	}
	return Data{Bytes: b[:size]}, nil
}

// encodeTime takes ms since 1970 and texts, both in the time of this server
// if the text does not say another one.
func (t Type) encodeTime(value any) (Data, error) {
	at, ok := moment(value, t.Main)
	if !ok {
		return Data{}, fmt.Errorf("%s needs a time in ms since 1970 or a text like %s", t, map[int]string{10: "13:45:00", 11: "2026-12-31", 19: "2026-12-31T13:45:00"}[t.Main])
	}
	day := byte(0) // unknown
	if at.Year() > 0 {
		day = byte((at.Weekday()+6)%7) + 1
	}
	hour, minute, second := byte(at.Hour()), byte(at.Minute()), byte(at.Second())
	switch t.Main {
	case 10:
		return Data{Bytes: []byte{day<<5 | hour, minute, second}}, nil
	case 11:
		if at.Year() < 1990 || at.Year() > 2089 {
			return Data{}, fmt.Errorf("%s has the years 1990 to 2089", t)
		}
		return Data{Bytes: []byte{byte(at.Day()), byte(at.Month()), byte(at.Year() % 100)}}, nil
	}
	if at.Year() < 1900 || at.Year() > 2155 {
		return Data{}, fmt.Errorf("%s has the years 1900 to 2155", t)
	}
	return Data{Bytes: []byte{byte(at.Year() - 1900), byte(at.Month()), byte(at.Day()), day<<5 | hour, minute, second, noWorkingDay | bit(at.IsDST(), summerTime), 0}}, nil
}

func moment(value any, main int) (time.Time, bool) {
	switch v := value.(type) {
	case float64:
		if math.Abs(v) < 1e14 {
			return time.UnixMilli(int64(v)), true
		}
	case time.Time:
		return v.Local(), true
	case string:
		if at, err := time.Parse(time.RFC3339, v); err == nil {
			return at.Local(), true
		}
		layouts := map[int][]string{10: {"15:04:05", "15:04"}, 11: {"2006-01-02"}, 19: {"2006-01-02T15:04:05", "2006-01-02 15:04:05"}}[main]
		for _, layout := range layouts {
			if at, err := time.ParseInLocation(layout, v, time.Local); err == nil {
				return at, true
			}
		}
	}
	return time.Time{}, false
}
