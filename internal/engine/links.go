package engine

import (
	"fmt"
	"sort"
	"strings"
)

// LinkInType is the node type cross-flow links may target.
const LinkInType = "link in"

// SplitLinkTarget splits a cross-flow link target "flowID:nodeID". A target
// without a flow (a node of the same flow) reports ok == false. Flow IDs
// cannot contain a colon (ValidateFlowID), so the first colon separates.
func SplitLinkTarget(target string) (flowID, nodeID string, ok bool) {
	flowID, nodeID, ok = strings.Cut(target, ":")
	if !ok || flowID == "" || nodeID == "" {
		return "", target, false
	}
	return flowID, nodeID, true
}

// publishRoutesLocked republishes the running flows for link delivery.
// Must be called with e.mu held after every change of e.active. Nodes read
// the table without e.mu, so a node delivering while a deploy holds the
// lock (and waits for that node to finish) cannot deadlock.
func (e *FlowEngine) publishRoutesLocked() {
	routes := make(map[string]*flowRuntime, len(e.active))
	for id, fr := range e.active {
		if fr.started || id == SharedFlowID { // on a reserve the others only wait
			routes[id] = fr
		}
	}
	e.routes.Store(&routes)
}

// route returns the running flow with the given ID, nil if it is not
// running.
func (e *FlowEngine) route(flowID string) *flowRuntime {
	if routes := e.routes.Load(); routes != nil {
		return (*routes)[flowID]
	}
	return nil
}

// deliverLink hands msg from a node in scope sc of fr to target: a node of
// the same scope by ID, or "flowID:nodeID" for a Link In node at the top
// level of a running flow (any flow, the own one included).
func (e *FlowEngine) deliverLink(fr *flowRuntime, sc *scope, target string, msg map[string]any) bool {
	flowID, nodeID, cross := SplitLinkTarget(target)
	if !cross {
		return fr.deliver(sc.prefix+target, msg, false)
	}
	other := fr
	if flowID != fr.id {
		if other = e.route(flowID); other == nil {
			return false
		}
	}
	inst, ok := other.nodes()[nodeID]
	if !ok || inst.sc != other.root || inst.typ != LinkInType {
		return false
	}
	return other.deliver(nodeID, msg, false)
}

// findLink resolves a Link In by ID or name for a node in scope sc of fr:
// first among the nodes of its own scope, then among the top-level Link
// In nodes of every running flow. A name that matches several nodes is an
// error, as in Node-RED.
func (e *FlowEngine) findLink(fr *flowRuntime, sc *scope, nameOrID string) (string, error) {
	if nameOrID == "" {
		return "", fmt.Errorf("link target is empty")
	}
	if flowID, nodeID, cross := SplitLinkTarget(nameOrID); cross {
		other := e.route(flowID)
		if other == nil {
			return "", fmt.Errorf("flow %q is not running", flowID)
		}
		if inst, ok := other.nodes()[nodeID]; ok && inst.sc == other.root && inst.typ == LinkInType {
			return nameOrID, nil
		}
		return "", fmt.Errorf("no link in node %q", nameOrID)
	}
	if inst, ok := fr.nodes()[sc.prefix+nameOrID]; ok && inst.typ == LinkInType {
		return nameOrID, nil
	}
	var local []string
	for _, inst := range fr.nodes() {
		if inst.sc == sc && inst.typ == LinkInType && inst.name == nameOrID {
			local = append(local, inst.local)
		}
	}
	if len(local) == 1 {
		return local[0], nil
	}
	if len(local) > 1 {
		return "", fmt.Errorf("link in name %q is not unique", nameOrID)
	}
	var found []string
	if routes := e.routes.Load(); routes != nil {
		for flowID, other := range *routes {
			for id, inst := range other.nodes() {
				if inst.sc != other.root || inst.typ != LinkInType {
					continue
				}
				if id == nameOrID || inst.name == nameOrID {
					found = append(found, flowID+":"+id)
				}
			}
		}
	}
	sort.Strings(found)
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no link in node %q", nameOrID)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("link in name %q is not unique", nameOrID)
	}
}

// LinkTarget is a Link In node another flow's Link Out or Link Call can
// target.
type LinkTarget struct {
	FlowID, FlowName, NodeID, Name string
}

// LinkTargets lists the top-level Link In nodes of every flow definition
// (deployed or not), for the editor's link pickers, sorted by flow and
// node name.
func (e *FlowEngine) LinkTargets() []LinkTarget {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []LinkTarget
	for _, def := range e.flows {
		for _, node := range def.Nodes {
			if node.Type == LinkInType {
				out = append(out, LinkTarget{FlowID: def.ID, FlowName: def.Name, NodeID: node.ID, Name: node.Name})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FlowName != out[j].FlowName {
			return out[i].FlowName < out[j].FlowName
		}
		if out[i].FlowID != out[j].FlowID {
			return out[i].FlowID < out[j].FlowID
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out
}
