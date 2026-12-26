// Package rbe provides the RBE ("report by exception") / Filter node
// implementation.
//
// RBE passes a message on depending on how its tested property differs from
// an earlier value, of the same topic if wanted. "rbe" passes any change (deep
// equality); "deadband" only a change of at least Gap; "narrowband" the
// opposite, only a change of at most Gap, which keeps outliers out. The gap is
// a number or a percentage of the earlier value, and Exclusive leaves a change
// by exactly the gap out. The earlier value is the last one that passed, or
// with CompareLast the last one that came. A message with a property "reset"
// forgets it.
//
// Compared to Node-RED, "deadband" here is its "deadbandEq", and "narrowband"
// has no start value.
package rbe

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Mode values.
const (
	ModeChange     = "rbe"
	ModeDeadband   = "deadband"
	ModeNarrowband = "narrowband"
)

// Node holds an RBE node's configuration and per-topic last-value state.
type Node struct {
	// Mode is one of the Mode* values; empty means ModeChange.
	Mode string
	Gap  float64
	// Percent makes Gap a percentage of the earlier value.
	Percent bool
	// Exclusive: a change by exactly the gap counts as smaller with
	// ModeDeadband and as greater with ModeNarrowband.
	Exclusive bool
	// CompareLast compares with the value before, whether it passed or not.
	CompareLast bool
	// SkipFirst holds the first value back, which there is nothing to compare
	// with.
	SkipFirst bool
	// Property is the message property compared across messages, default
	// msg.payload.
	Property typedvalue.PropertyRef
	// SeparateTopics tracks a distinct last value per msg.topic instead of
	// one shared last value for the node.
	SeparateTopics bool

	mu        sync.Mutex
	lastValue map[string]interface{}
}

// Receive implements registry.InputNode: it sends msg on port 0 only if it
// passes the configured filter; otherwise it sends nothing.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	topic := ""
	if n.SeparateTopics {
		if t, ok := msg["topic"].(string); ok {
			topic = t
		}
	}
	if _, reset := msg["reset"]; reset {
		n.reset(topic)
	}

	_, propResolver := base.Resolvers(ctx, msg)
	val, exists := n.Property.Get(propResolver)
	if !exists {
		return nil
	}
	pass, err := n.evaluate(topic, val)
	if err != nil {
		return err
	}
	if pass {
		out.Send(0, msg)
	}
	return nil
}

// reset forgets the value of a topic, or without one every value.
func (n *Node) reset(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if topic == "" {
		n.lastValue = nil
	} else {
		delete(n.lastValue, topic)
	}
}

// evaluate compares val against the earlier value of topic and remembers it if
// the next one is to be compared with it.
func (n *Node) evaluate(topic string, val interface{}) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	prev, hadPrev := n.lastValue[topic]
	pass := !hadPrev && !n.SkipFirst
	switch n.Mode {
	case ModeDeadband, ModeNarrowband:
		num, ok := base.ToFloat(val)
		if !ok || math.IsNaN(num) {
			return false, fmt.Errorf("rbe: %s mode requires a numeric property, got %v", n.Mode, val)
		}
		if hadPrev {
			pass = n.near(num, prev.(float64)) == (n.Mode == ModeNarrowband)
		}
		val = num
	default:
		if hadPrev {
			pass = !reflect.DeepEqual(prev, val)
		}
		if pass || !hadPrev || n.CompareLast {
			val = registry.CloneValue(val) // the message goes on, and others may change it
		}
	}

	if pass || !hadPrev || n.CompareLast {
		if n.lastValue == nil {
			n.lastValue = make(map[string]interface{})
		}
		n.lastValue[topic] = val
	}
	return pass, nil
}

// near reports whether num is within the gap around prev.
func (n *Node) near(num, prev float64) bool {
	gap := n.Gap
	if n.Percent {
		gap = math.Abs(prev) * n.Gap / 100
	}
	change := math.Abs(num - prev)
	if change == gap {
		// What a change by exactly the gap is, Exclusive decides.
		return (n.Mode == ModeNarrowband) != n.Exclusive
	}
	return change < gap
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Mode {
	case "", ModeChange, ModeDeadband, ModeNarrowband:
	default:
		return fmt.Errorf("rbe: unsupported mode %q", n.Mode)
	}
	if n.Gap < 0 || math.IsNaN(n.Gap) || math.IsInf(n.Gap, 0) {
		return fmt.Errorf("rbe: the change must be a number from 0")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Mode = c.String("mode", ModeChange)
	n.Gap = c.Float("gap", 0)
	n.Percent = c.String("gapUnit", "") == "percent"
	n.Exclusive = c.Bool("exclusive", false)
	n.CompareLast = c.String("compareWith", "") == "last"
	n.SkipFirst = c.Bool("skipFirst", false)
	n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	n.SeparateTopics = c.Bool("separateTopics", false)
	return n.Validate()
}

var byGap = &registry.Condition{Property: "mode", Values: []string{ModeDeadband, ModeNarrowband}}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("rbe", func() registry.Node {
		return &Node{
			Mode:     "rbe",
			Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"},
		}
	}, registry.NodeMetadata{
		ID:          "rbe",
		Type:        "rbe",
		Name:        "Filter",
		Description: "Passes a message only when a value changed",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to filter", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Fires only when the message passes the filter", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:       "object",
					Default:    map[string]interface{}{"type": "msg", "path": "payload"},
					Label:      "Property",
					Order:      1,
					Widget:     "typedInput",
					TypedInput: &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
				"mode": {
					Type:    "string",
					Default: ModeChange,
					Label:   "Mode",
					Order:   2,
					Widget:  registry.WidgetSelect,
					Options: []registry.Option{
						{Value: ModeChange, Label: "Block unless the value changes"},
						{Value: ModeDeadband, Label: "Block unless it changes by a minimum"},
						{Value: ModeNarrowband, Label: "Block if it changes by more than a maximum"},
					},
				},
				"gap": {
					Type:        "number",
					Default:     float64(0),
					Min:         base.FloatPtr(0),
					Label:       "Change",
					Order:       3,
					Widget:      registry.WidgetNumber,
					VisibleWhen: byGap,
				},
				"gapUnit": {
					Type:        "string",
					Default:     "value",
					Label:       "The change is",
					Order:       4,
					Widget:      registry.WidgetSelect,
					Options:     []registry.Option{{Value: "value", Label: "a number"}, {Value: "percent", Label: "% of the earlier value"}},
					VisibleWhen: byGap,
				},
				"exclusive": {
					Type:        "boolean",
					Default:     false,
					Label:       "Block a change by exactly this",
					Order:       5,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: byGap,
				},
				"compareWith": {
					Type:    "string",
					Default: "passed",
					Label:   "Compare with",
					Order:   6,
					Widget:  registry.WidgetSelect,
					Options: []registry.Option{{Value: "passed", Label: "the last value that passed"}, {Value: "last", Label: "the value before"}},
				},
				"skipFirst": {
					Type:        "boolean",
					Default:     false,
					Label:       "Block the first value too",
					Order:       7,
					Widget:      registry.WidgetBoolean,
					Description: "There is nothing yet to compare it with",
				},
				"separateTopics": {
					Type:    "boolean",
					Default: false,
					Label:   "Track each topic separately",
					Order:   8,
					Widget:  "boolean",
				},
			},
		},
		Help: "**Report by exception:** passes a message only when the watched value changed since the last one that passed.\n\n- *Unless it changes by a minimum* lets small fluctuations out. *Compare with the value before* looks at the change from one value to the next instead: a slow drift never passes then.\n- *If it changes by more than a maximum* keeps outliers out. After a real jump nothing passes until the value is back; choose *Compare with the value before* to go on from the new one.\n- The change is a number or a percentage of the earlier value. With an earlier value of 0, any percentage is 0.\n\n*Track each topic separately* compares with the earlier value of the same `msg.topic`. A message with `msg.reset` makes the node forget that value, or all of them if it has no topic or topics are not separate.",
		Icon: "filter",
		Tags: []string{"function", "filter", "rbe", "deadband"},
	})
	if err != nil {
		panic(err)
	}
}
