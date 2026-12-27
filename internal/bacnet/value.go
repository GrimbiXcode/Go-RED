package bacnet

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"

	lib "github.com/otfabric/go-bacnet"
)

// shortTypes are what people write for the types of objects.
var shortTypes = map[string]lib.ObjectType{
	"AI": lib.ObjectTypeAnalogInput, "AO": lib.ObjectTypeAnalogOutput, "AV": lib.ObjectTypeAnalogValue,
	"BI": lib.ObjectTypeBinaryInput, "BO": lib.ObjectTypeBinaryOutput, "BV": lib.ObjectTypeBinaryValue,
	"MI": lib.ObjectTypeMultiStateInput, "MO": lib.ObjectTypeMultiStateOutput, "MV": lib.ObjectTypeMultiStateValue,
	"MSI": lib.ObjectTypeMultiStateInput, "MSO": lib.ObjectTypeMultiStateOutput, "MSV": lib.ObjectTypeMultiStateValue,
	"IV": lib.ObjectTypeIntegerValue, "PIV": lib.ObjectTypePositiveIntegerValue, "CSV": lib.ObjectTypeCharacterStringValue,
	"DEV": lib.ObjectTypeDevice,
}

// ParseObject reads an object like "AI 3", "analog-input,3" or "0:3".
func ParseObject(s string) (lib.ObjectIdentifier, error) {
	text := strings.TrimSpace(s)
	bad := fmt.Errorf("%q is not an object like \"AI 3\" or \"analog-value 12\"", s)
	at := strings.LastIndexFunc(text, func(r rune) bool { return r < '0' || r > '9' }) + 1
	instance, err := strconv.ParseUint(text[at:], 10, 32)
	if err != nil || instance > lib.MaxObjectInstance {
		return lib.ObjectIdentifier{}, bad
	}
	name := strings.TrimSpace(strings.TrimRight(text[:at], " ,:"))
	typ, ok := shortTypes[strings.ToUpper(name)]
	if !ok {
		typ, ok = lib.ParseObjectType(strings.ReplaceAll(strings.ToLower(name), " ", "-"))
	}
	if !ok {
		n, err := strconv.ParseUint(name, 10, 16)
		if err != nil || n > 1023 {
			return lib.ObjectIdentifier{}, bad
		}
		typ = lib.ObjectType(n)
	}
	return lib.ObjectIdentifier{Type: typ, Instance: uint32(instance)}, nil
}

// ObjectText is what ParseObject reads.
func ObjectText(id lib.ObjectIdentifier) string {
	name := id.Type.String()
	if _, ok := lib.ParseObjectType(name); !ok {
		name = strconv.Itoa(int(id.Type))
	}
	return name + "," + strconv.Itoa(int(id.Instance))
}

// ParseProperty reads a property like "present-value", "priority-array[8]"
// or its number.
func ParseProperty(s string) (lib.PropertyReference, error) {
	text, bad := strings.TrimSpace(s), fmt.Errorf("%q is not a property like \"present-value\"", s)
	ref := lib.PropertyReference{}
	if name, index, ok := strings.Cut(text, "["); ok {
		n, err := strconv.ParseUint(strings.TrimSuffix(index, "]"), 10, 31)
		if err != nil || !strings.HasSuffix(index, "]") {
			return ref, bad
		}
		i := uint32(n)
		text, ref.ArrayIndex = strings.TrimSpace(name), &i
	}
	id, ok := lib.ParsePropertyIdentifier(strings.ToLower(text))
	if !ok {
		n, err := strconv.ParseUint(text, 10, 22)
		if err != nil {
			return ref, bad
		}
		id = lib.PropertyIdentifier(n)
	}
	ref.Identifier = id
	return ref, nil
}

// parseMAC reads the address of a device in its network: a number up to 255
// for MS/TP, host:port for BACnet/IP, or bytes in hex like "0a:1b:2c".
func parseMAC(s string) (lib.MAC, error) {
	text := strings.TrimSpace(s)
	if n, err := strconv.ParseUint(text, 10, 8); err == nil {
		return lib.NewMAC([]byte{byte(n)})
	}
	if at, err := netip.ParseAddrPort(text); err == nil && at.Addr().Is4() {
		ip := at.Addr().As4()
		return lib.NewMAC(append(ip[:], byte(at.Port()>>8), byte(at.Port())))
	}
	b, err := hex.DecodeString(strings.ReplaceAll(text, ":", ""))
	if err != nil || len(b) == 0 {
		return lib.MAC{}, fmt.Errorf("%q is not an address in a BACnet network: a number up to 255, host:port or bytes in hex", s)
	}
	return lib.NewMAC(b)
}

func macText(b []byte) string {
	switch len(b) {
	case 1:
		return strconv.Itoa(int(b[0]))
	case 6:
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[:4])), uint16(b[4])<<8|uint16(b[5])).String()
	}
	return strings.ReplaceAll(fmt.Sprintf("% x", b), " ", ":")
}

func isBinary(t lib.ObjectType) bool {
	return t == lib.ObjectTypeBinaryInput || t == lib.ObjectTypeBinaryOutput || t == lib.ObjectTypeBinaryValue
}

// isSwitch reports whether a property is active or inactive, which flows see
// as true and false.
func isSwitch(object lib.ObjectType, property lib.PropertyIdentifier) bool {
	return isBinary(object) && (property == lib.PropertyPresentValue || property == lib.PropertyRelinquishDefault || property == lib.PropertyPriorityArray)
}

// decode turns a value into that of a message.
func decode(object lib.ObjectType, property lib.PropertyIdentifier, v lib.ApplicationValue) (any, error) {
	if property == lib.PropertyStatusFlags && v.Kind == lib.ValueBitString {
		return Flags(v.BitString), nil
	}
	switch v.Kind {
	case lib.ValueNull:
		return nil, nil
	case lib.ValueBoolean:
		return v.Boolean, nil
	case lib.ValueUnsigned:
		if v.Unsigned > 1<<53 {
			return v.Unsigned, nil
		}
		return float64(v.Unsigned), nil
	case lib.ValueSigned:
		if v.Signed > 1<<53 || v.Signed < -1<<53 {
			return v.Signed, nil
		}
		return float64(v.Signed), nil
	case lib.ValueReal:
		// 23.1 and not 23.100000381469727
		f, _ := strconv.ParseFloat(strconv.FormatFloat(float64(v.Real), 'g', -1, 32), 64)
		return finite(f), nil
	case lib.ValueDouble:
		return finite(v.Double), nil
	case lib.ValueOctetString:
		return append([]byte{}, v.OctetString...), nil
	case lib.ValueCharacterString:
		return v.Character.Text()
	case lib.ValueBitString:
		return bits(v.BitString), nil
	case lib.ValueEnumerated:
		if isSwitch(object, property) && v.Enumerated < 2 {
			return v.Enumerated == 1, nil
		}
		return float64(v.Enumerated), nil
	case lib.ValueDate:
		return dateText(v.Date), nil
	case lib.ValueTime:
		return timeText(v.Time), nil
	case lib.ValueObjectID:
		return ObjectText(v.ObjectID), nil
	case lib.ValueConstructed:
		list := make([]any, 0, len(v.Elements))
		for _, e := range v.Elements {
			if e.Context || e.Opening || e.Closing {
				return nil, errors.New("values with a structure of their own are not supported")
			}
			item, err := decode(object, property, e.Value)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		return list, nil
	}
	return nil, errors.New("values of this type are not supported")
}

// finite is f, or nil for what is no number in JSON.
func finite(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return f
}

func bits(b lib.BitString) []any {
	list := []any{}
	for i := range max(0, len(b.Bytes)*8-int(b.UnusedBits)) {
		list = append(list, b.Bytes[i/8]&(0x80>>(i%8)) != 0)
	}
	return list
}

// Flags are the status flags of an object by name.
func Flags(b lib.BitString) map[string]any {
	flags := map[string]any{}
	set := bits(b)
	for i, name := range []string{"inAlarm", "fault", "overridden", "outOfService"} {
		flags[name] = i < len(set) && set[i] == true
	}
	return flags
}

// dateText is 2026-12-31, with * for what is not specified.
func dateText(d lib.Date) string {
	part := func(n int, known bool, format string) string {
		if !known {
			return "*"
		}
		return fmt.Sprintf(format, n)
	}
	return part(1900+int(d.Year), d.Year != 0xff, "%04d") + "-" + part(int(d.Month), d.Month != 0xff, "%02d") + "-" + part(int(d.Day), d.Day != 0xff, "%02d")
}

func timeText(t lib.Time) string {
	part := func(n uint8) string {
		if n == 0xff {
			return "*"
		}
		return fmt.Sprintf("%02d", n)
	}
	text := part(t.Hour) + ":" + part(t.Minute) + ":" + part(t.Second)
	if t.Hundredths != 0xff && t.Hundredths != 0 {
		text += fmt.Sprintf(".%02d", t.Hundredths)
	}
	return text
}

// units are the names of the units that are seen most.
var units = map[uint32]string{
	2: "mA", 3: "A", 4: "Ω", 5: "V", 19: "kWh", 27: "Hz", 29: "%RH", 37: "lx", 47: "W", 48: "kW", 53: "Pa", 54: "kPa", 55: "bar", 62: "°C", 63: "K", 64: "°F",
	71: "h", 72: "min", 73: "s", 74: "m/s", 85: "m³/s", 87: "l/s", 95: "", 96: "ppm", 98: "%", 134: "mbar", 135: "m³/h", 146: "MWh",
}
