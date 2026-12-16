// Package sortnode provides the Sort node implementation (Node-RED type ID
// "sort" - named sortnode here to avoid shadowing the imported stdlib sort
// package within this file).
//
// Sort buffers a full msg.parts sequence (see internal/nodes/split's
// package doc for that convention), the same way internal/nodes/join does,
// but instead of combining the messages into one, it re-emits all of them
// once the group is complete, reordered by a configured property and with
// parts.index corrected to match the new order (so a Join downstream still
// works). Like Join, there is no timeout to flush an incomplete group.
//
// The sort key is a message property or a JSONata expression evaluated
// against each message (Node-RED's "sort sequence by expression"), for
// instance `payload.price * payload.count`.
//
// One completed group becomes N re-ordered output messages, each sent on
// port 0 in order - the same fan-out shape internal/nodes/split has.
package sortnode

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type group struct {
	count int
	items map[int]map[string]interface{}
}

// Node holds a Sort node's configuration and in-progress groups.
type Node struct {
	// Property is compared across messages to order them; default
	// msg.payload.
	Property typedvalue.PropertyRef
	// Expr, when set, is the jsonata value computing each message's key
	// instead of Property.
	Expr       *typedvalue.Value
	Descending bool

	mu     sync.Mutex
	groups map[string]*group
}

// Receive buffers input into its msg.parts group; once the group is
// complete, all N messages are sent on port 0 in sorted order.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	info, ok := input["parts"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("sort: message has no \"parts\" metadata (msg.parts) - not part of a Split sequence")
	}
	id, _ := info["id"].(string)
	if id == "" {
		return fmt.Errorf("sort: parts.id is required")
	}
	index, _ := base.ToInt(info["index"])
	count, _ := base.ToInt(info["count"])

	n.mu.Lock()
	if n.groups == nil {
		n.groups = make(map[string]*group)
	}
	g := n.groups[id]
	if g == nil {
		g = &group{count: count, items: make(map[int]map[string]interface{})}
		n.groups[id] = g
	}
	g.items[index] = input

	var ordered []map[string]interface{}
	if g.count > 0 && len(g.items) >= g.count {
		ordered = make([]map[string]interface{}, g.count)
		for i := 0; i < g.count; i++ {
			ordered[i] = g.items[i]
		}
		delete(n.groups, id)
	}
	n.mu.Unlock()

	if ordered == nil {
		return nil
	}

	if err := n.sortMessages(ctx, ordered); err != nil {
		return err
	}
	for i, msg := range ordered {
		updatePartsIndex(msg, i)
		out.Send(0, msg)
	}
	return nil
}

// sortMessages orders msgs by their keys, each computed once (a JSONata
// key is expensive).
func (n *Node) sortMessages(ctx context.Context, msgs []map[string]interface{}) error {
	type item struct {
		msg map[string]interface{}
		key interface{}
	}
	items := make([]item, len(msgs))
	for i, msg := range msgs {
		values, props := base.Resolvers(ctx, msg)
		var key interface{}
		if n.Expr != nil {
			v, err := n.Expr.Resolve(values)
			if err != nil {
				return fmt.Errorf("sort: key of message %d: %w", i, err)
			}
			key = v
		} else {
			key, _ = n.Property.Get(props)
		}
		items[i] = item{msg: msg, key: key}
	}
	sort.SliceStable(items, func(i, j int) bool {
		c := compare(items[i].key, items[j].key)
		if n.Descending {
			return c > 0
		}
		return c < 0
	})
	for i := range items {
		msgs[i] = items[i].msg
	}
	return nil
}

// updatePartsIndex returns msg with a freshly-copied "parts" map (not a
// mutation of the original) reflecting msg's new position, since the
// original parts map may be one Split allocated once per message and
// shouldn't be mutated in place.
func updatePartsIndex(msg map[string]interface{}, index int) {
	info, ok := msg["parts"].(map[string]interface{})
	if !ok {
		return
	}
	updated := make(map[string]interface{}, len(info))
	for k, v := range info {
		updated[k] = v
	}
	updated["index"] = float64(index)
	msg["parts"] = updated
}

// compare returns -1/0/1, comparing numerically if both sides parse as a
// number, otherwise lexicographically as strings.
func compare(a, b interface{}) int {
	if af, aok := base.ParseFloat(a); aok {
		if bf, bok := base.ParseFloat(b); bok {
			switch {
			case af < bf:
				return -1
			case af > bf:
				return 1
			default:
				return 0
			}
		}
	}
	as, bs := base.ToString(a), base.ToString(b)
	switch {
	case as < bs:
		return -1
	case as > bs:
		return 1
	default:
		return 0
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	n.Expr = nil
	if n.Property.Type == typedvalue.TypeJSONata {
		v := base.ParseValue(config["property"])
		if v.Value == "" {
			v.Value = n.Property.Path
		}
		n.Expr = &v
	}
	if d, ok := config["descending"].(bool); ok {
		n.Descending = d
	}
	return n.Validate()
}

// Validate checks the sort key.
func (n *Node) Validate() error {
	if n.Expr != nil {
		if err := n.Expr.Validate(); err != nil {
			return fmt.Errorf("sort: key: %w", err)
		}
		return nil
	}
	if n.Property.Type == typedvalue.TypeMsg {
		if _, err := typedvalue.ParsePath(n.Property.Path); err != nil {
			return fmt.Errorf("sort: key: %w", err)
		}
	}
	return nil
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("sort", func() registry.Node {
		return &Node{Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}}
	}, registry.NodeMetadata{
		ID:          "sort",
		Type:        "sort",
		Name:        "Sort",
		Description: "Buffers a full msg.parts sequence (from a Split node) and re-emits it ordered by a property",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "One message per part", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The same messages, re-ordered, once every part has arrived", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:        "object",
					Description: `Property to sort by, e.g. {"type":"msg","path":"payload"}`,
					Default:     map[string]interface{}{"type": "msg", "path": "payload"},
					Label:       "Property",
					Order:       1,
					Widget:      "typedInput",
					TypedInput:  &registry.TypedInputOptions{Types: []string{registry.TypedMsg, registry.TypedFlow, registry.TypedGlobal, registry.TypedJSONata}, Default: "msg"},
				},
				"descending": {
					Type:        "boolean",
					Description: "Sort largest/last first",
					Default:     false,
					Label:       "Descending",
					Order:       2,
					Widget:      "boolean",
				},
			},
		},
		Help: "**Sorts a message sequence** (from a `split` node) by the chosen property or by a JSONata expression over each message, numbers numerically and everything else as strings.",
		Icon: "arrow-down-a-z",
		Tags: []string{"flow-control", "sort", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
