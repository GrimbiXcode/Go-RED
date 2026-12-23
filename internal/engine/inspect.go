package engine

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ConfigCategory is the category of config nodes: nodes without wires that
// other nodes refer to by ID.
const ConfigCategory = "config"

// Container says where a node lives: a flow, a subflow definition, or among
// the shared config nodes (ID is SharedFlowID then).
type Container struct {
	Subflow  bool
	ID, Name string
}

// Shared reports whether c holds the shared config nodes.
func (c Container) Shared() bool { return !c.Subflow && c.ID == SharedFlowID }

// NodeHit is one result of SearchNodes. Node is a copy with secrets
// masked; Property and Value show the config value that matched, when
// nothing more prominent did.
type NodeHit struct {
	Container       Container
	Node            *Node
	Property, Value string
}

// ConfigNodeInfo is a config node and the IDs of the nodes that refer to it:
// in the same flow or subflow, for a shared one anywhere.
type ConfigNodeInfo struct {
	Container Container
	Node      *Node
	UsedBy    []string
	// UsedIn says for a shared node how many of them are where.
	UsedIn []ContainerUse
	// Changed is set for a shared node whose changes do not run yet.
	Changed bool
	// Status is what the running node shows, nil if it shows nothing. A node
	// in a subflow has none: every instance runs its own.
	Status *NodeStatus
}

// ContainerUse counts the nodes of a container that use a config node.
type ContainerUse struct {
	Container Container
	Nodes     int
}

// eachContainerLocked calls fn for every flow and subflow, sorted by name
// (flows first), with copies of its nodes, secrets masked. It stops when fn
// returns false. Must be called with e.mu held.
func (e *FlowEngine) eachContainerLocked(fn func(Container, []*Node) bool) {
	type entry struct {
		c     Container
		nodes map[string]*Node
	}
	var all []entry
	for _, f := range e.flows {
		all = append(all, entry{Container{ID: f.ID, Name: f.Name}, f.Nodes})
	}
	for _, sf := range e.subflows {
		all = append(all, entry{Container{Subflow: true, ID: sf.ID, Name: sf.Name}, sf.Nodes})
	}
	slices.SortFunc(all, func(a, b entry) int {
		if a.c.Subflow != b.c.Subflow {
			if a.c.Subflow {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.c.Name, b.c.Name), cmp.Compare(a.c.ID, b.c.ID))
	})
	for _, en := range all {
		clone := (&Flow{Nodes: en.nodes}).Clone()
		e.maskNodes(clone.Nodes)
		nodes := make([]*Node, 0, len(clone.Nodes))
		for _, n := range clone.Nodes {
			nodes = append(nodes, n)
		}
		slices.SortFunc(nodes, func(a, b *Node) int {
			return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
		})
		if !fn(en.c, nodes) {
			return
		}
	}
}

// searchTerm is one word of a query; a zero kind matches any text.
type searchTerm struct{ kind, text string }

// parseQuery splits a query into words, all of which a node must match. "type:mqtt" looks at the type only, "uses:<id>" finds the nodes
// that refer to a node, "is:disabled" the disabled ones.
func parseQuery(query string) []searchTerm {
	var terms []searchTerm
	for _, word := range strings.Fields(query) {
		kind, text, ok := strings.Cut(word, ":")
		switch kind = strings.ToLower(kind); {
		case ok && text != "" && kind == "uses": // IDs keep their case
			terms = append(terms, searchTerm{kind, text})
		case ok && text != "" && (kind == "type" || kind == "is"):
			terms = append(terms, searchTerm{kind, strings.ToLower(text)})
		default:
			terms = append(terms, searchTerm{text: strings.ToLower(word)})
		}
	}
	return terms
}

// SearchNodes finds nodes in every flow and subflow by ID, name, type,
// description and config values, ignoring case (parseQuery has the query
// language). It returns at most limit hits and whether there are more.
// Secrets are never searched, or a search could guess them.
func (e *FlowEngine) SearchNodes(query string, limit int) (hits []NodeHit, more bool) {
	terms := parseQuery(query)
	if len(terms) == 0 {
		return nil, false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	e.eachContainerLocked(func(c Container, nodes []*Node) bool {
		for _, n := range nodes {
			hit := NodeHit{Container: c, Node: n}
			if !matchNode(terms, n, &hit) {
				continue
			}
			if len(hits) == limit {
				more = true
				return false
			}
			hits = append(hits, hit)
		}
		return true
	})
	return hits, more
}

func matchNode(terms []searchTerm, n *Node, hit *NodeHit) bool {
	for _, term := range terms {
		switch term.kind {
		case "type":
			if !strings.Contains(strings.ToLower(n.Type), term.text) {
				return false
			}
		case "uses":
			if !refersTo(n.Config, map[string]bool{term.text: true}) {
				return false
			}
		case "is":
			if term.text != "disabled" || !n.Disabled {
				return false
			}
		default:
			if contains(term.text, n.ID, n.Name, n.Type, n.Description) {
				continue
			}
			property, value, ok := findInConfig(n.Config, term.text)
			if !ok {
				return false
			}
			if hit.Property == "" {
				hit.Property, hit.Value = property, value
			}
		}
	}
	return true
}

func contains(text string, values ...string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), text) })
}

// findInConfig returns the first top-level property (in name order) with a
// value that contains text, and the excerpt around it.
func findInConfig(config map[string]any, text string) (property, value string, ok bool) {
	keys := make([]string, 0, len(config))
	for k := range config {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if s, found := findText(config[k], text); found {
			return k, excerpt(s, text), true
		}
	}
	return "", "", false
}

// findText finds a scalar that contains text in a JSON value.
func findText(v any, text string) (string, bool) {
	switch v := v.(type) {
	case nil, bool:
		return "", false
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if s, ok := findText(v[k], text); ok {
				return s, true
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := findText(item, text); ok {
				return s, true
			}
		}
	default:
		s := fmt.Sprint(v)
		if s != registry.SecretPlaceholder && strings.Contains(strings.ToLower(s), text) {
			return s, true
		}
	}
	return "", false
}

// excerpt cuts s to the line that contains text, and that to 120 characters
// around it.
func excerpt(s, text string) string {
	const width = 120
	for _, line := range strings.Split(s, "\n") {
		lower := []rune(strings.ToLower(line))
		at := strings.Index(string(lower), text)
		if at < 0 {
			continue
		}
		runes := []rune(line)
		if len(runes) <= width || len(runes) != len(lower) {
			return string(runes[:min(len(runes), width)])
		}
		start := max(0, len([]rune(string(lower)[:at]))-width/3)
		end := min(len(runes), start+width)
		out := strings.TrimSpace(string(runes[start:end]))
		if start > 0 {
			out = "…" + out
		}
		if end < len(runes) {
			out += "…"
		}
		return out
	}
	return ""
}

// ConfigNodes lists the config nodes of every flow and subflow with the
// nodes that use them.
func (e *FlowEngine) ConfigNodes() []ConfigNodeInfo {
	out := e.configNodes()
	statuses := map[string]map[string]NodeStatus{}
	for i := range out {
		flow := out[i].Container.ID
		if statuses[flow] == nil {
			statuses[flow] = e.GetNodeStatuses(flow)
		}
		if status, ok := statuses[flow][out[i].Node.ID]; ok {
			out[i].Status = &status
		}
	}
	return out
}

func (e *FlowEngine) configNodes() []ConfigNodeInfo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []ConfigNodeInfo
	changed := e.changedSharedLocked()
	e.eachContainerLocked(func(c Container, nodes []*Node) bool {
		if c.Shared() {
			for _, n := range nodes {
				info := ConfigNodeInfo{Container: c, Node: n, Changed: changed[n.ID]}
				for _, use := range e.sharedUsesLocked(n.ID) {
					info.UsedBy = append(info.UsedBy, use.ids...)
					info.UsedIn = append(info.UsedIn, ContainerUse{use.Container, len(use.ids)})
				}
				out = append(out, info)
			}
			return true
		}
		for _, n := range nodes {
			if meta, err := e.registry.GetMetadata(n.Type); err != nil || meta.Category != ConfigCategory {
				continue
			}
			info := ConfigNodeInfo{Container: c, Node: n}
			for _, other := range nodes {
				if other.ID != n.ID && refersTo(other.Config, map[string]bool{n.ID: true}) {
					info.UsedBy = append(info.UsedBy, other.ID)
				}
			}
			out = append(out, info)
		}
		return true
	})
	return out
}

// NodeIn is a node, with secrets masked, and where it is.
type NodeIn struct {
	Container Container
	Node      *Node
}

// NodesOfType lists the nodes of these types in all flows and subflows.
func (e *FlowEngine) NodesOfType(types ...string) []NodeIn {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []NodeIn
	e.eachContainerLocked(func(c Container, nodes []*Node) bool {
		for _, n := range nodes {
			if slices.Contains(types, n.Type) {
				out = append(out, NodeIn{Container: c, Node: n})
			}
		}
		return true
	})
	return out
}

// DeployedFlow is what a running flow was deployed with.
type DeployedFlow struct {
	// Flow is the deployed definition, secrets masked.
	Flow *Flow
	// ChangedSecrets lists per node the secret properties whose value in
	// the draft differs; masked definitions cannot show that.
	ChangedSecrets map[string][]string
	// ChangedSubflows are the subflows the flow uses that were edited since.
	ChangedSubflows []Container
}

// GetDeployed returns the definition a flow runs with, for comparing it
// with the draft; ErrFlowNotDeployed when it does not run.
func (e *FlowEngine) GetDeployed(flowID string) (*DeployedFlow, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	draft, ok := e.flows[flowID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	fr, ok := e.active[flowID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotDeployed, flowID)
	}
	out := &DeployedFlow{Flow: e.maskedClone(fr.def), ChangedSecrets: map[string][]string{}}
	for id, n := range draft.Nodes {
		old, ok := fr.def.Nodes[id]
		if !ok || old.Type != n.Type {
			continue
		}
		for _, field := range e.secretFields(n.Type) {
			a, b := old.Config[field], n.Config[field]
			if (isSet(a) || isSet(b)) && !reflect.DeepEqual(a, b) {
				out.ChangedSecrets[id] = append(out.ChangedSecrets[id], field)
			}
		}
	}
	for id, old := range fr.subflows {
		if now, ok := e.subflows[id]; ok && !now.UpdatedAt.Equal(old.UpdatedAt) {
			out.ChangedSubflows = append(out.ChangedSubflows, Container{Subflow: true, ID: id, Name: now.Name})
		}
	}
	slices.SortFunc(out.ChangedSubflows, func(a, b Container) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// StripSecrets removes the secret properties of nodes in place, for copies
// that leave the flow (the library).
func (e *FlowEngine) StripSecrets(nodes map[string]*Node) { e.stripNodes(nodes) }

// ExportAll returns copies of every flow and subflow without any secret,
// as one consistent state (versions of the project).
func (e *FlowEngine) ExportAll() ([]*Flow, []*Subflow) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	flows := make([]*Flow, 0, len(e.flows))
	for id, def := range e.flows {
		if id == SharedFlowID && len(def.Nodes) == 0 {
			continue
		}
		c := def.Clone()
		e.stripSecrets(c)
		flows = append(flows, c)
	}
	subflows := make([]*Subflow, 0, len(e.subflows))
	for _, sf := range e.subflows {
		c := sf.Clone()
		e.stripNodes(c.Nodes)
		subflows = append(subflows, c)
	}
	return flows, subflows
}

// KeepSecrets prepares nodes without secrets (an exported version) to
// replace old in UpdateFlow or UpdateSubflow: where a node of the same ID
// and type has a secret now, it keeps it.
func (e *FlowEngine) KeepSecrets(old, nodes map[string]*Node) {
	for id, n := range nodes {
		now, ok := old[id]
		if !ok || now.Type != n.Type {
			continue
		}
		for _, field := range e.secretFields(n.Type) {
			if isSet(now.Config[field]) && !isSet(n.Config[field]) {
				if n.Config == nil {
					n.Config = map[string]any{}
				}
				n.Config[field] = registry.SecretPlaceholder
			}
		}
	}
}
