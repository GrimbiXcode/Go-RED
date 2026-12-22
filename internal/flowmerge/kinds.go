package flowmerge

import (
	"slices"
	"strconv"
)

// Pseudo nodes of a subflow: its input and its outputs.
const (
	subflowInput  = "$in"
	subflowOutput = "$out"
)

// Properties that only say where something is.
var (
	flowLayout  = []string{"order"}
	nodeLayout  = []string{"position"}
	groupLayout = []string{"x", "y", "w", "h"}
	portLayout  = []string{"x", "y"}
)

// special adds the layout properties to the special ones of a record.
func special(moved []string, funcs map[string]mergeFunc) map[string]mergeFunc {
	for _, key := range moved {
		funcs[key] = layout
	}
	return funcs
}

func (m *merger) root(kind Kind, b any, o, t map[string]any) any {
	switch kind {
	case Dashboard:
		return m.properties("", b, o, t, map[string]mergeFunc{"sections": m.sections})
	case Points:
		return m.properties("", b, o, t, map[string]mergeFunc{"points": m.points})
	}
	return m.flow(kind, b, o, t)
}

// flow merges a flow or a subflow. Nodes and groups come first: wires and
// members depend on which of them there are.
func (m *merger) flow(kind Kind, b any, o, t map[string]any) any {
	base, _ := asObject(b)
	node := m.record(special(nodeLayout, map[string]mergeFunc{"config": m.record(nil)}))
	nodes := m.items("/nodes", get(base, "nodes"), get(o, "nodes"), get(t, "nodes"), nodeLayout, node)
	groups := m.groups(get(base, "groups"), get(o, "groups"), get(t, "groups"), nodes)
	out := m.properties("", b, o, t, special(flowLayout, map[string]mergeFunc{
		"nodes":       fixed(nodes),
		"groups":      fixed(groups),
		"connections": fixed(nil), // below, they need the outputs
		"config":      m.record(map[string]mergeFunc{"environment": m.record(nil)}),
		"env":         m.env,
		"inputs":      m.ports,
		"outputs":     m.ports,
	})).(map[string]any)
	if len(groups) == 0 {
		delete(out, "groups")
	}
	if _, ok := out["connections"]; ok {
		inputs, outputs := 0, 0
		if kind == Subflow {
			in, _ := asList(out["inputs"])
			ports, _ := asList(out["outputs"])
			inputs, outputs = len(in), len(ports)
		}
		out["connections"] = m.wires(get(base, "connections"), o["connections"], t["connections"], func(wire map[string]any) bool {
			source, target := text(wire["sourceNode"]), text(wire["targetNode"])
			from, to := nodes[source] != nil, nodes[target] != nil
			if source == subflowInput {
				from = from || inputs > 0
			}
			if target == subflowOutput {
				port, err := strconv.Atoi(text(wire["targetPort"]))
				to = to || err == nil && port >= 0 && port < outputs
			}
			return from && to
		})
	}
	return out
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// env merges a list of variables, which a file leaves out when it is empty.
func (m *merger) env(path string, b, o, t any) any {
	v := m.keyed("name", m.record(nil))(path, b, o, t)
	if list, ok := v.([]any); ok && len(list) == 0 {
		return absent
	}
	return v
}

func (m *merger) points(path string, b, o, t any) any {
	point := m.together("control", "kind", controlFits, m.record(nil))
	v := m.keyed("path", point)(path, b, o, t)
	byPath := func(a, b any) int { return cmpText(a, b, "path") }
	ours, _ := asList(o)
	theirs, _ := asList(t)
	if list, ok := v.([]any); ok && slices.IsSortedFunc(ours, byPath) && slices.IsSortedFunc(theirs, byPath) {
		// The server writes them sorted: another order would be a change.
		list = slices.Clone(list)
		slices.SortStableFunc(list, byPath)
		return list
	}
	return v
}

// controlFits: a control needs its kind of point.
func controlFits(point map[string]any) bool {
	control, _ := point["control"].(map[string]any)
	kind := text(point["kind"])
	needs, ok := map[string]string{"switch": "boolean", "slider": "number", "select": "text"}[text(control["kind"])]
	return !ok || kind == needs || kind == "auto" || kind == ""
}

// ports merges the inputs or outputs of a subflow. They have no ID and
// wires go by their position, so a side adds or removes ports as a whole.
func (m *merger) ports(path string, b, o, t any) any {
	base, baseOK := portList(b)
	ours, oursOK := portList(o)
	theirs, theirsOK := portList(t)
	if !baseOK || !oursOK || !theirsOK {
		return m.atom(path, b, o, t)
	}
	out := []any{}
	if len(base) == len(ours) && len(base) == len(theirs) {
		port := m.record(special(portLayout, map[string]mergeFunc{}))
		for i := range base {
			out = append(out, port(join(path, strconv.Itoa(i)), base[i], ours[i], theirs[i]))
		}
		return out
	}
	still := func(list []any) []any {
		out := make([]any, len(list))
		for i, port := range list {
			out[i] = without(port, portLayout)
		}
		return out
	}
	chosen, other := ours, theirs
	if v, ok := unchanged(still(base), still(ours), still(theirs)); !ok {
		return m.valueConflict(path, "", b, o, t)
	} else if !equal(v, still(ours)) {
		chosen, other = theirs, ours
	}
	for i, port := range chosen {
		if i < len(base) && i < len(other) && equal(port, base[i]) && equal(without(port, portLayout), without(other[i], portLayout)) {
			port = other[i] // moved there
		}
		out = append(out, port)
	}
	return out
}

func portList(v any) ([]any, bool) {
	list, ok := asList(v)
	return list, ok && !slices.ContainsFunc(list, func(port any) bool {
		_, ok := port.(map[string]any)
		return !ok
	})
}

type wireKey struct{ source, sourcePort, target, targetPort string }

func keyOf(wire map[string]any) wireKey {
	port := func(key, standard string) string {
		if s := text(wire[key]); s != "" {
			return s
		}
		return standard
	}
	return wireKey{text(wire["sourceNode"]), port("sourcePort", "output"), text(wire["targetNode"]), port("targetPort", "input")}
}

// wires merges the connections as a set and leaves out those which do not
// connect anything any more.
func (m *merger) wires(b, o, t any, connects func(map[string]any) bool) []any {
	ids := namer{used: map[string]bool{}, last: map[string]int{}}
	keys := func(v any) map[wireKey]bool {
		list, _ := asList(v)
		out := make(map[wireKey]bool, len(list))
		for _, item := range list {
			wire := item.(map[string]any)
			out[keyOf(wire)] = true
			ids.used[text(wire["id"])] = true
		}
		return out
	}
	inBase, inOurs, inTheirs := keys(b), keys(o), keys(t)
	out, done, taken := []any{}, map[wireKey]bool{}, map[string]bool{}
	add := func(v any, inOther map[wireKey]bool, other Side) {
		list, _ := asList(v)
		for _, item := range list {
			wire := item.(map[string]any)
			key := keyOf(wire)
			removed := inBase[key] && !inOther[key] && m.overruled[key.source] != other && m.overruled[key.target] != other
			if done[key] || removed || !connects(wire) {
				continue
			}
			done[key] = true
			if id, ok := wire["id"].(string); ok {
				if taken[id] {
					wire = with(wire, "id", ids.fresh(id))
				}
				taken[id] = true
			}
			out = append(out, wire)
		}
	}
	add(o, inTheirs, Theirs)
	add(t, inOurs, Ours)
	return out
}

// groups merges the groups. Their members come after all of them, because
// a group can be a member too.
func (m *merger) groups(b, o, t any, nodes map[string]any) map[string]any {
	group := m.record(special(groupLayout, map[string]mergeFunc{"env": m.env, "nodes": func(_ string, _, o, t any) any {
		if o == absent {
			return t
		}
		return o
	}}))
	out := m.items("/groups", b, o, t, groupLayout, group)
	base, _ := objects(b)
	ours, _ := objects(o)
	theirs, _ := objects(t)

	members := map[string][]string{}
	for _, id := range union(out, nil) {
		members[id] = m.members(base[id], ours[id], theirs[id])
	}
	// Each member has one group, the one ours has it in if both moved it,
	// and no group is inside itself.
	top := map[string]string{} // from a member towards its outermost group
	outermost := func(id string) string {
		root := id
		for next, ok := top[root]; ok; next, ok = top[root] {
			root = next
		}
		for id != root {
			id, top[id] = top[id], root
		}
		return root
	}
	owner := map[string]string{}
	for _, first := range []bool{true, false} {
		for _, id := range union(out, nil) {
			list, _ := stringList(ours[id]["nodes"])
			had := set(list)
			for _, member := range members[id] {
				_, owned := owner[member]
				if had[member] != first || owned || nodes[member] == nil && out[member] == nil || outermost(id) == member {
					continue
				}
				owner[member] = id
				top[member] = id
			}
		}
	}
	for id, v := range out {
		list, placed := []any{}, map[string]bool{}
		for _, member := range members[id] {
			if in, ok := owner[member]; ok && in == id && !placed[member] {
				placed[member] = true
				list = append(list, member)
			}
		}
		out[id] = with(v.(map[string]any), "nodes", list)
	}
	return out
}

func (m *merger) members(b, o, t map[string]any) []string {
	base, _ := stringList(b["nodes"])
	ours, _ := stringList(o["nodes"])
	theirs, _ := stringList(t["nodes"])
	if o == nil {
		return theirs
	}
	if t == nil {
		return ours
	}
	inBase, inOurs, inTheirs := set(base), set(ours), set(theirs)
	return order(base, ours, theirs, func(id string) bool {
		switch {
		case !inBase[id] || inOurs[id] && inTheirs[id]:
			return true
		case inOurs[id]:
			return m.overruled[id] == Theirs
		default:
			return m.overruled[id] == Ours
		}
	})
}
