// Package extension runs node types that live in another process, in any
// language. The process speaks newline-delimited JSON on standard input and
// output (docs/EXTENSIONS.md); standard error goes to the server's log.
//
// Start launches the process, waits for the node types it offers and
// registers them. From then on they are ordinary registry nodes: the engine
// does not know that their work happens elsewhere. When the process dies,
// running messages fail, the server goes on, and the process is started
// again with the nodes that are deployed.
package extension

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ProtocolVersion is what both sides announce. Version 1 is stable: messages
// and fields may be added, and each side ignores those it does not know, but
// what is there keeps its name and meaning (docs/EXTENSIONS.md). Anything else
// needs a new version, and the server goes on speaking 1.
const ProtocolVersion = 1

// frame is every message of the protocol, in both directions; Type says
// which fields count.
type frame struct {
	Type string `json:"type"`

	// init, hello
	Protocol int                     `json:"protocol,omitempty"`
	Nodes    []registry.NodeMetadata `json:"nodes,omitempty"`

	// Node is the instance: a number the server gives with "open". A
	// redeployed node is a new instance.
	Node uint64 `json:"node,omitempty"`

	// open
	NodeType string         `json:"nodeType,omitempty"`
	ID       string         `json:"id,omitempty"`
	Flow     string         `json:"flow,omitempty"`
	Name     string         `json:"name,omitempty"`
	Config   map[string]any `json:"config,omitempty"`

	// input, send, done, error
	Seq   uint64  `json:"seq,omitempty"`
	Port  int     `json:"port,omitempty"`
	Msg   message `json:"msg,omitempty"`
	Error string  `json:"error,omitempty"`

	// status, log
	Fill  string `json:"fill,omitempty"`
	Shape string `json:"shape,omitempty"`
	Text  string `json:"text,omitempty"`
	Level string `json:"level,omitempty"`
}

// message is a msg on the wire. Integers beyond the precision of float64 are
// read as int64, so that they come back as they were sent.
type message map[string]any

const maxExact = 1 << 53

func (m *message) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	for k, v := range raw {
		raw[k] = numbers(v)
	}
	*m = raw
	return nil
}

func numbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if !strings.ContainsAny(x.String(), ".eE") {
			if i, err := x.Int64(); err == nil && (i > maxExact || i < -maxExact) {
				return i
			}
		}
		f, err := x.Float64()
		if err != nil {
			return x.String() // beyond float64
		}
		return f
	case map[string]any:
		for k, item := range x {
			x[k] = numbers(item)
		}
	case []any:
		for i, item := range x {
			x[i] = numbers(item)
		}
	}
	return v
}

// Wire forms of values JSON has no place for: {"$buffer": "<base64>"} is
// binary data, {"$ref": "<id>"} a value only the server can hold (the open
// HTTP request a message came from), which it puts back when the extension
// sends the message on.
const (
	bufferKey = "$buffer"
	refKey    = "$ref"
)

// maxRefs is how many values an instance keeps for its extension; the
// oldest go first.
const maxRefs = 1024

// refTable keeps the values sent as {"$ref": id}. The IDs are random, so a
// payload from outside that looks like a reference finds nothing.
type refTable struct {
	mu     sync.Mutex
	values map[string]any
	order  []string
}

func (t *refTable) put(v any) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.values == nil {
		t.values = map[string]any{}
	}
	id := uuid.NewString()
	t.values[id] = v
	t.order = append(t.order, id)
	if len(t.order) > maxRefs {
		delete(t.values, t.order[0])
		t.order = t.order[1:]
	}
	return id
}

func (t *refTable) get(id string) (any, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.values[id]
	return v, ok
}

// maxDepth stops a value that contains itself; what is deeper is sent as a
// reference.
const maxDepth = 200

// encode turns a message value into one encoding/json can write.
func encode(v any, refs *refTable) any { return encodeAt(v, refs, 0) }

func encodeAt(v any, refs *refTable, depth int) any {
	if depth > maxDepth {
		return map[string]any{refKey: refs.put(v)}
	}
	switch x := v.(type) {
	case nil, string, bool, int, int64, json.Number:
		return x
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return x
	case []byte:
		return map[string]any{bufferKey: base64.StdEncoding.EncodeToString(x)}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = encodeAt(item, refs, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = encodeAt(item, refs, depth+1)
		}
		return out
	}
	switch r := reflect.ValueOf(v); r.Kind() {
	case reflect.Slice, reflect.Array:
		if _, own := v.(json.Marshaler); own || r.Kind() == reflect.Slice && r.IsNil() {
			break
		}
		out := make([]any, r.Len())
		for i := range out {
			out[i] = encodeAt(r.Index(i).Interface(), refs, depth+1)
		}
		return out
	case reflect.Map:
		if _, own := v.(json.Marshaler); own || r.IsNil() || r.Type().Key().Kind() != reflect.String {
			break
		}
		out := make(map[string]any, r.Len())
		for _, k := range r.MapKeys() {
			out[k.String()] = encodeAt(r.MapIndex(k).Interface(), refs, depth+1)
		}
		return out
	}
	switch reflect.TypeOf(v).Kind() {
	case reflect.Pointer, reflect.Func, reflect.Chan, reflect.UnsafePointer:
	default:
		if data, err := json.Marshal(v); err == nil {
			return json.RawMessage(data)
		}
	}
	return map[string]any{refKey: refs.put(v)}
}

// decode undoes encode. A reference the server no longer holds becomes nil.
func decode(v any, refs *refTable) any {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 1 {
			if s, ok := x[bufferKey].(string); ok {
				if data, err := base64.StdEncoding.DecodeString(s); err == nil {
					return data
				}
			}
			if id, ok := x[refKey].(string); ok {
				value, _ := refs.get(id)
				return value
			}
		}
		for k, item := range x {
			x[k] = decode(item, refs)
		}
	case []any:
		for i, item := range x {
			x[i] = decode(item, refs)
		}
	}
	return v
}
