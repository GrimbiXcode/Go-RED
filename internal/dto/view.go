package dto

import (
	"encoding/base64"
	"math"
	"reflect"
	"strconv"
)

// BufferView is how a buffer inside of a value is sent to clients, which JSON
// has no type for.
type BufferView struct {
	Type string `json:"type"` // "Buffer"
	// Length is the size of the buffer. Base64 may hold less: the start.
	Length int    `json:"length"`
	Base64 string `json:"base64"`
}

// MaxShownBytes is how much of a buffer the debug sidebar and the context
// panel get.
const MaxShownBytes = 1024

// maxViewDepth ends a value that contains itself.
const maxViewDepth = 100

// Viewable returns a message value as JSON can show it: buffers as
// BufferView with up to maxBytes (0: all), NaN and infinite numbers as text.
// v itself stays as it is; parts that need no change are shared with it.
func Viewable(v any, maxBytes int) any { return viewable(v, maxBytes, 0) }

func viewable(v any, maxBytes, depth int) any {
	if depth > maxViewDepth {
		return "…"
	}
	switch v := v.(type) {
	case nil, string, bool, int, int64:
		return v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return strconv.FormatFloat(v, 'g', -1, 64)
		}
		return v
	case []byte:
		shown := v
		if maxBytes > 0 && len(v) > maxBytes {
			shown = v[:maxBytes]
		}
		return BufferView{Type: "Buffer", Length: len(v), Base64: base64.StdEncoding.EncodeToString(shown)}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = viewable(item, maxBytes, depth+1)
		}
		return out
	case map[string]any:
		if v == nil {
			return nil
		}
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = viewable(item, maxBytes, depth+1)
		}
		return out
	}
	// Lists and maps of other types, such as []map[string]any.
	switch r := reflect.ValueOf(v); r.Kind() {
	case reflect.Slice:
		if r.IsNil() {
			return nil
		}
		out := make([]any, r.Len())
		for i := range out {
			out[i] = viewable(r.Index(i).Interface(), maxBytes, depth+1)
		}
		return out
	case reflect.Map:
		if r.IsNil() || r.Type().Key().Kind() != reflect.String {
			return v
		}
		out := make(map[string]any, r.Len())
		for it := r.MapRange(); it.Next(); {
			out[it.Key().String()] = viewable(it.Value().Interface(), maxBytes, depth+1)
		}
		return out
	}
	return v
}

func viewableMsg(msg map[string]any) map[string]any {
	out, _ := Viewable(msg, 0).(map[string]any)
	return out
}
