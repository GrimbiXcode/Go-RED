package join

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Build values: what manual mode makes of the messages.
const (
	BuildArray  = "array"
	BuildObject = "object"
	BuildMerged = "merged"
	BuildString = "string"
	BuildBuffer = "buffer"
)

// Manual is the configuration of manual mode, Node-RED's mode "custom".
type Manual struct {
	// Build is one of the Build* values.
	Build string
	// Property is collected from every message and takes the result, unless
	// Whole collects the messages themselves; then msg.payload takes it.
	Property typedvalue.PropertyRef
	Whole    bool
	// Key is where a message has its key, with BuildObject.
	Key typedvalue.PropertyRef
	// Separator goes between the parts of a text or buffer.
	Separator []byte
	// Count is how many messages make a group; 0 means that only msg.complete
	// or the time limit ends it. With an object or a merged one the
	// different keys count.
	Count int
	// UseParts takes the group and, without a Count, the number from
	// msg.parts.
	UseParts bool
	// GroupBy keeps messages with different values there apart; an empty path
	// puts all into one group.
	GroupBy typedvalue.PropertyRef
	// Accumulate keeps a group that has its number: every further message is
	// added and sends the whole again, until msg.complete.
	Accumulate bool
}

// collection is what a group has in manual mode.
type collection struct {
	list   []any
	object map[string]any
	msg    registry.Msg // the properties of all messages, the latest ones win
}

func (c *collection) size() int { return len(c.list) + len(c.object) }

// collect is Receive in manual mode.
func (n *Node) collect(ctx context.Context, input registry.Msg, out registry.Output) error {
	_, properties := base.Resolvers(ctx, input)
	id, count := "", n.Manual.Count
	if n.Manual.GroupBy.Path != "" {
		if v, ok := n.Manual.GroupBy.Get(properties); ok && v != nil {
			id = base.ToString(v)
		}
	}
	if parts, ok := input["parts"].(map[string]any); ok && n.Manual.UseParts {
		id, _ = parts["id"].(string)
		if count == 0 {
			count, _ = base.ToInt(parts["count"])
		}
	}
	if _, reset := input["reset"]; reset {
		n.reset(id)
		return nil
	}
	_, complete := input["complete"]
	add, err := n.Manual.item(properties, input)
	if err != nil && !complete {
		return fmt.Errorf("join: %w", err)
	}

	n.mu.Lock()
	g := n.groups[id]
	if g == nil {
		g = &group{id: id, collection: &collection{msg: registry.Msg{}}}
		if n.groups == nil {
			n.groups = make(map[string]*group)
		}
		n.groups[id] = g
		n.limit(g)
	}
	if g.count == 0 { // whoever makes the sequence may know its length only at its end
		g.count = count
	}
	if add != nil {
		add(g.collection)
	}
	maps.Copy(g.msg, input)

	full := g.count > 0 && g.size() >= g.count
	if !full && !complete {
		n.mu.Unlock()
		return nil
	}
	keep := n.Manual.Accumulate && !complete
	if keep {
		n.unlimit(g)
	} else {
		n.forget(g)
	}
	result, err := n.Manual.result(g.collection, keep)
	n.mu.Unlock()
	if err != nil {
		return fmt.Errorf("join: %w", err)
	}
	out.Send(0, result)
	return nil
}

// giveUpManual ends a group whose time is over.
func (n *Node) giveUpManual(ctx context.Context, rt *registry.NodeRuntime, g *group, out registry.Output) {
	if g.count > 0 && n.OnTimeout != TimeoutSend {
		of := ""
		if g.id != "" {
			of = fmt.Sprintf(" for %q", g.id)
		}
		rt.Error(fmt.Errorf("join: only %d of %d messages came within %s%s", g.size(), g.count, n.timeout(), of), g.msg)
		return
	}
	received := g.size()
	msg, err := n.Manual.result(g.collection, false)
	if err != nil {
		rt.Error(fmt.Errorf("join: %w", err), g.msg)
		return
	}
	if g.count > 0 {
		msg["incomplete"] = incomplete(received, g.count)
	}
	// An error means that the flow stops or has counted the loss.
	_ = registry.SendWait(ctx, out, 0, msg)
}

// reset drops a group, or all of them without an ID.
func (n *Node) reset(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, g := range n.groups {
		if id == "" || g.id == id {
			n.forget(g)
		}
	}
}

// item reads from a message what it adds to its group.
func (m *Manual) item(properties typedvalue.PropertyResolver, input registry.Msg) (func(*collection), error) {
	var value any
	if m.Whole {
		value = registry.CloneMsg(input) // the message itself becomes part of the result
	} else {
		v, ok := m.Property.Get(properties)
		if !ok {
			return nil, fmt.Errorf("the message has no %s.%s", m.Property.Type, m.Property.Path)
		}
		value = v
	}
	switch m.Build {
	case BuildObject:
		v, ok := m.Key.Get(properties)
		if !ok || v == nil || v == "" {
			return nil, fmt.Errorf("the message has no key in %s.%s", m.Key.Type, m.Key.Path)
		}
		key := base.ToString(v)
		return func(c *collection) { c.merge(map[string]any{key: value}) }, nil
	case BuildMerged:
		object, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("only objects can be merged, not %T", value)
		}
		object = maps.Clone(object)
		if m.Whole {
			delete(object, "_msgid")
			delete(object, "complete")
		}
		return func(c *collection) { c.merge(object) }, nil
	case BuildBuffer:
		data, err := base.ToBytes(value)
		if err != nil {
			return nil, err
		}
		value = data
	case BuildString:
		value = joinText(value)
	}
	return func(c *collection) { c.list = append(c.list, value) }, nil
}

func (c *collection) merge(object map[string]any) {
	if c.object == nil {
		c.object = make(map[string]any, len(object))
	}
	maps.Copy(c.object, object)
}

// result makes the combined message. With keep the collection goes on, so the
// message shares nothing with it.
func (m *Manual) result(c *collection, keep bool) (registry.Msg, error) {
	var joined any
	switch m.Build {
	case BuildObject, BuildMerged:
		joined = c.object
		if c.object == nil {
			joined = map[string]any{}
		}
	case BuildString:
		texts := make([]string, len(c.list))
		for i, v := range c.list {
			texts[i] = v.(string)
		}
		joined = strings.Join(texts, string(m.Separator))
	case BuildBuffer:
		pieces := make([][]byte, len(c.list))
		for i, v := range c.list {
			pieces[i] = v.([]byte)
		}
		joined = bytes.Join(pieces, m.Separator)
	default:
		joined = c.list
		if c.list == nil {
			joined = []any{}
		}
	}
	msg := c.msg
	if keep {
		msg, joined = registry.CloneMsg(msg), registry.CloneValue(joined)
	}
	for _, key := range []string{"parts", "complete"} {
		delete(msg, key)
	}
	to := m.Property
	if m.Whole {
		to = payload
	}
	if err := to.Set(typedvalue.PropertyResolver{Message: msg}, joined); err != nil {
		return nil, err
	}
	return msg, nil
}

// configure reads the settings of manual mode.
func (m *Manual) configure(config map[string]any) error {
	c := base.Config(config)
	m.Build = c.String("build", BuildArray)
	m.Property = base.ParsePropertyRef(config["property"], payload)
	m.Whole = c.Bool("whole", false)
	m.Key = base.ParsePropertyRef(config["key"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "topic"})
	m.Count = c.Int("count", 0)
	m.UseParts = c.Bool("useParts", false)
	m.GroupBy = base.ParsePropertyRef(config["groupBy"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg})
	m.Accumulate = c.Bool("accumulate", false)
	var err error
	m.Separator, err = base.Delimiter(c.String("separator", ""))
	if err != nil {
		return fmt.Errorf("join: separator: %w", err)
	}
	return nil
}

func (m *Manual) validate() error {
	switch m.Build {
	case BuildArray, BuildObject, BuildMerged, BuildString, BuildBuffer:
	default:
		return fmt.Errorf("join: cannot make a %q", m.Build)
	}
	if m.Count < 0 {
		return fmt.Errorf("join: the number of messages must not be negative")
	}
	if m.Whole && (m.Build == BuildString || m.Build == BuildBuffer) {
		return fmt.Errorf("join: whole messages cannot become a text or a buffer")
	}
	return nil
}
