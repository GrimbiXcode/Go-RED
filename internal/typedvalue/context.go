package typedvalue

import (
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ContextStores selects a named context store (Node-RED's contextStorage)
// for a flow or global access: it returns the scope t (TypeFlow or
// TypeGlobal) in the store called name, or nil to use the default store.
type ContextStores func(t Type, name string) ContextAccessor

// ParseContextKey splits a context key in Node-RED's store syntax,
// "#:(store)::key", into the store name and the key. A key without the
// prefix has no store name ("" = the default store).
func ParseContextKey(key string) (store, rest string) {
	if !strings.HasPrefix(key, "#:(") {
		return "", key
	}
	end := strings.Index(key, ")::")
	if end < 0 {
		return "", key
	}
	return key[3:end], key[end+3:]
}

// contextFor picks the store for a flow/global key: the named store when
// the key names one and stores knows it, else def. It returns the key
// without the store prefix.
func contextFor(t Type, key string, def ContextAccessor, stores ContextStores) (ContextAccessor, string) {
	name, rest := ParseContextKey(key)
	if name != "" && stores != nil {
		if s := stores(t, name); s != nil {
			return s, rest
		}
	}
	return def, rest
}

// contextKey splits a context key into the stored key and the path into
// its value: "a.b[0]" is property b, element 0 of the value stored under
// a. A key that is not a valid property expression is used whole.
func contextKey(key string) (string, []Segment) {
	segs := segmentsOf(key)
	if len(segs) == 0 || segs[0].IsIndex {
		return key, nil
	}
	return segs[0].Key, segs[1:]
}

// contextGet reads a key from a context store. Like Node-RED, a nested
// key reads into the stored value. The result is a copy, since it usually
// ends up in a message, which nodes may change.
func contextGet(s ContextGetter, key string) (interface{}, bool) {
	root, path := contextKey(key)
	v, ok := s.Get(root)
	if ok && len(path) > 0 {
		v, ok = get(v, path)
	}
	return registry.CloneValue(v), ok
}

// contextSet writes a copy of value at key. A nested key replaces the stored value
// with a copy that has the property set (objects and arrays along the
// path are copied, so readers holding the old value never see it change).
func contextSet(s ContextAccessor, key string, value interface{}) {
	value = registry.CloneValue(value)
	root, path := contextKey(key)
	if len(path) == 0 {
		s.Set(root, value)
		return
	}
	old, _ := s.Get(root)
	s.Set(root, set(copyContainers(old, path), path, value))
}

// contextDelete removes key; a nested key removes the property from a
// copy of the stored value.
func contextDelete(s ContextAccessor, key string) {
	root, path := contextKey(key)
	if len(path) == 0 {
		s.Delete(root)
		return
	}
	old, ok := s.Get(root)
	if !ok {
		return
	}
	if _, found := get(old, path); !found {
		return
	}
	s.Set(root, del(copyContainers(old, path), path))
}
