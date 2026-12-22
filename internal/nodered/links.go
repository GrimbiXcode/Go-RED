package nodered

import (
	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// linkSources are the node types whose "links" name Link In nodes.
var linkSources = map[string]bool{"link out": true, "link call": true}

// qualifyLinks rewrites link targets on another tab to Go-RED's
// cross-flow form "flowID:nodeID" (Node-RED node IDs are global, Go-RED's
// are per flow). Targets on the same tab or in the same subflow stay as
// they are; targets missing from the export are kept and reported.
func qualifyLinks(result *ImportResult, w *warnings) {
	owner := map[string]string{}
	for _, flow := range result.Flows {
		for id, node := range flow.Nodes {
			if node.Type == engine.LinkInType {
				owner[id] = flow.ID
			}
		}
	}
	qualify := func(nodes map[string]*engine.Node) {
		for _, node := range nodes {
			if !linkSources[node.Type] {
				continue
			}
			node.Config["links"] = mapLinks(node.Config["links"], func(target string) string {
				if _, local := nodes[target]; local {
					return target
				}
				if flowID, ok := owner[target]; ok {
					return flowID + ":" + target
				}
				w.add("%s %q links to %q, which is not part of the export", node.Type, node.ID, target)
				return target
			})
		}
	}
	for _, flow := range result.Flows {
		qualify(flow.Nodes)
	}
	for _, sf := range result.Subflows {
		qualify(sf.Nodes)
	}
}

// RenameLinkFlows rewrites the flow part of cross-flow link targets in
// nodes after the importer gave the flows new IDs (rename maps old to
// new).
func RenameLinkFlows(nodes map[string]*engine.Node, rename map[string]string) {
	for _, node := range nodes {
		if !linkSources[node.Type] {
			continue
		}
		node.Config["links"] = mapLinks(node.Config["links"], func(target string) string {
			if flowID, nodeID, ok := engine.SplitLinkTarget(target); ok {
				if next, ok := rename[flowID]; ok {
					return next + ":" + nodeID
				}
			}
			return target
		})
	}
}

// mapLinks applies fn to a "links" value: a list (link out) or a single
// string (link call), keeping its shape.
func mapLinks(v interface{}, fn func(string) string) interface{} {
	switch links := v.(type) {
	case string:
		if links == "" {
			return links
		}
		return fn(links)
	case []interface{}:
		out := make([]interface{}, len(links))
		for i, item := range links {
			if s, ok := item.(string); ok {
				out[i] = fn(s)
			} else {
				out[i] = item
			}
		}
		return out
	}
	return v
}

// exportLinks renders link targets for Node-RED: a list of node IDs, the
// flow part of cross-flow targets dropped (Node-RED IDs are global).
func exportLinks(v interface{}) []string {
	var targets []string
	switch links := v.(type) {
	case string:
		if links != "" {
			targets = []string{links}
		}
	case []interface{}:
		targets = stringList(links)
	}
	for i, target := range targets {
		if _, nodeID, ok := engine.SplitLinkTarget(target); ok {
			targets[i] = nodeID
		}
	}
	return targets
}
