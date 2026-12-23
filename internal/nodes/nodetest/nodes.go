package nodetest

import "github.com/GrimbiXcode/Go-RED/internal/registry"

// Nodes returns a runtime in which a node finds these others by their ID.
func Nodes(nodes map[string]registry.Node) *registry.NodeRuntime {
	return registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f", NodeID: "n",
		GetNode: func(id string) (registry.Node, bool) { n, ok := nodes[id]; return n, ok }})
}
