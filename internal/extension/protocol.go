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
	"encoding/base64"
	"encoding/json"
	"math"
	"reflect"
	"sync"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ProtocolVersion is what both sides announce; it changes when an existing
// message changes its meaning.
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
	Seq   uint64         `json:"seq,omitempty"`
	Port  int            `json:"port,omitempty"`
	Msg   map[string]any `json:"msg,omitempty"`
	Error string         `json:"error,omitempty"`

	// status, log
	Fill  string `json:"fill,omitempty"`
	Shape string `json:"shape,omitempty"`
	Text  string `json:"text,omitempty"`
	Level string `json:"level,omitempty"`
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

// encode turns a message value into one encoding/json can write.
func encode(v any, refs *refTable) any {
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
			out[k] = encode(item, refs)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = encode(item, refs)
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
