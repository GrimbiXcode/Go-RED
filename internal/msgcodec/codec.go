// Package msgcodec writes messages as JSON and reads them back as they were:
// buffers, times and large integers stay what they are. Queues, the
// failed messages of a flow and context on disk are stored like this.
package msgcodec

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A message is stored as JSON. What JSON has no value for is an object with
// one key that starts with "$"; a real object of that shape is wrapped in
// "$object".
const (
	keyBytes  = "$bytes"  // []byte, base64
	keyTime   = "$time"   // time.Time
	keyInt    = "$int"    // an integer beyond the precision of float64
	keyFloat  = "$float"  // NaN, +Inf, -Inf
	keyObject = "$object" // a map that looks like one of these
)

// maxExact is the largest integer up to which float64 holds all of them.
const maxExact = 1 << 53

// maxDepth stops a value that contains itself.
const maxDepth = 200

// Encode returns msg as it is stored, and the properties that cannot be, such
// as the connection an "http in" node leaves for "http response". Those named
// in skip are left out without a word.
func Encode(msg registry.Msg, skip ...string) (data []byte, left []string, err error) {
	out := make(map[string]any, len(msg))
	for k, v := range msg {
		if slices.Contains(skip, k) {
			continue
		}
		e, err := pack(v, 0)
		if err != nil {
			left = append(left, k)
			continue
		}
		out[k] = e
	}
	sort.Strings(left)
	data, err = json.Marshal(out)
	return data, left, err
}

// Decode reads what Encode wrote.
func Decode(data []byte) (registry.Msg, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	msg := make(registry.Msg, len(raw)+2)
	for k, v := range raw {
		d, err := unpack(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		msg[k] = d
	}
	return msg, nil
}

// EncodeValue returns a single value as Encode stores the properties of a
// message.
func EncodeValue(v any) ([]byte, error) {
	packed, err := pack(v, 0)
	if err != nil {
		return nil, err
	}
	return json.Marshal(packed)
}

// DecodeValue reads what EncodeValue wrote.
func DecodeValue(data []byte) (any, error) {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return unpack(v)
}

func pack(v any, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("nested too deeply")
	}
	switch x := v.(type) {
	case nil, bool, string, json.Number:
		return x, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return map[string]any{keyFloat: strconv.FormatFloat(x, 'g', -1, 64)}, nil
		}
		return x, nil
	case []byte:
		return map[string]any{keyBytes: base64.StdEncoding.EncodeToString(x)}, nil
	case time.Time:
		return map[string]any{keyTime: x.Format(time.RFC3339Nano)}, nil
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Bool:
		return r.Bool(), nil
	case reflect.String:
		return r.String(), nil
	case reflect.Float32, reflect.Float64:
		return pack(r.Float(), depth)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if i := r.Int(); i > maxExact || i < -maxExact {
			return map[string]any{keyInt: strconv.FormatInt(i, 10)}, nil
		}
		return r.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u := r.Uint(); u > maxExact && u <= math.MaxInt64 {
			return map[string]any{keyInt: strconv.FormatUint(u, 10)}, nil
		}
		return r.Uint(), nil
	case reflect.Slice, reflect.Array:
		if r.Kind() == reflect.Slice && r.IsNil() {
			return nil, nil
		}
		out := make([]any, r.Len())
		for i := range out {
			e, err := pack(r.Index(i).Interface(), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = e
		}
		return out, nil
	case reflect.Map:
		if r.Type().Key().Kind() != reflect.String {
			break
		}
		if r.IsNil() {
			return nil, nil
		}
		out := make(map[string]any, r.Len())
		special := false
		for it := r.MapRange(); it.Next(); {
			e, err := pack(it.Value().Interface(), depth+1)
			if err != nil {
				return nil, err
			}
			out[it.Key().String()] = e
			special = strings.HasPrefix(it.Key().String(), "$")
		}
		if special && len(out) == 1 {
			return map[string]any{keyObject: out}, nil
		}
		return out, nil
	}
	return nil, fmt.Errorf("a %T cannot be stored", v)
}

func unpack(v any) (any, error) {
	switch x := v.(type) {
	case []any:
		for i := range x {
			d, err := unpack(x[i])
			if err != nil {
				return nil, err
			}
			x[i] = d
		}
		return x, nil
	case map[string]any:
		if len(x) == 1 {
			for k, v := range x {
				switch k {
				case keyBytes:
					s, _ := v.(string)
					return base64.StdEncoding.DecodeString(s)
				case keyTime:
					s, _ := v.(string)
					return time.Parse(time.RFC3339Nano, s)
				case keyInt:
					s, _ := v.(string)
					return strconv.ParseInt(s, 10, 64)
				case keyFloat:
					s, _ := v.(string)
					return strconv.ParseFloat(s, 64)
				case keyObject:
					inner, ok := v.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("%s holds no object", keyObject)
					}
					return unpackMap(inner)
				}
			}
		}
		return unpackMap(x)
	}
	return v, nil
}

func unpackMap(m map[string]any) (any, error) {
	for k, v := range m {
		d, err := unpack(v)
		if err != nil {
			return nil, err
		}
		m[k] = d
	}
	return m, nil
}
