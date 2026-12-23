package typedvalue

import (
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ContextAccessor is the read-write counterpart to ContextGetter, needed by
// PropertyRef.Set/Delete for flow/global targets. registry.ContextStore
// satisfies it structurally.
type ContextAccessor interface {
	ContextGetter
	Set(key string, value interface{})
	Delete(key string)
}

// PropertyRef identifies a single mutable location a node can read, write,
// or delete: a dot-path into the message payload, or a flow/global context
// key. Used by nodes like Change (set/change/delete/move) and Switch (the
// property under test) wherever Node-RED's editor lets a user target
// "msg."/"flow."/"global." rather than only a literal.
type PropertyRef struct {
	Type Type   // TypeMsg, TypeFlow, or TypeGlobal - any other Type is invalid here
	Path string // message property expression ("payload.items[0]", see ParsePath), or a context key ("#:(store)::a.b")
}

// PropertyResolver supplies the data a PropertyRef reads from or writes to.
type PropertyResolver struct {
	Message       map[string]interface{}
	FlowContext   ContextAccessor
	GlobalContext ContextAccessor
	// Stores resolves "#:(store)::key" to a named context store; nil (or a
	// nil result) uses FlowContext/GlobalContext.
	Stores ContextStores
}

// context returns the store and bare key of a flow/global ref, nil when
// that context is not available.
func (ref PropertyRef) context(r PropertyResolver) (ContextAccessor, string) {
	def := r.FlowContext
	if ref.Type == TypeGlobal {
		def = r.GlobalContext
	}
	return contextFor(ref.Type, ref.Path, def, r.Stores)
}

// Get reads the value at ref. A missing message path or context key
// resolves to (nil, false), not an error, mirroring Value.Resolve's msg/
// flow/global handling.
func (ref PropertyRef) Get(r PropertyResolver) (interface{}, bool) {
	switch ref.Type {
	case TypeMsg:
		return lookupPath(r.Message, ref.Path)
	case TypeFlow, TypeGlobal:
		store, key := ref.context(r)
		if store == nil {
			return nil, false
		}
		return contextGet(store, key)
	default:
		return nil, false
	}
}

// Set writes value at ref, creating intermediate maps along Path as needed
// for TypeMsg (mirroring Node-RED's Change node "set" behavior, which does
// the same rather than erroring on a missing intermediate object).
func (ref PropertyRef) Set(r PropertyResolver, value interface{}) error {
	switch ref.Type {
	case TypeMsg:
		if r.Message == nil {
			return fmt.Errorf("typedvalue: message is nil")
		}
		return setPath(r.Message, ref.Path, value)
	case TypeFlow, TypeGlobal:
		store, key := ref.context(r)
		if store == nil {
			return fmt.Errorf("typedvalue: %s context is not available", ref.Type)
		}
		contextSet(store, key, value)
		return nil
	default:
		return fmt.Errorf("typedvalue: unsupported property ref type %q", ref.Type)
	}
}

// Delete removes the value at ref. A missing path/key is a no-op, not an
// error.
func (ref PropertyRef) Delete(r PropertyResolver) error {
	switch ref.Type {
	case TypeMsg:
		if r.Message != nil {
			deletePath(r.Message, ref.Path)
		}
		return nil
	case TypeFlow, TypeGlobal:
		store, key := ref.context(r)
		if store == nil {
			return fmt.Errorf("typedvalue: %s context is not available", ref.Type)
		}
		contextDelete(store, key)
		return nil
	default:
		return fmt.Errorf("typedvalue: unsupported property ref type %q", ref.Type)
	}
}

// setPath writes value at a property expression within msg, creating
// objects and arrays on the way (overwriting values that are neither,
// matching Node-RED's Change node rather than erroring).
//
// A value that contains the place it goes to ("set msg.payload to msg") is
// copied first: a message that contains itself cannot be cloned or encoded.
func setPath(msg map[string]interface{}, path string, value interface{}) error {
	segs, err := ParsePath(path)
	if err != nil {
		return err
	}
	if len(segs) == 0 || segs[0].IsIndex {
		return fmt.Errorf("typedvalue: cannot set the whole message")
	}
	if contains(value, innermost(msg, segs)) {
		value = registry.CloneValue(value)
	}
	set(msg, segs, value)
	return nil
}

// deletePath removes the value at a property expression within msg. A
// missing step, or an invalid expression, is a no-op.
func deletePath(msg map[string]interface{}, path string) {
	if segs := segmentsOf(path); len(segs) > 0 {
		del(msg, segs)
	}
}
