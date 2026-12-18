// Package join provides the Join node implementation.
//
// Join is Split's counterpart: it accumulates messages sharing the same
// msg.parts.id (see internal/nodes/split's package doc for that
// convention) until parts.count of them have arrived, then emits one
// combined message and forgets the group. Like Node-RED's join in
// automatic mode, each part's value is read from - and the combined value
// written to - the msg property recorded in msg.parts.property (msg.payload
// when it is absent, as in sequences from older flows). Messages are held in memory
// per group id; there is no timeout to flush an incomplete group (a
// documented scope cut - see docs/NODE_PALETTE_PLAN.md, Phase 4), so a
// group whose parts never all arrive stays buffered for the life of the
// flow - and no longer: Close (registry.Closeable, called on undeploy)
// drops whatever is still buffered.
package join

import (
	"fmt"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type group struct {
	partType  string
	count     int
	separator string
	property  string
	values    map[int]interface{}
	keys      map[int]string
}

// Node holds Join's in-progress groups.
type Node struct {
	mu     sync.Mutex
	groups map[string]*group
}

// ExecuteMulti accumulates input into its msg.parts group, sending the
// combined message on "output" once the group is complete, or on no port
// otherwise.
func (n *Node) ExecuteMulti(ctx interface{}, input map[string]interface{}) (map[string]map[string]interface{}, error) {
	info, ok := input["parts"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("join: message has no \"parts\" metadata (msg.parts) - not part of a Split sequence")
	}

	id, _ := info["id"].(string)
	if id == "" {
		return nil, fmt.Errorf("join: parts.id is required")
	}
	index, _ := base.ToInt(info["index"])
	count, _ := base.ToInt(info["count"])
	partType, _ := info["type"].(string)
	property, _ := info["property"].(string)
	if property == "" {
		property = "payload"
	}
	_, propResolver := base.Resolvers(ctx, input)
	value, _ := typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: property}.Get(propResolver)

	n.mu.Lock()
	if n.groups == nil {
		n.groups = make(map[string]*group)
	}
	g := n.groups[id]
	if g == nil {
		g = &group{partType: partType, count: count, property: property, values: make(map[int]interface{}), keys: make(map[int]string)}
		n.groups[id] = g
	}
	g.values[index] = value
	if partType == "object" {
		key, _ := info["key"].(string)
		g.keys[index] = key
	}
	if ch, ok := info["ch"].(string); ok {
		g.separator = ch
	}

	var result map[string]interface{}
	if g.count > 0 && len(g.values) >= g.count {
		result = assemble(g, input)
		delete(n.groups, id)
	}
	n.mu.Unlock()

	if result == nil {
		return map[string]map[string]interface{}{}, nil
	}
	return map[string]map[string]interface{}{"output": result}, nil
}

func assemble(g *group, sample map[string]interface{}) map[string]interface{} {
	out := base.CloneMap(sample)
	delete(out, "parts")

	switch g.partType {
	case "string":
		pieces := make([]string, g.count)
		for i := 0; i < g.count; i++ {
			pieces[i] = fmt.Sprintf("%v", g.values[i])
		}
		base.SetMsgPathCopy(out, g.property, strings.Join(pieces, g.separator))
	case "object":
		obj := make(map[string]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			obj[g.keys[i]] = g.values[i]
		}
		base.SetMsgPathCopy(out, g.property, obj)
		delete(out, "topic")
	default: // "array" and anything else defaults to array reassembly
		arr := make([]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			arr[i] = g.values[i]
		}
		base.SetMsgPathCopy(out, g.property, arr)
	}
	return out
}

// Execute exists only to satisfy registry.NodeExecutor (embedded in
// registry.MultiOutputExecutor) - the engine always calls ExecuteMulti for
// a node implementing it, never this.
func (n *Node) Execute(ctx interface{}, input map[string]interface{}) (map[string]interface{}, error) {
	outputs, err := n.ExecuteMulti(ctx, input)
	if err != nil {
		return nil, err
	}
	return outputs["output"], nil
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

func (n *Node) Validate() error { return nil }

func (n *Node) GetConfig() map[string]interface{} { return map[string]interface{}{} }

func (n *Node) SetConfig(config map[string]interface{}) error { return nil }

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("join", func() registry.NodeExecutor {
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
		Help:         "**Joins a sequence of messages** produced by a `split` node back into one message, using the `msg.parts` information the split node adds. The parts are read from, and the result written to, the property the split node recorded in `msg.parts.property` (`msg.payload` by default).",
		Icon:         "merge",
		Tags:         []string{"flow-control", "join", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
