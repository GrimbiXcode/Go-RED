// Package join provides the Join node implementation.
//
// Join is Split's counterpart: it accumulates messages sharing the same
// msg.parts.id (see internal/nodes/split's package doc for that
// convention) until parts.count of them have arrived, then emits one
// combined message and forgets the group. Messages are held in memory
// per group id; there is no timeout to flush an incomplete group (a
// documented scope cut - see docs/NODE_PALETTE_PLAN.md, Phase 4), so a
// group whose parts never all arrive stays buffered for the life of the
// flow - and no longer: Close (registry.Closeable, called on undeploy)
// drops whatever is still buffered.
package join

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type group struct {
	partType  string
	count     int
	separator string
	values    map[int]interface{}
	keys      map[int]string
}

// Node holds Join's in-progress groups.
type Node struct {
	mu     sync.Mutex
	groups map[string]*group
}

// Receive accumulates input into its msg.parts group and sends the combined
// message on port 0 once the group is complete; otherwise it sends nothing.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	info, ok := input["parts"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("join: message has no \"parts\" metadata (msg.parts) - not part of a Split sequence")
	}

	id, _ := info["id"].(string)
	if id == "" {
		return fmt.Errorf("join: parts.id is required")
	}
	index, _ := base.ToInt(info["index"])
	count, _ := base.ToInt(info["count"])
	partType, _ := info["type"].(string)

	n.mu.Lock()
	if n.groups == nil {
		n.groups = make(map[string]*group)
	}
	g := n.groups[id]
	if g == nil {
		g = &group{partType: partType, count: count, values: make(map[int]interface{}), keys: make(map[int]string)}
		n.groups[id] = g
	}
	g.values[index] = input["payload"]
	if partType == "object" {
		key, _ := info["key"].(string)
		g.keys[index] = key
	}
	if ch, ok := info["ch"].(string); ok {
		g.separator = ch
	}

	var result registry.Msg
	if g.count > 0 && len(g.values) >= g.count {
		result = assemble(g, input)
		delete(n.groups, id)
	}
	n.mu.Unlock()

	if result != nil {
		out.Send(0, result)
	}
	return nil
}

// assemble turns the completing message (owned by Receive) into the combined
// message.
func assemble(g *group, out registry.Msg) registry.Msg {
	delete(out, "parts")

	switch g.partType {
	case "string":
		pieces := make([]string, g.count)
		for i := 0; i < g.count; i++ {
			pieces[i] = fmt.Sprintf("%v", g.values[i])
		}
		out["payload"] = strings.Join(pieces, g.separator)
	case "object":
		obj := make(map[string]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			obj[g.keys[i]] = g.values[i]
		}
		out["payload"] = obj
		delete(out, "topic")
	default: // "array" and anything else defaults to array reassembly
		arr := make([]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			arr[i] = g.values[i]
		}
		out["payload"] = arr
	}
	return out
}

// Close drops every in-progress group, so a flow that is undeployed with
// incomplete sequences buffered does not keep their parts alive
// (registry.Closeable).
func (n *Node) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.groups = nil
	return nil
}

// SetConfig implements registry.Node; Join has no configuration.
func (n *Node) SetConfig(config map[string]interface{}) error { return nil }

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("join", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "join",
		Type:        "join",
		Name:        "Join",
		Description: "Reassembles messages sharing msg.parts (from a Split node) back into one array, string, or object",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "One message per part", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The reassembled message, once every part has arrived", Required: true},
		},
		ConfigSchema: registry.Schema{},
		Help:         "**Joins a sequence of messages** produced by a `split` node back into one message, using the `msg.parts` information the split node adds.",
		Icon:         "merge",
		Tags:         []string{"flow-control", "join", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
