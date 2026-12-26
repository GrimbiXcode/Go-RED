package engine

import (
	"fmt"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Secrets (credential properties, registry.NodeMetadata.SecretFields) stay
// in the engine's definitions, because deploy needs them, but never leave
// it in the clear:
//
//   - GetFlow and GetAllFlows return every set secret as
//     registry.SecretPlaceholder;
//   - UpdateFlow puts the stored value back wherever the mutation left the
//     placeholder (the editor sends back what it read), so only a real new
//     value or an empty one changes a secret;
//   - AddFlow and Deploy drop placeholders they receive (an import of a
//     masked flow has no value to keep);
//   - ExportFlow leaves secrets out entirely.
//
// Subflow definitions get the same treatment (subflows.go): GetSubflow and
// GetAllSubflows mask, UpdateSubflow restores placeholders, CreateSubflow
// drops them and SubflowsUsedBy (exports) strips secrets.
//
// A reference to a secret of the server, ${secret:name}, or to a parameter,
// ${NAME} (registry.IsReference), is none itself: it is shown, exported and kept
// in the flow, and becomes the value when a node starts (nodeConfig).
//
// Persisting them encrypted is the flow store's job (internal/state).

// secretFields returns the secret properties of a node type.
func (e *FlowEngine) secretFields(nodeType string) []string {
	if e.registry == nil {
		return nil
	}
	return e.registry.SecretFields(nodeType)
}

// secretsOf collects the secret values of def per node ID.
func (e *FlowEngine) secretsOf(def *Flow) map[string]map[string]any { return e.nodeSecrets(def.Nodes) }

// nodeSecrets collects the secret values of nodes per node ID.
func (e *FlowEngine) nodeSecrets(nodes map[string]*Node) map[string]map[string]any {
	out := map[string]map[string]any{}
	for id, n := range nodes {
		for _, field := range e.secretFields(n.Type) {
			if v, ok := n.Config[field]; ok {
				if out[id] == nil {
					out[id] = map[string]any{}
				}
				out[id][field] = v
			}
		}
	}
	return out
}

// withSecrets returns config with the secrets of the server that credential
// properties refer to. config itself does not change.
func (e *FlowEngine) withSecrets(nodeType string, config map[string]any) (map[string]any, error) {
	out, copied := config, false
	for _, field := range e.secretFields(nodeType) {
		name, ok := registry.SecretRef(config[field])
		if !ok {
			continue
		}
		value, err := hostguard.Secret(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if !copied {
			out, copied = maps.Clone(config), true
		}
		out[field] = value
	}
	return out, nil
}

// isHidden reports whether a value of a credential property is a secret,
// not empty and not a reference to one.
func isHidden(v any) bool {
	return isSet(v) && !registry.IsReference(v)
}

// isSet reports whether a secret value counts as present.
func isSet(v any) bool {
	return v != nil && fmt.Sprint(v) != ""
}

// maskSecrets replaces every set secret of f (a clone) with the
// placeholder.
func (e *FlowEngine) maskSecrets(f *Flow) { e.maskNodes(f.Nodes) }

// maskNodes replaces every set secret of nodes (copies) with the placeholder.
func (e *FlowEngine) maskNodes(nodes map[string]*Node) {
	for _, n := range nodes {
		for _, field := range e.secretFields(n.Type) {
			if isHidden(n.Config[field]) {
				n.Config[field] = registry.SecretPlaceholder
			}
		}
	}
}

// restoreSecrets puts the values of old back where def holds the
// placeholder; a placeholder without a previous value is dropped.
func (e *FlowEngine) restoreSecrets(def *Flow, old map[string]map[string]any) {
	e.restoreNodes(def.Nodes, old)
}

// restoreNodes is restoreSecrets on a node map.
func (e *FlowEngine) restoreNodes(nodes map[string]*Node, old map[string]map[string]any) {
	for id, n := range nodes {
		for _, field := range e.secretFields(n.Type) {
			if n.Config[field] != registry.SecretPlaceholder {
				continue
			}
			if v, ok := old[id][field]; ok {
				n.Config[field] = v
			} else {
				delete(n.Config, field)
			}
		}
	}
}

// CarrySecrets replaces the placeholders in nodes, meant for the flow or
// subflow with the given ID, by the value the same node (ID and type) has
// elsewhere, unless it has one there: a config node may move between a flow
// and the shared ones.
func (e *FlowEngine) CarrySecrets(containerID string, nodes map[string]*Node) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	here := map[string]*Node{}
	if def, ok := e.flows[containerID]; ok {
		here = def.Nodes
	} else if sf, ok := e.subflows[containerID]; ok {
		here = sf.Nodes
	}
	for id, n := range nodes {
		for _, field := range e.secretFields(n.Type) {
			if n.Config[field] != registry.SecretPlaceholder || here[id] != nil && here[id].Type == n.Type {
				continue
			}
			find := func(all map[string]*Node) bool {
				other := all[id]
				if other == nil || other.Type != n.Type || !isSet(other.Config[field]) {
					return false
				}
				n.Config[field] = other.Config[field]
				return true
			}
			if find(e.flows[SharedFlowID].Nodes) {
				continue
			}
			for _, flowID := range slices.Sorted(maps.Keys(e.flows)) {
				if find(e.flows[flowID].Nodes) {
					break
				}
			}
		}
	}
}

// stripSecrets removes the secret properties of f (a clone).
func (e *FlowEngine) stripSecrets(f *Flow) { e.stripNodes(f.Nodes) }

// stripNodes removes the secret properties of nodes (copies).
func (e *FlowEngine) stripNodes(nodes map[string]*Node) {
	for _, n := range nodes {
		for _, field := range e.secretFields(n.Type) {
			if !registry.IsReference(n.Config[field]) {
				delete(n.Config, field)
			}
		}
	}
}

// maskedClone is what the engine hands out for a definition.
func (e *FlowEngine) maskedClone(def *Flow) *Flow {
	c := def.Clone()
	e.maskSecrets(c)
	return c
}

// ExportFlow returns a copy of a known flow's definition without any
// secret, for exports (Go-RED and Node-RED alike carry no credentials).
func (e *FlowEngine) ExportFlow(flowID string) (*Flow, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	def, ok := e.flows[flowID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	c := def.Clone()
	e.stripSecrets(c)
	return c, nil
}
