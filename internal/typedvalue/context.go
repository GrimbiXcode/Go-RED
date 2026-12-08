package typedvalue

import (
	"strings"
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

// contextGet reads a key from a context store. Like Node-RED, a dotted
// key reads into the stored value: "a.b" is property b of the value
// stored under a.
func contextGet(s ContextGetter, key string) (interface{}, bool) {
	root, path, nested := strings.Cut(key, ".")
	v, ok := s.Get(root)
	if !ok || !nested {
		return v, ok
	}
	m, isMap := v.(map[string]interface{})
	if !isMap {
		return nil, false
	}
	return lookupPath(m, path)
}

// contextSet writes value at key. A dotted key replaces the stored value
// with a copy that has the property set (maps along the path are copied,
// so readers holding the old value never see it change).
func contextSet(s ContextAccessor, key string, value interface{}) {
	root, path, nested := strings.Cut(key, ".")
	if !nested {
		s.Set(root, value)
		return
	}
	old, _ := s.Get(root)
	m, _ := old.(map[string]interface{})
	s.Set(root, setPathCopy(m, strings.Split(path, "."), value))
}

// contextDelete removes key; a dotted key removes the property from a copy
// of the stored value.
func contextDelete(s ContextAccessor, key string) {
	root, path, nested := strings.Cut(key, ".")
	if !nested {
		s.Delete(root)
		return
	}
	old, ok := s.Get(root)
	m, isMap := old.(map[string]interface{})
	if !ok || !isMap {
		return
	}
	segs := strings.Split(path, ".")
	parent, found := lookupPath(m, strings.Join(segs[:len(segs)-1], "."))
	if len(segs) > 1 && !found {
		return
	}
	if pm, ok := parent.(map[string]interface{}); !ok || pm == nil {
		return
	} else if _, has := pm[segs[len(segs)-1]]; !has {
		return
	}
	s.Set(root, deletePathCopy(m, segs))
}

// setPathCopy returns a copy of m with value at segs, copying every map on
// the way and creating missing ones.
func setPathCopy(m map[string]interface{}, segs []string, value interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	if len(segs) == 1 {
		out[segs[0]] = value
		return out
	}
	child, _ := out[segs[0]].(map[string]interface{})
	out[segs[0]] = setPathCopy(child, segs[1:], value)
	return out
}

// deletePathCopy returns a copy of m without segs (which must exist).
func deletePathCopy(m map[string]interface{}, segs []string) map[string]interface{} {
	out := make(map[string]interface{}, len(m))
	for k, v := range m {
		out[k] = v
	}
	if len(segs) == 1 {
		delete(out, segs[0])
		return out
	}
	child, _ := out[segs[0]].(map[string]interface{})
	out[segs[0]] = deletePathCopy(child, segs[1:])
	return out
}
