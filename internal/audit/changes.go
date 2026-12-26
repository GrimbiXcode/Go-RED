package audit

import (
	"cmp"
	"maps"
	"reflect"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// maxListed is how many nodes an entry names; the others are counted.
const maxListed = 50

// NodeRef names a node in the details of an entry.
type NodeRef struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
	// Fields are the names of what changed. The values are not kept: they
	// may be secret, and the versions and backups of a flow have them.
	Fields []string `json:"fields,omitempty"`
}

// Changes says what differs between two states of a flow, by node; nil if
// nothing does. Before must have the stored secrets; a placeholder in after
// stands for the one before.
func Changes(before, after *engine.Flow) map[string]any {
	out := canvas(before.Nodes, after.Nodes, before.Connections, after.Connections, before.Groups, after.Groups)
	settings(out, map[string]bool{
		"name":        before.Name != after.Name,
		"description": before.Description != after.Description,
		"config":      !sameConfig(before.Config, after.Config),
	})
	return orNil(out)
}

// SubflowChanges is Changes for subflows.
func SubflowChanges(before, after *engine.Subflow) map[string]any {
	out := canvas(before.Nodes, after.Nodes, before.Connections, after.Connections, before.Groups, after.Groups)
	settings(out, map[string]bool{
		"name":        before.Name != after.Name,
		"description": before.Description != after.Description,
		"look":        before.Category != after.Category || before.Color != after.Color || before.Icon != after.Icon,
		"ports":       !same(before.Inputs, after.Inputs) || !same(before.Outputs, after.Outputs),
		"env":         !same(before.Env, after.Env),
	})
	return orNil(out)
}

func orNil(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	return m
}

func sameConfig(a, b engine.FlowConfig) bool {
	if !maps.Equal(a.Environment, b.Environment) {
		return false
	}
	a.Environment, b.Environment = nil, nil
	return reflect.DeepEqual(a, b)
}

// same is DeepEqual, except that empty and missing are the same.
func same[T any](a, b []T) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

func settings(out map[string]any, changed map[string]bool) {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(changed)) {
		if changed[name] {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		out["settings"] = names
	}
}

func canvas(before, after map[string]*engine.Node, wiresBefore, wiresAfter []engine.NodeConnection, groupsBefore, groupsAfter map[string]*engine.Group) map[string]any {
	var added, removed, changed []NodeRef
	moved := 0
	for id, n := range after {
		old, ok := before[id]
		if !ok {
			added = append(added, ref(n, nil))
			continue
		}
		if fields := nodeFields(old, n); len(fields) > 0 {
			changed = append(changed, ref(n, fields))
		}
		if old.X != n.X || old.Y != n.Y {
			moved++
		}
	}
	for id, n := range before {
		if _, ok := after[id]; !ok {
			removed = append(removed, ref(n, nil))
		}
	}
	out := map[string]any{}
	more := 0
	for name, list := range map[string][]NodeRef{"added": added, "removed": removed, "changed": changed} {
		if len(list) == 0 {
			continue
		}
		slices.SortFunc(list, func(a, b NodeRef) int { return cmp.Compare(a.ID, b.ID) })
		if len(list) > maxListed {
			more += len(list) - maxListed
			list = list[:maxListed]
		}
		out[name] = list
	}
	if more > 0 {
		out["more"] = more
	}
	if moved > 0 {
		out["moved"] = moved
	}
	if n := wireChanges(wiresBefore, wiresAfter); n > 0 {
		out["wires"] = n
	}
	if len(groupsBefore)+len(groupsAfter) > 0 && !reflect.DeepEqual(groupsBefore, groupsAfter) {
		out["groups"] = true
	}
	return out
}

func ref(n *engine.Node, fields []string) NodeRef {
	return NodeRef{ID: n.ID, Type: n.Type, Name: n.Name, Fields: fields}
}

func nodeFields(a, b *engine.Node) []string {
	var out []string
	for name, differs := range map[string]bool{
		"type": a.Type != b.Type, "name": a.Name != b.Name, "description": a.Description != b.Description,
		"disabled": a.Disabled != b.Disabled, "processing": a.Processing != b.Processing,
	} {
		if differs {
			out = append(out, name)
		}
	}
	for key, v := range b.Config {
		if old, ok := a.Config[key]; !ok || v != any(registry.SecretPlaceholder) && !reflect.DeepEqual(old, v) {
			out = append(out, "config."+key)
		}
	}
	for key := range a.Config {
		if _, ok := b.Config[key]; !ok {
			out = append(out, "config."+key)
		}
	}
	slices.Sort(out)
	return out
}

// wireChanges counts wires that are new or gone.
func wireChanges(before, after []engine.NodeConnection) int {
	key := func(c engine.NodeConnection) [4]string {
		return [4]string{c.SourceNode, c.SourcePort, c.TargetNode, c.TargetPort}
	}
	count := map[[4]string]int{}
	for _, c := range before {
		count[key(c)]--
	}
	for _, c := range after {
		count[key(c)]++
	}
	n := 0
	for _, d := range count {
		n += max(d, -d)
	}
	return n
}
