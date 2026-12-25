package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
)

// Node-RED's context endpoints (docs/PROTOCOL.md, "Node-RED admin API"):
//
//	GET    /context/global[/{key}]       ?store=
//	GET    /context/flow/{id}[/{key}]    ?store=
//	GET    /context/node/{id}[/{key}]    ?store=
//	DELETE /context/{scope}/{id}/{key}   ?store=  (global: /context/global/{key})
//
// Values are encoded as Node-RED's debug sidebar shows them, {msg, format}.

// contextMaxLength is how much of a string, array or object a value
// shows, Node-RED's debugMaxLength.
const contextMaxLength = 1000

// encodeContextValue renders a context value as Node-RED does
// (util.encodeObject): msg is always a string, format names the type. A buffer
// is hexadecimal; inside of an object or array it is a dto.BufferView.
func encodeContextValue(v any, present bool) map[string]any {
	if !present {
		return map[string]any{"msg": "(undefined)", "format": "undefined"}
	}
	switch v := v.(type) {
	case nil:
		return map[string]any{"msg": "null", "format": "null"}
	case string:
		msg := v
		if utf8.RuneCountInString(v) > contextMaxLength {
			msg = string([]rune(v)[:contextMaxLength]) + "..."
		}
		return map[string]any{"msg": msg, "format": "string[" + strconv.Itoa(utf8.RuneCountInString(v)) + "]"}
	case bool:
		return map[string]any{"msg": strconv.FormatBool(v), "format": "boolean"}
	case float64, float32, int, int64, int32, uint, uint64, uint32, json.Number:
		return map[string]any{"msg": fmt.Sprint(v), "format": "number"}
	case []byte:
		data := v
		if len(data) > contextMaxLength {
			data = data[:contextMaxLength]
		}
		return map[string]any{"msg": hex.EncodeToString(data), "format": "buffer[" + strconv.Itoa(len(v)) + "]"}
	case []any:
		shown := v
		if len(v) > contextMaxLength {
			shown = v[:contextMaxLength]
			data, _ := json.Marshal(map[string]any{"__enc__": true, "type": "array", "data": dto.Viewable(shown, contextMaxLength), "length": len(v)})
			return map[string]any{"msg": string(data), "format": "array[" + strconv.Itoa(len(v)) + "]"}
		}
		data, err := json.Marshal(dto.Viewable(shown, contextMaxLength))
		if err != nil {
			return map[string]any{"msg": "[unencodable]", "format": "array[" + strconv.Itoa(len(v)) + "]"}
		}
		return map[string]any{"msg": string(data), "format": "array[" + strconv.Itoa(len(v)) + "]"}
	}
	data, err := json.Marshal(dto.Viewable(v, contextMaxLength))
	if err != nil {
		return map[string]any{"msg": "[unencodable]", "format": fmt.Sprintf("%T", v)}
	}
	if len(data) > 0 && data[0] == '[' {
		var list []any
		if json.Unmarshal(data, &list) == nil {
			return encodeContextValue(list, true)
		}
	}
	return map[string]any{"msg": string(data), "format": "Object"}
}

// contextTarget reads scope and ID from the path: "global" has none.
func contextTarget(r *http.Request) (engine.ContextScope, string, bool) {
	switch scope := engine.ContextScope(r.PathValue("scope")); scope {
	case engine.ContextScopeFlow:
		return scope, nodered.AdminID(r.PathValue("id")), true
	case engine.ContextScopeNode:
		return scope, r.PathValue("id"), true
	case "":
		return engine.ContextScopeGlobal, "", true
	}
	return "", "", false
}

// handleAdminGetContext answers GET /context/...: with a key, its value
// from the default store or ?store= ({msg, format}, plus "store" when it
// is not the default); without a key, every key of every store (or of
// ?store=) as {store: {key: {msg, format}}}.
func (s *server) handleAdminGetContext(w http.ResponseWriter, r *http.Request) {
	scope, id, ok := contextTarget(r)
	if !ok {
		writeAdminError(w, http.StatusNotFound, "not_found", "unknown context scope")
		return
	}
	store := r.URL.Query().Get("store")
	if key := r.PathValue("key"); key != "" {
		ctx, err := s.engine.OpenContext(store, scope, id)
		if err != nil {
			writeAdminEngineError(w, err)
			return
		}
		value, present := ctx.Get(key)
		encoded := encodeContextValue(value, present)
		if store != "" && store != s.engine.DefaultContextStore() {
			encoded["store"] = store
		}
		writeJSON(w, http.StatusOK, encoded)
		return
	}
	stores := s.engine.DistinctContextStores()
	if store != "" {
		stores = []string{store}
	}
	result := map[string]any{}
	for _, name := range stores {
		ctx, err := s.engine.OpenContext(name, scope, id)
		if err != nil {
			writeAdminEngineError(w, err)
			return
		}
		keys := ctx.Keys()
		sort.Strings(keys)
		values := map[string]any{}
		for _, key := range keys {
			value, present := ctx.Get(key)
			values[key] = encodeContextValue(value, present)
		}
		result[name] = values
	}
	writeJSON(w, http.StatusOK, result)
}

// handleAdminDeleteContext answers DELETE /context/.../{key}: the key goes
// from the default store or ?store=; 204.
func (s *server) handleAdminDeleteContext(w http.ResponseWriter, r *http.Request) {
	scope, id, ok := contextTarget(r)
	if !ok {
		writeAdminError(w, http.StatusNotFound, "not_found", "unknown context scope")
		return
	}
	ctx, err := s.engine.OpenContext(r.URL.Query().Get("store"), scope, id)
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	ctx.Delete(r.PathValue("key"))
	w.WriteHeader(http.StatusNoContent)
}
