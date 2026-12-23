package nodered

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// What the Node-RED-compatible admin API (cmd/go-red, GET and POST /flows)
// needs on top of Import and Export: the whole configuration as one
// flows.json, credentials shown as Node-RED's has_<field> markers, a
// revision, and IDs that survive a round trip.

// ExportAll renders every flow and subflow as one Node-RED flows.json, as
// GET /flows returns it: each subflow once (definition, groups, nodes),
// then each flow's tab, groups and nodes, in the given order. A config
// node used by several flows (Go-RED keeps a copy in each) appears once.
// A flow for which stopped returns true is a disabled tab.
func ExportAll(flows []*engine.Flow, subflows []*engine.Subflow, shared []*engine.Node, stopped func(flowID string) bool) []Raw {
	outputs := map[string]int{}
	for _, sf := range subflows {
		outputs[engine.SubflowTypePrefix+sf.ID] = len(sf.Outputs)
	}
	var out []Raw
	seen := map[string]Raw{}
	add := func(raws ...Raw) {
		for _, raw := range raws {
			id := str(raw["id"])
			if first := seen[id]; first != nil {
				if _, hasWires := raw["wires"]; !hasWires {
					// Several tabs have it: in Node-RED only a config node of
					// no tab is there for all of them.
					delete(first, "z")
				}
				continue
			}
			seen[id] = raw
			out = append(out, raw)
		}
	}
	global := map[string]*engine.Node{}
	for _, n := range shared {
		global[n.ID] = n
	}
	add(exportNodes("", global, nil, nil, nil)...)
	for _, sf := range subflows {
		add(exportSubflow(sf))
		add(exportGroups(sf.ID, sf.Groups)...)
		add(exportNodes(sf.ID, sf.Nodes, sf.Connections, sf.Groups, outputs)...)
	}
	for _, flow := range flows {
		add(Raw{
			"id":       flow.ID,
			"type":     "tab",
			"label":    flow.Name,
			"disabled": stopped != nil && stopped(flow.ID),
			"info":     flow.Description,
		})
		add(exportGroups(flow.ID, flow.Groups)...)
		add(exportNodes(flow.ID, flow.Nodes, flow.Connections, flow.Groups, outputs)...)
	}
	if out == nil {
		out = []Raw{}
	}
	return out
}

// MarkCredentials adds Node-RED's credential markers to an export: for each
// node whose secret properties (Go-RED names, from set: node ID → fields)
// hold a value, credentials.has_<Node-RED name> is true, as Node-RED's GET
// /flows shows a stored password without its value.
func MarkCredentials(raws []Raw, set map[string][]string) {
	for _, raw := range raws {
		fields := set[str(raw["id"])]
		if len(fields) == 0 {
			continue
		}
		names := map[string]string{}
		for nr, goRED := range credentialFields[str(raw["type"])] {
			names[goRED] = nr
		}
		creds, _ := raw["credentials"].(map[string]interface{})
		for _, field := range fields {
			name, ok := names[field]
			if !ok {
				name = field
			}
			if creds == nil {
				creds = map[string]interface{}{}
			}
			creds["has_"+name] = true
		}
		if creds != nil {
			raw["credentials"] = creds
		}
	}
}

// Revision is the "rev" of a flows.json: a hash of its content, so a
// client that read it can tell whether it changed since.
func Revision(raws []Raw) string {
	data, _ := json.Marshal(raws)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

var notIDChars = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// AdminID maps a Node-RED tab or subflow ID to a Go-RED flow or subflow
// ID. IDs Node-RED makes today (16 hex digits) and Go-RED's own pass
// unchanged; older ones ("1a2b3c4d.5e6f7") have their dots replaced, the
// same way every time, so a flows.json posted twice updates the same flows.
func AdminID(id string) string {
	if id == "" {
		return id
	}
	out := notIDChars.ReplaceAllString(id, "-")
	if !isAlnum(out[0]) {
		out = "x" + out
	}
	if len(out) > 128 {
		out = out[:128]
	}
	return out
}

func isAlnum(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// RenameIDs gives the flows and subflows of a result the IDs rename maps
// their current ones to, and updates what refers to them: subflow instance
// types and links across flows.
func (r *ImportResult) RenameIDs(rename map[string]string) {
	if r.Stopped != nil {
		stopped := map[string]bool{}
		for id, v := range r.Stopped {
			if next, ok := rename[id]; ok {
				id = next
			}
			stopped[id] = v
		}
		r.Stopped = stopped
	}
	retype := func(nodes map[string]*engine.Node) {
		for _, n := range nodes {
			if id, ok := engine.SubflowID(n.Type); ok {
				if next, ok := rename[id]; ok {
					n.Type = engine.SubflowTypePrefix + next
				}
			}
		}
		RenameLinkFlows(nodes, rename)
	}
	for _, f := range r.Flows {
		if next, ok := rename[f.ID]; ok {
			f.ID = next
		}
		retype(f.Nodes)
	}
	for _, sf := range r.Subflows {
		if next, ok := rename[sf.ID]; ok {
			sf.ID = next
		}
		retype(sf.Nodes)
	}
}

// isCredentialMarker reports whether a credentials key is one of Node-RED's
// has_<field> markers, which say a value is stored without giving it.
func isCredentialMarker(key string) bool { return strings.HasPrefix(key, "has_") }
