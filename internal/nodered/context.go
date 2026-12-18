package nodered

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ContextDir is what a Node-RED localfilesystem context store holds:
//
//	global/global.json      the global context
//	<flowID>/flow.json      a flow's (tab's) context
//	<flowID>/<nodeID>.json  a node's context
//
// Values are decoded from JSON.
type ContextDir struct {
	Global map[string]interface{}
	// Flows holds each flow's own context by flow (tab) ID.
	Flows map[string]map[string]interface{}
	// Nodes holds the node contexts by flow ID, then node ID.
	Nodes map[string]map[string]map[string]interface{}
}

// ReadContextDir reads a Node-RED localfilesystem context directory
// (<userDir>/context, or the store's dir setting).
func ReadContextDir(dir string) (*ContextDir, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("context directory: %w", err)
	}
	out := &ContextDir{Flows: map[string]map[string]interface{}{}, Nodes: map[string]map[string]map[string]interface{}{}}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		scope := e.Name()
		files, err := os.ReadDir(filepath.Join(dir, scope))
		if err != nil {
			return nil, fmt.Errorf("context directory: %w", err)
		}
		for _, f := range files {
			name, ok := strings.CutSuffix(f.Name(), ".json")
			if !ok || !f.Type().IsRegular() {
				continue
			}
			values, err := readContextFile(filepath.Join(dir, scope, f.Name()))
			if err != nil {
				return nil, err
			}
			switch {
			case scope == "global":
				if name == "global" {
					out.Global = values
				}
			case name == "flow":
				out.Flows[scope] = values
			default:
				if out.Nodes[scope] == nil {
					out.Nodes[scope] = map[string]map[string]interface{}{}
				}
				out.Nodes[scope][name] = values
			}
		}
	}
	return out, nil
}

func readContextFile(path string) (map[string]interface{}, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("context file: %w", err)
	}
	var values map[string]interface{}
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("context file %s: %w", path, err)
	}
	return values, nil
}

// FlowIDs lists the flow IDs that have a flow or node context, sorted.
func (c *ContextDir) FlowIDs() []string {
	seen := map[string]bool{}
	for id := range c.Flows {
		seen[id] = true
	}
	for id := range c.Nodes {
		seen[id] = true
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// TabNodes reads a Node-RED flows.json and returns the IDs of the nodes of
// each tab (by "z").
func TabNodes(flowsJSON []byte) (map[string][]string, error) {
	var raws []Raw
	if err := json.Unmarshal(flowsJSON, &raws); err != nil {
		return nil, fmt.Errorf("not a Node-RED export: %w", err)
	}
	out := map[string][]string{}
	for _, raw := range raws {
		if z := str(raw["z"]); z != "" {
			out[z] = append(out[z], str(raw["id"]))
		}
	}
	return out, nil
}
