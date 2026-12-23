// Package join provides the Join node implementation.
//
// Join is Split's counterpart: it accumulates messages sharing the same
// msg.parts.id (see internal/nodes/split's package doc for that
// convention) until parts.count of them have arrived, then emits one
// combined message and forgets the group. The parts are read from, and the
// result is written to, the msg property named in parts.property
// (msg.payload when it is absent). Messages are held in memory
// per group id; there is no timeout to flush an incomplete group (a
// documented scope cut - see docs/NODE_PALETTE_PLAN.md, Phase 4), so a
// group whose parts never all arrive stays buffered for the life of the
// flow - and no longer: Close (registry.Closeable, called on undeploy)
// drops whatever is still buffered.
//
// In reduce mode (Node-RED's "reduce sequence") a complete group is folded
// into one value instead: a JSONata expression runs once per message, in
// index order (or reversed), with $A the accumulated value (starting from
// a typed initial value), $I the message's index and $N the group size; an
// optional fix-up expression then rewrites $A. The result is the payload
// of the completing message.
package join

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type group struct {
	msgs      map[int]registry.Msg // reduce mode: every message of the group
	partType  string
	count     int
	separator string
	property  typedvalue.PropertyRef
	values    map[int]interface{}
	keys      map[int]string
}

// Mode values.
const (
	ModeAuto   = "auto"
	ModeReduce = "reduce"
)

// Node holds Join's configuration and in-progress groups.
type Node struct {
	Mode        string
	ReduceExp   typedvalue.Value // a jsonata value
	ReduceInit  typedvalue.Value
	ReduceRight bool
	ReduceFixup typedvalue.Value // a jsonata value; empty Value means none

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
	property := typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}
	if p, _ := info["property"].(string); p != "" {
		property.Path = p
	}
	value, _ := property.Get(typedvalue.PropertyResolver{Message: input})

	n.mu.Lock()
	if n.groups == nil {
		n.groups = make(map[string]*group)
	}
	g := n.groups[id]
	if g == nil {
		g = &group{partType: partType, count: count, property: property, values: make(map[int]interface{}), keys: make(map[int]string)}
		n.groups[id] = g
	}
	if n.Mode == ModeReduce {
		if g.msgs == nil {
			g.msgs = make(map[int]registry.Msg)
		}
		g.msgs[index] = input
	}
	g.values[index] = value
	if partType == "object" {
		key, _ := info["key"].(string)
		g.keys[index] = key
	}
	if ch, ok := info["ch"].(string); ok {
		g.separator = ch
	}

	var result registry.Msg
	var err error
	var done *group
	if g.count > 0 && len(g.values) >= g.count {
		if n.Mode == ModeReduce {
			done = g
		} else {
			result, err = assemble(g, input)
		}
		delete(n.groups, id)
	}
	n.mu.Unlock()

	if done != nil {
		result, err = n.reduce(ctx, done, input)
	}
	if err != nil {
		return err
	}

	if result != nil {
		out.Send(0, result)
	}
	return nil
}

// assemble turns the completing message (owned by Receive) into the combined
// message.
func assemble(g *group, out registry.Msg) (registry.Msg, error) {
	delete(out, "parts")
	var joined interface{}

	switch g.partType {
	case "string":
		pieces := make([]string, g.count)
		for i := 0; i < g.count; i++ {
			pieces[i] = fmt.Sprintf("%v", g.values[i])
		}
		joined = strings.Join(pieces, g.separator)
	case "object":
		obj := make(map[string]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			obj[g.keys[i]] = g.values[i]
		}
		joined = obj
		delete(out, "topic")
	default: // "array" and anything else defaults to array reassembly
		arr := make([]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			arr[i] = g.values[i]
		}
		joined = arr
	}
	if err := g.property.Set(typedvalue.PropertyResolver{Message: out}, joined); err != nil {
		return nil, fmt.Errorf("join: %w", err)
	}
	return out, nil
}

// payload is where the result goes.
var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// reduce folds a complete group with ReduceExp and returns the completing
// message carrying the result as its payload.
func (n *Node) reduce(ctx context.Context, g *group, last registry.Msg) (registry.Msg, error) {
	r := base.Resolver(ctx, g.msgs[0])
	acc, err := n.ReduceInit.Resolve(r)
	if err != nil {
		return nil, fmt.Errorf("join: initial value: %w", err)
	}
	for k := 0; k < g.count; k++ {
		i := k
		if n.ReduceRight {
			i = g.count - 1 - k
		}
		r := base.Resolver(ctx, g.msgs[i])
		v, ok, err := n.ReduceExp.Evaluate(r, map[string]any{"A": acc, "I": i, "N": g.count})
		if err != nil {
			return nil, fmt.Errorf("join: reduce expression (message %d): %w", i, err)
		}
		if !ok {
			v = nil
		}
		acc = v
	}
	if n.ReduceFixup.Value != "" {
		r := base.Resolver(ctx, last)
		v, ok, err := n.ReduceFixup.Evaluate(r, map[string]any{"A": acc, "N": g.count})
		if err != nil {
			return nil, fmt.Errorf("join: fix-up expression: %w", err)
		}
		if !ok {
			v = nil
		}
		acc = v
	}
	delete(last, "parts")
	if err := payload.Set(typedvalue.PropertyResolver{Message: last}, acc); err != nil {
		return nil, fmt.Errorf("join: %w", err)
	}
	return last, nil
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

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Mode = c.String("mode", ModeAuto)
	n.ReduceExp = typedvalue.Value{Type: typedvalue.TypeJSONata, Value: c.String("reduceExp", "")}
	n.ReduceInit = base.ParseValue(config["reduceInit"])
	if n.ReduceInit.Type == "" {
		n.ReduceInit = typedvalue.Value{Type: typedvalue.TypeNumber, Value: "0"}
	}
	n.ReduceRight = c.Bool("reduceRight", false)
	n.ReduceFixup = typedvalue.Value{Type: typedvalue.TypeJSONata, Value: c.String("reduceFixup", "")}
	return n.Validate()
}

// Validate checks the reduce expressions and initial value.
func (n *Node) Validate() error {
	switch n.Mode {
	case ModeAuto, "":
		return nil
	case ModeReduce:
	default:
		return fmt.Errorf("join: unknown mode %q", n.Mode)
	}
	if n.ReduceExp.Value == "" {
		return fmt.Errorf("join: reduce mode needs a reduce expression")
	}
	if err := n.ReduceExp.Validate(); err != nil {
		return fmt.Errorf("join: reduce expression: %w", err)
	}
	if n.ReduceInit.Type == typedvalue.TypeMsg {
		return fmt.Errorf("join: the initial value cannot read the message")
	}
	if err := n.ReduceInit.Validate(); err != nil {
		return fmt.Errorf("join: initial value: %w", err)
	}
	if n.ReduceFixup.Value != "" {
		if err := n.ReduceFixup.Validate(); err != nil {
			return fmt.Errorf("join: fix-up expression: %w", err)
		}
	}
	return nil
}

var reduceOnly = &registry.Condition{Property: "mode", Values: []string{ModeReduce}}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("join", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "join",
		Type:        "join",
		Name:        "Join",
		Description: "Joins the messages of a Split node again",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "One message per part", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The reassembled message, once every part has arrived", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:    "string",
					Default: ModeAuto,
					Enum:    []string{ModeAuto, ModeReduce},
					Options: []registry.Option{{Value: ModeAuto, Label: "Automatic"}, {Value: ModeReduce, Label: "Reduce sequence"}},
					Label:   "Mode",
					Order:   1,
					Widget:  registry.WidgetSelect,
				},
				"reduceExp": {
					Type:        "string",
					Placeholder: "$A + payload",
					Label:       "Expression",
					Order:       2,
					Widget:      registry.WidgetText,
					VisibleWhen: reduceOnly,
					Description: "$A accumulated, $I index, $N count",
				},
				"reduceInit": {
					Type:    "object",
					Default: map[string]interface{}{"type": "num", "value": "0"},
					Label:   "Initial value of $A",
					Order:   3,
					Widget:  registry.WidgetTypedInput,
					TypedInput: &registry.TypedInputOptions{Types: []string{
						registry.TypedNumber, registry.TypedString, registry.TypedBool, registry.TypedJSON, registry.TypedBin,
						registry.TypedDate, registry.TypedJSONata, registry.TypedEnv, registry.TypedFlow, registry.TypedGlobal,
					}, Default: "num"},
					VisibleWhen: reduceOnly,
				},
				"reduceRight": {
					Type:        "boolean",
					Default:     false,
					Label:       "In reverse order",
					Order:       4,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: reduceOnly,
				},
				"reduceFixup": {
					Type:        "string",
					Placeholder: "$A / $N",
					Label:       "Final expression",
					Order:       5,
					Widget:      registry.WidgetText,
					VisibleWhen: reduceOnly,
					Description: "$A result, $N count",
				},
			},
		},
		Help: "**Joins a sequence of messages** produced by a `split` node back into one message, using the `msg.parts` information the split node adds. The result goes where the parts were (`msg.parts.property`, `msg.payload` by default). *Reduce sequence* folds the messages with a JSONata expression instead, e.g. `$A + payload` from 0 sums them and the fix-up `$A / $N` turns the sum into the average.\n\nIn the expressions `$A` is the value so far, `$I` the index and `$N` the number of messages.",
		Icon: "merge",
		Tags: []string{"flow-control", "join", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
