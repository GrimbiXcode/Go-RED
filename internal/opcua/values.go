package opcua

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gopcua/opcua/ua"
)

// maxExact is the largest whole number a float64 holds without gaps.
const maxExact = 1 << 53

// maxDepth bounds how deep structures in structures are followed.
const maxDepth = 8

// Value is a value with what the server says about it.
type Value struct {
	// Value is what a message carries, nil if there is none.
	Value  any
	Status Status
	// Time is when the value was so: by the clock of its source or else of
	// the server. It is zero if the server does not tell.
	Time time.Time
}

// Status is a status code of OPC UA.
type Status ua.StatusCode

// Quality is "good", "uncertain" or "bad".
func (s Status) Quality() string {
	switch s >> 30 {
	case 0:
		return "good"
	case 1:
		return "uncertain"
	}
	return "bad"
}

// Good reports whether the value counts, if only as an estimate.
func (s Status) Good() bool { return s>>30 != 2 && s>>30 != 3 }

// overflow reports whether the server had to drop values before this one.
func (s Status) overflow() bool { return s&0x0C00 == 0x0400 && s&0x0080 != 0 }

// Name is the name of the code, like "BadNodeIdUnknown".
func (s Status) Name() string {
	code := ua.StatusCode(s &^ 0xFFFF) // without the flags
	if code == 0 {
		return "Good"
	}
	if d, ok := ua.StatusCodes[code]; ok {
		return strings.ReplaceAll(strings.TrimPrefix(d.Name, "Status"), "NodeID", "NodeId")
	}
	return fmt.Sprintf("0x%08X", uint32(code))
}

func (s Status) Error() string { return explain(ua.StatusCode(s &^ 0xFFFF)) }

func valueOf(v *ua.DataValue, namespaces []string) Value {
	if v == nil {
		return Value{Status: Status(ua.StatusBadNoData)}
	}
	out := Value{Status: Status(v.Status), Time: v.SourceTimestamp}
	if out.Time.IsZero() {
		out.Time = v.ServerTimestamp
	}
	if out.Status.Good() {
		out.Value = fromVariant(v.Value, namespaces)
	}
	return out
}

func fromVariant(v *ua.Variant, namespaces []string) any {
	if v == nil {
		return nil
	}
	return reader{namespaces}.read(reflect.ValueOf(v.Value()), 0)
}

type reader struct{ namespaces []string }

// read turns a decoded value into one for messages: numbers are float64
// unless that would round them, byte strings are buffers.
func (r reader) read(v reflect.Value, depth int) any {
	if !v.IsValid() || depth > maxDepth {
		return nil
	}
	switch x := v.Interface().(type) {
	case nil:
		return nil
	case []byte:
		if x == nil {
			return nil
		}
		return x
	case ua.ByteArray:
		return []byte(x)
	case time.Time:
		if x.IsZero() {
			return nil
		}
		return x.UTC()
	case float32:
		return number(float64(x), 32)
	case float64:
		return number(x, 64)
	case ua.StatusCode:
		return Status(x).Name()
	case *ua.GUID:
		return strings.ToLower(x.String())
	case *ua.NodeID:
		if x == nil {
			return nil
		}
		return addressOf(x, r.namespaces).String()
	case *ua.ExpandedNodeID:
		if id := local(x, r.namespaces); id != nil {
			return addressOf(id, r.namespaces).String()
		}
		return nil
	case *ua.LocalizedText:
		if x == nil {
			return nil
		}
		return x.Text
	case *ua.QualifiedName:
		if x == nil {
			return nil
		}
		return x.Name
	case *ua.Variant:
		if x == nil {
			return nil
		}
		return r.read(reflect.ValueOf(x.Value()), depth+1)
	case *ua.DataValue:
		if x == nil || x.Value == nil {
			return nil
		}
		return r.read(reflect.ValueOf(x.Value.Value()), depth+1)
	case *ua.ExtensionObject:
		return r.structure(x, depth)
	}
	switch v.Kind() {
	case reflect.Bool:
		return v.Bool()
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Int:
		if i := v.Int(); i > maxExact || i < -maxExact {
			return i
		}
		return float64(v.Int())
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		if u := v.Uint(); u > maxExact {
			return u
		}
		return float64(v.Uint())
	case reflect.String:
		return v.String()
	case reflect.Slice:
		if v.IsNil() {
			return nil
		}
		list := make([]any, v.Len())
		for i := range list {
			list[i] = r.read(v.Index(i), depth)
		}
		return list
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return r.read(v.Elem(), depth)
	case reflect.Struct:
		fields := map[string]any{}
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				fields[f.Name] = r.read(v.Field(i), depth+1)
			}
		}
		return fields
	}
	return nil
}

// structure is an object with the fields if the type is one of OPC UA itself.
// Others are only known to the server: their type and the bytes.
func (r reader) structure(x *ua.ExtensionObject, depth int) any {
	if x == nil {
		return nil
	}
	if x.Value != nil {
		return r.read(reflect.ValueOf(x.Value), depth+1)
	}
	body := x.Body()
	if len(body) == 0 {
		return nil
	}
	out := map[string]any{"body": body}
	if id := local(x.TypeID, r.namespaces); id != nil {
		out["type"] = addressOf(id, r.namespaces).String()
	}
	return out
}

func number(f float64, bits int) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	if bits == 32 { // 0.1 and not 0.10000000149
		f, _ = strconv.ParseFloat(strconv.FormatFloat(f, 'g', -1, 32), 64)
	}
	return f
}

// kind is what a node or an argument takes.
type kind struct {
	id   ua.TypeID
	rank int32 // -1: one value, 1 and more: an array, otherwise both
}

var goTypes = map[ua.TypeID]reflect.Type{
	ua.TypeIDBoolean:       reflect.TypeFor[bool](),
	ua.TypeIDSByte:         reflect.TypeFor[int8](),
	ua.TypeIDByte:          reflect.TypeFor[uint8](),
	ua.TypeIDInt16:         reflect.TypeFor[int16](),
	ua.TypeIDUint16:        reflect.TypeFor[uint16](),
	ua.TypeIDInt32:         reflect.TypeFor[int32](),
	ua.TypeIDUint32:        reflect.TypeFor[uint32](),
	ua.TypeIDInt64:         reflect.TypeFor[int64](),
	ua.TypeIDUint64:        reflect.TypeFor[uint64](),
	ua.TypeIDFloat:         reflect.TypeFor[float32](),
	ua.TypeIDDouble:        reflect.TypeFor[float64](),
	ua.TypeIDString:        reflect.TypeFor[string](),
	ua.TypeIDDateTime:      reflect.TypeFor[time.Time](),
	ua.TypeIDGUID:          reflect.TypeFor[*ua.GUID](),
	ua.TypeIDByteString:    reflect.TypeFor[[]byte](),
	ua.TypeIDXMLElement:    reflect.TypeFor[ua.XMLElement](),
	ua.TypeIDNodeID:        reflect.TypeFor[*ua.NodeID](),
	ua.TypeIDQualifiedName: reflect.TypeFor[*ua.QualifiedName](),
	ua.TypeIDLocalizedText: reflect.TypeFor[*ua.LocalizedText](),
}

// toVariant makes value one of the kind k. It fails rather than cut or round
// something off.
func toVariant(k kind, value any, namespaces []string) (*ua.Variant, error) {
	if goTypes[k.id] == nil {
		return nil, fmt.Errorf("values of this type (%s) cannot be written", typeName(k.id))
	}
	if value == nil {
		return nil, fmt.Errorf("there is no value")
	}
	list, isList := value.([]any)
	if data, ok := value.([]byte); ok && k.id == ua.TypeIDByte && k.rank != -1 {
		return ua.NewVariant(ua.ByteArray(data))
	}
	switch {
	case !isList && k.rank >= 1:
		return nil, fmt.Errorf("needs an array")
	case isList && k.rank == -1:
		return nil, fmt.Errorf("takes one value, not an array")
	case !isList:
		v, err := convert(k.id, value, namespaces)
		if err != nil {
			return nil, err
		}
		return ua.NewVariant(v.Interface())
	}
	v, err := array(k.id, list, namespaces, 0)
	if err != nil {
		return nil, err
	}
	if v.Type() == reflect.TypeFor[[]uint8]() { // not a byte string
		return ua.NewVariant(ua.ByteArray(v.Bytes()))
	}
	variant, err := ua.NewVariant(v.Interface())
	if err != nil {
		return nil, fmt.Errorf("the parts of the array do not have the same length")
	}
	return variant, nil
}

func array(id ua.TypeID, list []any, namespaces []string, depth int) (reflect.Value, error) {
	if depth > maxDepth {
		return reflect.Value{}, fmt.Errorf("the array has too many dimensions")
	}
	out := reflect.Zero(reflect.SliceOf(goTypes[id]))
	if len(list) == 0 {
		return reflect.MakeSlice(out.Type(), 0, 0), nil
	}
	for i, item := range list {
		var v reflect.Value
		var err error
		if inner, ok := item.([]any); ok {
			v, err = array(id, inner, namespaces, depth+1)
		} else {
			v, err = convert(id, item, namespaces)
		}
		switch {
		case err != nil:
			return v, fmt.Errorf("item %d: %w", i, err)
		case i == 0:
			out = reflect.MakeSlice(reflect.SliceOf(v.Type()), 0, len(list))
		case v.Type() != out.Type().Elem():
			return v, fmt.Errorf("item %d: values and arrays are mixed", i)
		}
		out = reflect.Append(out, v)
	}
	return out, nil
}

// convert makes one value of a type.
func convert(id ua.TypeID, value any, namespaces []string) (reflect.Value, error) {
	goType := goTypes[id]
	switch goType.Kind() {
	case reflect.Bool:
		if on, ok := toBool(value); ok {
			return reflect.ValueOf(on), nil
		}
		return reflect.Value{}, fmt.Errorf("needs true or false")
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, ok := toInteger(value)
		if !ok {
			return reflect.Value{}, fmt.Errorf("needs a whole number")
		}
		out := reflect.New(goType).Elem()
		if !i.IsInt64() || out.OverflowInt(i.Int64()) {
			return out, fmt.Errorf("%s does not fit into %s", i, typeName(id))
		}
		out.SetInt(i.Int64())
		return out, nil
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		i, ok := toInteger(value)
		if !ok {
			return reflect.Value{}, fmt.Errorf("needs a whole number")
		}
		out := reflect.New(goType).Elem()
		if !i.IsUint64() || out.OverflowUint(i.Uint64()) {
			return out, fmt.Errorf("%s does not fit into %s", i, typeName(id))
		}
		out.SetUint(i.Uint64())
		return out, nil
	case reflect.Float32, reflect.Float64:
		f, ok := toFloat(value)
		out := reflect.New(goType).Elem()
		if !ok {
			return out, fmt.Errorf("needs a number")
		}
		if out.OverflowFloat(f) {
			return out, fmt.Errorf("%v does not fit into %s", f, typeName(id))
		}
		out.SetFloat(f)
		return out, nil
	}
	if id == ua.TypeIDDateTime {
		t, ok := toTime(value)
		if !ok {
			return reflect.Value{}, fmt.Errorf("needs a time: a date, a text like 2026-01-31T12:00:00Z, or ms since 1970")
		}
		return reflect.ValueOf(t), nil
	}
	if id == ua.TypeIDByteString {
		if data, ok := value.([]byte); ok {
			return reflect.ValueOf(data), nil
		}
		return reflect.Value{}, fmt.Errorf("needs a buffer")
	}
	text, ok := value.(string)
	if !ok {
		return reflect.Value{}, fmt.Errorf("needs a text")
	}
	switch id {
	case ua.TypeIDGUID:
		if _, err := uuid.Parse(text); err != nil {
			return reflect.Value{}, fmt.Errorf("needs a UUID")
		}
		return reflect.ValueOf(ua.NewGUID(text)), nil
	case ua.TypeIDNodeID:
		a, err := ParseAddress(text)
		if err != nil {
			return reflect.Value{}, err
		}
		node, err := a.resolve(namespaces)
		return reflect.ValueOf(node), err
	case ua.TypeIDQualifiedName:
		return reflect.ValueOf(&ua.QualifiedName{Name: text}), nil
	case ua.TypeIDLocalizedText:
		return reflect.ValueOf(ua.NewLocalizedText(text)), nil
	}
	return reflect.ValueOf(text).Convert(goType), nil
}

func toBool(value any) (on, ok bool) {
	switch x := value.(type) {
	case bool:
		return x, true
	case string:
		return x == "true", x == "true" || x == "false"
	}
	i, ok := toInteger(value)
	if !ok || !i.IsInt64() {
		return false, false
	}
	return i.Int64() == 1, i.Int64() == 0 || i.Int64() == 1
}

func toInteger(value any) (*big.Int, bool) {
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return big.NewInt(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return new(big.Int).SetUint64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); f == math.Trunc(f) && !math.IsInf(f, 0) {
			i, _ := big.NewFloat(f).Int(nil)
			return i, true
		}
	case reflect.String:
		text := strings.TrimSpace(v.String())
		if i, ok := new(big.Int).SetString(text, 10); ok {
			return i, true
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return toInteger(f)
		}
	}
	return nil, false
}

func toFloat(value any) (float64, bool) {
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case reflect.String:
		f, err := strconv.ParseFloat(strings.TrimSpace(v.String()), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

func toTime(value any) (time.Time, bool) {
	switch x := value.(type) {
	case time.Time:
		return x.UTC(), true
	case string:
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(x))
		return t.UTC(), err == nil
	}
	ms, ok := toFloat(value)
	if !ok || math.Abs(ms) > maxExact {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(ms)).UTC(), true
}

var typeNames = map[ua.TypeID]string{
	ua.TypeIDSByte: "SByte", ua.TypeIDUint16: "UInt16", ua.TypeIDUint32: "UInt32", ua.TypeIDUint64: "UInt64",
	ua.TypeIDGUID: "Guid", ua.TypeIDXMLElement: "XmlElement", ua.TypeIDNodeID: "NodeId", ua.TypeIDExpandedNodeID: "ExpandedNodeId",
	ua.TypeIDExtensionObject: "Structure", ua.TypeIDVariant: "any",
}

func typeName(id ua.TypeID) string {
	if name, ok := typeNames[id]; ok {
		return name
	}
	return strings.TrimPrefix(id.String(), "TypeID")
}
