// Package opcuabrowse provides the "opcua browse" node: what an OPC UA
// server has below a node.
package opcuabrowse

import (
	"context"
	"errors"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	maxLevels = 20
	maxNodes  = 10000
)

// Node holds the configuration.
type Node struct {
	endpoint string
	address  opcua.Address
	levels   int
	onlyVars bool
	reporter opcuaendpoint.Reporter
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.endpoint, n.levels, n.onlyVars = c.String("endpoint", ""), c.Int("levels", 1), c.Bool("variables", false)
	n.address = opcua.RootAddress
	if n.endpoint == "" {
		return fmt.Errorf("opcua browse: an OPC UA endpoint is required")
	}
	if n.levels < 1 || n.levels > maxLevels {
		return fmt.Errorf("opcua browse: 1 to %d levels are possible", maxLevels)
	}
	if id := c.String("nodeId", ""); id != "" {
		var err error
		if n.address, err = opcua.ParseAddress(id); err != nil {
			return fmt.Errorf("opcua browse: %w", err)
		}
	}
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	endpoint, rt, err := opcuaendpoint.Find(ctx, n.endpoint)
	if err != nil {
		return fmt.Errorf("opcua browse: %w", err)
	}
	from := n.address
	if id, ok := msg["nodeId"]; ok {
		text, _ := id.(string)
		if from, err = opcua.ParseAddress(text); err != nil {
			return fmt.Errorf("opcua browse: msg.nodeId: %w", err)
		}
	}
	found, err := n.browse(ctx, endpoint.Client(), from)
	n.reporter.Report(rt, fmt.Sprintf("%d nodes", len(found)), err)
	if err != nil {
		return fmt.Errorf("opcua browse: %w", err)
	}
	msg["payload"] = found
	out.Send(0, msg)
	return nil
}

// browse goes down level by level, so that the nearest nodes come first. A
// node that can be reached in several ways comes once.
func (n *Node) browse(ctx context.Context, client *opcua.Client, from opcua.Address) ([]any, error) {
	type place struct {
		address opcua.Address
		path    string
	}
	found := []any{}
	seen := map[opcua.Address]bool{from: true}
	level := []place{{address: from}}
	for range n.levels {
		var next []place
		for _, parent := range level {
			children, more, err := client.Browse(ctx, parent.address)
			var status opcua.Status
			switch {
			case errors.As(err, &status) && parent.address != from:
				continue // a part this login may not see
			case err != nil:
				return nil, err
			case more:
				return nil, fmt.Errorf("%s has too many nodes below it", parent.address)
			}
			for _, c := range children {
				if seen[c.Address] {
					continue
				}
				seen[c.Address] = true
				if len(seen) > maxNodes {
					return nil, fmt.Errorf("there are more than %d nodes; start further down or use fewer levels", maxNodes)
				}
				path := c.Name
				if parent.path != "" {
					path = parent.path + "/" + c.Name
				}
				if c.Class != opcua.ClassMethod {
					next = append(next, place{c.Address, path})
				}
				if n.onlyVars && c.Class != opcua.ClassVariable {
					continue
				}
				item := map[string]any{"nodeId": c.Address.String(), "name": c.Name, "path": path, "class": c.Class}
				if c.Class == opcua.ClassVariable {
					item["type"], item["writable"] = c.Type, c.Writable
				}
				found = append(found, item)
			}
		}
		level = next
	}
	return found, nil
}

func init() {
	from := opcuaendpoint.NodeIDProperty("Start at", opcua.ClassObject, 2)
	from.Placeholder, from.Description = "ns=2;s=Line1", "Empty: at the top (Objects)"
	err := registry.GetGlobalRegistry().RegisterFactory("opcua browse", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua browse",
		Type:        "opcua browse",
		Name:        "OPC UA browse",
		Description: "Lists what an OPC UA server has",
		Category:    "protocol",
		Icon:        "list-tree",
		Tags:        []string{"opc", "opcua", "opc-ua", "plc", "sps", "discover", "industrial"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Browses for every message", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The nodes found"}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"endpoint":  opcuaendpoint.Property(1),
				"nodeId":    from,
				"levels":    {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(maxLevels), Label: "Levels", Order: 3, Widget: registry.WidgetNumber, Description: "How deep to look"},
				"variables": {Type: "boolean", Default: false, Label: "Only variables", Order: 4, Widget: registry.WidgetBoolean},
			},
			Required: []string{"endpoint"},
		},
		Help: "**Lists what an OPC UA server has below a node.** To pick values while you set up nodes, *Find* in the endpoint is easier; this node is for flows that adapt themselves to a machine.\n\n" +
			"`msg.payload` is an array of objects with `nodeId`, `name`, `path` (the names on the way, with `/`), `class` (`object`, `variable` or `method`) and, for variables, `type` and `writable`. `msg.nodeId` replaces the setting. Give the `nodeId` to `opcua read` in `msg.nodeId`.\n\n" +
			"Each node with something below it costs a request, so many levels can take long. More than 10000 nodes are an error.",
	})
	if err != nil {
		panic(err)
	}
}
