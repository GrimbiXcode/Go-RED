// Package join provides the Join node implementation.
//
// Join is Split's counterpart: it accumulates messages sharing the same
// msg.parts.id (see internal/nodes/split's package doc for that
// convention) until parts.count of them have arrived, then emits one
// combined message and forgets the group. The parts are read from, and the
// result is written to, the msg property named in parts.property
// (msg.payload when it is absent). Messages are held in memory
// per group id until the group is complete, its time limit (TimeoutMs,
// counted from the first part) is over, or the flow is undeployed. Without
// a limit a group whose parts never all arrive stays for the life of the
// flow. What the limit does with a group is OnTimeout: report it as an
// error, or send what there is with msg.incomplete.
//
// An expired group is remembered for one more limit without its messages,
// so that a part that comes late is reported instead of starting a group
// that can only expire again.
//
// In reduce mode (Node-RED's "reduce sequence") a complete group is folded
// into one value instead: a JSONata expression runs once per message, in
// index order (or reversed), with $A the accumulated value (starting from
// a typed initial value), $I the message's index and $N the group size; an
// optional fix-up expression then rewrites $A. The result is the payload
// of the completing message.
//
// Manual mode (Node-RED's "custom") is in manual.go: messages that are no
// sequence become one, by their number, msg.complete or the time limit.
package join

import (
	"bytes"
	"container/list"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type group struct {
	id        string
	msgs      map[int]registry.Msg // reduce mode: every message of the group
	partType  string
	count     int
	separator string
	property  typedvalue.PropertyRef
	values    map[int]interface{} // by index; an expired group keeps the indexes
	keys      map[int]string

	// With a time limit:
	last     registry.Msg // the message that came last
	deadline time.Time
	waiting  *list.Element // in Node.waiting
	expired  bool

	*collection // manual mode
}

// indexes are those of the parts that came, in order.
func (g *group) indexes() []int { return slices.Sorted(maps.Keys(g.values)) }

// Mode values.
const (
	ModeAuto   = "auto"
	ModeReduce = "reduce"
	ModeManual = "custom"
)

// OnTimeout values.
const (
	TimeoutError = "error"
	TimeoutSend  = "send"
)

// Node holds Join's configuration and in-progress groups.
type Node struct {
	Mode        string
	ReduceExp   typedvalue.Value // a jsonata value
	ReduceInit  typedvalue.Value
	ReduceRight bool
	ReduceFixup typedvalue.Value // a jsonata value; empty Value means none
	Manual      Manual
	// TimeoutMs is how long after its first part a group must be complete;
	// 0 means no limit.
	TimeoutMs int64
	// OnTimeout is what becomes of a group that is not: TimeoutError (the
	// default) or TimeoutSend. A group of manual mode without a number of
	// messages is complete then and always sent.
	OnTimeout string

	mu      sync.Mutex
	groups  map[string]*group
	waiting list.List     // of *group by deadline: the limit is the same for all
	wake    chan struct{} // tells Start that waiting is no longer empty
}

// Receive accumulates input into its msg.parts group and sends the combined
// message on port 0 once the group is complete; otherwise it sends nothing.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	if n.Mode == ModeManual {
		return n.collect(ctx, input, out)
	}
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
	if g != nil && g.count == 0 { // whoever makes the sequence may know its length only at its end
		g.count = count
	}
	if g != nil && g.expired {
		if _, again := g.values[index]; !again {
			g.values[index] = nil
			if g.count > 0 && len(g.values) >= g.count {
				n.forget(g)
			}
			n.mu.Unlock()
			return fmt.Errorf("join: part %d of sequence %q came after the time limit of %s", index, id, n.timeout())
		}
		// The same part again: somebody uses the id for a new sequence.
		n.forget(g)
		g = nil
	}
	if g == nil {
		g = &group{id: id, partType: partType, count: count, property: property, values: make(map[int]interface{}), keys: make(map[int]string)}
		n.groups[id] = g
		n.limit(g)
	}
	if n.TimeoutMs > 0 {
		g.last = input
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
		n.forget(g)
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

func (n *Node) timeout() time.Duration { return time.Duration(n.TimeoutMs) * time.Millisecond }

// limit starts the time limit of g, if there is one. Callers hold n.mu.
func (n *Node) limit(g *group) {
	if n.TimeoutMs <= 0 {
		return
	}
	g.deadline = time.Now().Add(n.timeout())
	g.waiting = n.waiting.PushBack(g)
	if n.waiting.Len() == 1 {
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
}

// forget removes g. Callers hold n.mu.
func (n *Node) forget(g *group) {
	delete(n.groups, g.id)
	n.unlimit(g)
}

// unlimit ends the time limit of g. Callers hold n.mu.
func (n *Node) unlimit(g *group) {
	if g.waiting != nil {
		n.waiting.Remove(g.waiting)
		g.waiting = nil
	}
}

// Start implements registry.Starter: it ends groups whose time is over.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		g, next := n.nextExpired()
		if g != nil {
			n.giveUp(ctx, g, out)
			if ctx.Err() == nil {
				continue
			}
		}
		var due <-chan time.Time
		if !next.IsZero() {
			timer.Reset(time.Until(next))
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return nil
		case <-n.wake:
		case <-due:
		}
	}
}

// nextExpired takes a group whose time is over and returns it with its
// parts, or else when the next one is due (zero: none waits).
func (n *Node) nextExpired() (*group, time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for front := n.waiting.Front(); front != nil; front = n.waiting.Front() {
		g := front.Value.(*group)
		if time.Now().Before(g.deadline) {
			return nil, g.deadline
		}
		n.forget(g)
		if g.expired {
			continue
		}
		if g.collection != nil {
			return g, time.Time{} // the next message starts anew
		}
		seen := &group{id: g.id, count: g.count, expired: true, values: make(map[int]interface{}, len(g.values))}
		for i := range g.values {
			seen.values[i] = nil
		}
		n.groups[g.id] = seen
		n.limit(seen)
		return g, time.Time{}
	}
	return nil, time.Time{}
}

// giveUp reports an incomplete group or sends what there is of it.
func (n *Node) giveUp(ctx context.Context, g *group, out registry.Output) {
	rt, _ := base.Runtime(ctx)
	if g.collection != nil {
		n.giveUpManual(ctx, rt, g, out)
		return
	}
	received := len(g.values)
	if n.OnTimeout != TimeoutSend {
		of := ""
		if g.count > 0 {
			of = fmt.Sprintf(" of %d", g.count)
		}
		rt.Error(fmt.Errorf("join: sequence %q is incomplete after %s: %d%s parts came", g.id, n.timeout(), received, of), g.last)
		return
	}
	var msg registry.Msg
	var err error
	if n.Mode == ModeReduce {
		msg, err = n.reduce(ctx, g, g.last)
	} else {
		msg, err = assemble(g, g.last)
	}
	if err != nil {
		rt.Error(err, g.last)
		return
	}
	msg["incomplete"] = incomplete(received, g.count)
	// An error means that the flow stops or has counted the loss.
	_ = registry.SendWait(ctx, out, 0, msg)
}

func incomplete(received, count int) map[string]any {
	return map[string]any{"received": float64(received), "count": float64(count)}
}

// assemble turns the last message of a group (owned by the node) into the
// combined message.
func assemble(g *group, out registry.Msg) (registry.Msg, error) {
	delete(out, "parts")
	var joined interface{}

	switch g.partType {
	case "string":
		pieces := make([]string, 0, len(g.values))
		for _, i := range g.indexes() {
			pieces = append(pieces, joinText(g.values[i]))
		}
		joined = strings.Join(pieces, g.separator)
	case "buffer":
		pieces := make([][]byte, 0, len(g.values))
		for _, i := range g.indexes() {
			piece, err := base.ToBytes(g.values[i])
			if err != nil {
				return nil, fmt.Errorf("join: part %d: %w", i, err)
			}
			pieces = append(pieces, piece)
		}
		joined = bytes.Join(pieces, []byte(g.separator))
	case "object":
		obj := make(map[string]interface{}, len(g.values))
		for _, i := range g.indexes() {
			obj[g.keys[i]] = g.values[i]
		}
		joined = obj
		delete(out, "topic")
	default: // "array" and anything else defaults to array reassembly
		arr := make([]interface{}, 0, len(g.values))
		for _, i := range g.indexes() {
			arr = append(arr, g.values[i])
		}
		joined = arr
	}
	if err := g.property.Set(typedvalue.PropertyResolver{Message: out}, joined); err != nil {
		return nil, fmt.Errorf("join: %w", err)
	}
	return out, nil
}

// joinText is a part of a text: a buffer as its text, the rest as before.
func joinText(v any) string {
	if s, ok := base.AsText(v); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// payload is where the result goes.
var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// reduce folds the messages of a group with ReduceExp and returns the last
// one carrying the result as its payload.
func (n *Node) reduce(ctx context.Context, g *group, last registry.Msg) (registry.Msg, error) {
	indexes, count := g.indexes(), len(g.msgs)
	r := base.Resolver(ctx, g.msgs[indexes[0]])
	acc, err := n.ReduceInit.Resolve(r)
	if err != nil {
		return nil, fmt.Errorf("join: initial value: %w", err)
	}
	if n.ReduceRight {
		slices.Reverse(indexes)
	}
	for _, i := range indexes {
		r := base.Resolver(ctx, g.msgs[i])
		v, ok, err := n.ReduceExp.Evaluate(r, map[string]any{"A": acc, "I": i, "N": count})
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
		v, ok, err := n.ReduceFixup.Evaluate(r, map[string]any{"A": acc, "N": count})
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
	n.waiting.Init()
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
	n.TimeoutMs = int64(c.Float("timeoutMs", 0))
	n.OnTimeout = c.String("onTimeout", TimeoutError)
	n.wake = make(chan struct{}, 1)
	if err := n.Manual.configure(config); err != nil && n.Mode == ModeManual {
		return err
	}
	return n.Validate()
}

const maxTimeoutMs = 365 * 24 * 3600 * 1000

// Validate checks the time limit, the reduce expressions and initial value.
func (n *Node) Validate() error {
	if n.TimeoutMs < 0 || n.TimeoutMs > maxTimeoutMs {
		return fmt.Errorf("join: the time limit must be between 0 and 365 days")
	}
	switch n.OnTimeout {
	case "", TimeoutError, TimeoutSend:
	default:
		return fmt.Errorf("join: unknown onTimeout %q", n.OnTimeout)
	}
	switch n.Mode {
	case ModeAuto, "":
		return nil
	case ModeManual:
		return n.Manual.validate()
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

var (
	reduceOnly = &registry.Condition{Property: "mode", Values: []string{ModeReduce}}
	manualOnly = &registry.Condition{Property: "mode", Values: []string{ModeManual}}
)

func builds(values ...string) *registry.Condition {
	return &registry.Condition{Property: "build", Values: values}
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("join", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "join",
		Type:        "join",
		Name:        "Join",
		Description: "Makes one message of several: the parts of a Split node, or any messages",
		Category:    "flow-control",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "One message per part", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "The reassembled message, once every part has arrived or the time is over", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:    "string",
					Default: ModeAuto,
					Enum:    []string{ModeAuto, ModeManual, ModeReduce},
					Options: []registry.Option{{Value: ModeAuto, Label: "Automatic"}, {Value: ModeManual, Label: "Manual"}, {Value: ModeReduce, Label: "Reduce sequence"}},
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
				"build": {
					Type:    "string",
					Default: BuildArray,
					Enum:    []string{BuildArray, BuildObject, BuildMerged, BuildString, BuildBuffer},
					Options: []registry.Option{
						{Value: BuildArray, Label: "An array"}, {Value: BuildObject, Label: "An object with a key for each"},
						{Value: BuildMerged, Label: "One object of several"}, {Value: BuildString, Label: "A text"}, {Value: BuildBuffer, Label: "A buffer"},
					},
					Label:       "Make",
					Order:       6,
					Widget:      registry.WidgetSelect,
					VisibleWhen: manualOnly,
				},
				"whole": {
					Type:        "boolean",
					Default:     false,
					Label:       "Of the whole messages",
					Order:       7,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: builds(BuildArray, BuildObject, BuildMerged),
				},
				"property": {
					Type:        "object",
					Default:     map[string]any{"type": "msg", "path": "payload"},
					Label:       "Of",
					Order:       8,
					Widget:      registry.WidgetTypedInput,
					TypedInput:  &registry.TypedInputOptions{Types: []string{registry.TypedMsg}, Default: "msg"},
					VisibleWhen: manualOnly,
					Description: "The result goes to the same place",
				},
				"key": {
					Type:        "object",
					Default:     map[string]any{"type": "msg", "path": "topic"},
					Label:       "Key",
					Order:       9,
					Widget:      registry.WidgetTypedInput,
					TypedInput:  &registry.TypedInputOptions{Types: []string{registry.TypedMsg}, Default: "msg"},
					VisibleWhen: builds(BuildObject),
				},
				"separator": {
					Type:        "string",
					Default:     "",
					Label:       "Separator",
					Order:       10,
					Widget:      registry.WidgetText,
					VisibleWhen: builds(BuildString, BuildBuffer),
					Description: `\n, \r, \t and \x03 stand for one character`,
				},
				"count": {
					Type:        "number",
					Default:     0.0,
					Min:         base.FloatPtr(0),
					Label:       "Number of messages",
					Order:       11,
					Widget:      registry.WidgetNumber,
					VisibleWhen: manualOnly,
					Description: "0: until msg.complete or the time limit",
				},
				"accumulate": {
					Type:        "boolean",
					Default:     false,
					Label:       "Then send it again with every message",
					Order:       12,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: manualOnly,
				},
				"groupBy": {
					Type:        "object",
					Default:     map[string]any{},
					Label:       "Keep apart by",
					Order:       13,
					Widget:      registry.WidgetTypedInput,
					TypedInput:  &registry.TypedInputOptions{Types: []string{registry.TypedNothing, registry.TypedMsg}},
					VisibleWhen: manualOnly,
					Description: "One result for each value of it, e.g. each machine",
				},
				"useParts": {
					Type:        "boolean",
					Default:     false,
					Label:       "Use msg.parts",
					Order:       14,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: manualOnly,
					Description: "For the group and, if it is 0, the number",
				},
				"timeoutMs": {
					Type:        "number",
					Default:     0.0,
					Min:         base.FloatPtr(0),
					Label:       "Time limit",
					Order:       16,
					Widget:      registry.WidgetDuration,
					Unit:        "ms",
					Description: "From the first message to the last. 0 means no limit",
				},
				"onTimeout": {
					Type:    "string",
					Default: TimeoutError,
					Enum:    []string{TimeoutError, TimeoutSend},
					Options: []registry.Option{{Value: TimeoutError, Label: "Report an error"}, {Value: TimeoutSend, Label: "Send what there is"}},
					Label:   "If messages are missing then",
					Order:   17,
					Widget:  registry.WidgetSelect,
				},
			},
		},
		Help: "**Joins a sequence of messages** produced by a `split` node back into one message, using the `msg.parts` information the split node adds. The result goes where the parts were (`msg.parts.property`, `msg.payload` by default). *Reduce sequence* folds the messages with a JSONata expression instead, e.g. `$A + payload` from 0 sums them and the fix-up `$A / $N` turns the sum into the average.\n\nIn the expressions `$A` is the value so far, `$I` the index and `$N` the number of messages.\n\n**Manual** makes one message of any messages: an array, an object with a key for each (`msg.topic` by default), one object with the properties of all, a text or a buffer. It is sent when the number of messages is reached, when one with `msg.complete` comes, or when the time limit is over. For objects the number of different keys counts, so three sensors that report at different speeds give one message with all three; *Then send it again with every message* keeps it up to date from then on. *Keep apart by* collects separately, e.g. for every `msg.machine`. The message has the other properties of all, the latest ones win. `msg.reset` drops what was collected.\n\n**Time limit**: if a part gets lost, its sequence never completes and stays in memory. With a limit it ends that long after its first part: as an error, which a `catch` node receives with the last message, or by sending what there is. Such a message has `msg.incomplete` with the numbers `received` and `count`, and an array closes the gaps. Parts that come even later are errors, but in manual mode start a new message. Without a number of messages the limit is not an error: it is how long the node collects.",
		Icon: "merge",
		Tags: []string{"flow-control", "join", "sequence"},
	})
	if err != nil {
		panic(err)
	}
}
