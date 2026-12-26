// Package trigger provides the Trigger node implementation.
//
// Trigger sends FirstPayload immediately, and - if SecondPayload is
// configured (its Type is non-empty) - a second message with SecondPayload
// after DelayMs on the same output, through the Output that Receive was given
// (safe to call after Receive returned).
//
// Mode says what happens to messages that come during the wait. With ModeEach
// every message is on its own: it is sent at once and has its own second one.
// With ModeIgnore and ModeExtend there is one wait, or one per topic, and the
// messages that come meanwhile only end up in the second one (SecondLatest)
// and start the wait again (ModeExtend). ModeRepeat sends the first message
// again and again instead. A message with a property "reset", or with the
// payload ResetPayload, ends the wait without a second message.
//
// Waits are not tied to Receive's context, which is cancelled the moment
// Receive returns; registry.Closeable ends them on Undeploy.
package trigger

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Mode values.
const (
	ModeEach   = "each"
	ModeIgnore = "ignore"
	ModeExtend = "extend"
	ModeRepeat = "repeat"
)

// payload is where both values go.
var payload = typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"}

// Node holds a Trigger node's configuration and what is waiting.
type Node struct {
	// Mode is one of the Mode* values; empty means ModeEach.
	Mode string
	// FirstPayload is resolved and written to the "payload" field of the
	// message sent immediately. With a zero Value (Type == "") there is no
	// such message, except in unconfigured nodes, see SetConfig.
	FirstPayload typedvalue.Value
	// SecondPayload, if Type is non-empty, is resolved and sent as a
	// separate message's "payload" field after DelayMs.
	SecondPayload typedvalue.Value
	// SecondLatest makes the second message from the one that came last
	// instead of the one that started the wait.
	SecondLatest bool
	// DelayMs is how long the wait lasts. With ModeIgnore and ModeExtend 0
	// means until a reset.
	DelayMs int64
	// ResetPayload ends the wait like msg.reset; empty means none does.
	ResetPayload string
	// SeparateTopics keeps the waits of different msg.topic apart.
	SeparateTopics bool

	mu     sync.Mutex
	closed bool
	rt     *registry.NodeRuntime // for the status; nil in unit tests
	// stop ends what a repeated message waits for.
	ctx  context.Context
	stop context.CancelFunc
	// waits are all of them, byTopic those that other messages join.
	waits   map[*wait]struct{}
	byTopic map[string]*wait
}

// wait is what a message started. Node.mu guards it.
type wait struct {
	topic  string
	second registry.Msg // nil for none
	timer  *time.Timer
	// round tells a timer that ran out from the one that replaced it.
	round int
}

// Receive sends FirstPayload immediately on port 0 and starts the wait, or
// adds the message to one, see Mode. A per-message context that has already
// ended is honored: nothing is sent or scheduled and its error is returned.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if msg == nil {
		msg = registry.Msg{}
	}
	topic := ""
	if t, ok := msg["topic"]; ok && t != nil && n.SeparateTopics {
		topic = base.ToString(t)
	}
	if n.isReset(msg) {
		n.reset(topic)
		return nil
	}
	rt, _ := base.Runtime(ctx)
	if n.Mode == ModeRepeat {
		return n.repeat(ctx, rt, topic, msg, out)
	}
	if n.Mode == ModeIgnore && !n.SecondLatest && n.isWaiting(topic) {
		return nil
	}

	// Both payloads are resolved against the incoming message before it is
	// modified into the first message.
	var second registry.Msg
	if n.SecondPayload.Type != "" {
		val, err := n.SecondPayload.Resolve(base.Resolver(ctx, msg))
		if err != nil {
			return fmt.Errorf("trigger: second payload: %w", err)
		}
		val = registry.CloneValue(val) // it may be part of msg, which goes out first
		second = registry.CloneMsg(msg)
		second["payload"] = val
	}
	w, started := n.join(rt, topic, second, out)
	if !started {
		return nil
	}
	if n.FirstPayload.Type != "" {
		if err := n.first(ctx, msg); err != nil {
			n.drop(w)
			return err
		}
		out.Send(0, msg)
	}
	n.start(w, out)
	return nil
}

func (n *Node) isReset(msg registry.Msg) bool {
	if _, ok := msg["reset"]; ok {
		return true
	}
	p, ok := msg["payload"]
	return ok && p != nil && n.ResetPayload != "" && base.ToString(p) == n.ResetPayload
}

// first turns msg into the message that goes out at once.
func (n *Node) first(ctx context.Context, msg registry.Msg) error {
	val, err := n.FirstPayload.Resolve(base.Resolver(ctx, msg))
	if err == nil {
		err = payload.Set(typedvalue.PropertyResolver{Message: msg}, val)
	}
	if err != nil {
		return fmt.Errorf("trigger: first payload: %w", err)
	}
	return nil
}

func (n *Node) isWaiting(topic string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.byTopic[topic] != nil
}

// join adds a message to the wait of its topic, or begins a wait, which start
// has to be called for. w is nil if there is nothing to wait for.
func (n *Node) join(rt *registry.NodeRuntime, topic string, second registry.Msg, out registry.Output) (w *wait, started bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.Mode == ModeIgnore || n.Mode == ModeExtend {
		if w := n.byTopic[topic]; w != nil {
			if n.SecondLatest {
				w.second = second
			}
			if n.Mode == ModeExtend {
				n.startLocked(w, out)
			}
			return w, false
		}
	} else if second == nil {
		return nil, true
	}
	return n.addLocked(rt, topic, second), true
}

// addLocked begins a wait. Callers hold n.mu.
func (n *Node) addLocked(rt *registry.NodeRuntime, topic string, second registry.Msg) *wait {
	if n.closed {
		return nil
	}
	n.rt = rt
	w := &wait{topic: topic, second: second}
	if n.waits == nil {
		n.waits, n.byTopic = map[*wait]struct{}{}, map[string]*wait{}
	}
	n.waits[w] = struct{}{}
	if n.Mode == ModeIgnore || n.Mode == ModeExtend || n.Mode == ModeRepeat {
		n.byTopic[topic] = w
		if len(n.waits) == 1 {
			n.show(true)
		}
	}
	return w
}

// removeLocked ends a wait. Callers hold n.mu.
func (n *Node) removeLocked(w *wait) {
	if _, ok := n.waits[w]; !ok {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	delete(n.waits, w)
	if n.byTopic[w.topic] == w {
		delete(n.byTopic, w.topic)
		if len(n.waits) == 0 {
			n.show(false)
		}
	}
}

func (n *Node) drop(w *wait) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.removeLocked(w)
}

// reset ends the wait of a topic, or without one every wait.
func (n *Node) reset(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for w := range n.waits {
		if topic == "" || w.topic == topic {
			n.removeLocked(w)
		}
	}
}

// start lets the time of w run, unless it ended meanwhile.
func (n *Node) start(w *wait, out registry.Output) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.startLocked(w, out)
}

func (n *Node) startLocked(w *wait, out registry.Output) {
	if n.Mode != ModeEach && n.Mode != "" && n.DelayMs == 0 {
		return // until a reset
	}
	n.afterLocked(w, func(int) {
		second := w.second
		n.removeLocked(w)
		if second != nil {
			out.Send(0, second) // under the lock, so that a new first message comes after it
		}
	})
}

// afterLocked calls f with n.mu held when DelayMs is over, unless w ended or
// its time started again. Callers hold n.mu.
func (n *Node) afterLocked(w *wait, f func(round int)) {
	if _, ok := n.waits[w]; !ok {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	w.round++
	round := w.round
	w.timer = time.AfterFunc(time.Duration(n.DelayMs)*time.Millisecond, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.isCurrent(w, round) {
			f(round)
		}
	})
}

// isCurrent reports whether w still waits in that round. Callers hold n.mu.
func (n *Node) isCurrent(w *wait, round int) bool {
	_, waits := n.waits[w]
	return waits && w.round == round
}

// repeat sends the first message now and every DelayMs, with the payload as
// it is then, until a reset or another message takes its place.
func (n *Node) repeat(ctx context.Context, rt *registry.NodeRuntime, topic string, msg registry.Msg, out registry.Output) error {
	ctx = context.WithoutCancel(ctx)
	next := registry.CloneMsg(msg)
	if err := n.first(ctx, next); err != nil {
		return err
	}

	n.mu.Lock()
	if old := n.byTopic[topic]; old != nil {
		n.removeLocked(old)
	}
	w := n.addLocked(rt, topic, nil)
	if n.ctx == nil {
		n.ctx, n.stop = context.WithCancel(context.Background())
	}
	n.mu.Unlock()
	out.Send(0, next)

	var again func(round int)
	again = func(round int) {
		n.mu.Unlock() // sending may take as long as the flow is full
		next := registry.CloneMsg(msg)
		err := n.first(ctx, next)
		if err == nil {
			_ = registry.SendWait(n.ctx, out, 0, next) // a loss is counted, otherwise the flow stops
		} else {
			rt.Error(err, next)
		}
		n.mu.Lock()
		switch {
		case !n.isCurrent(w, round):
		case err != nil:
			n.removeLocked(w)
		default:
			n.afterLocked(w, again)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.afterLocked(w, again)
	return nil
}

// show sets the status of a node that has one wait per topic. Callers hold
// n.mu.
func (n *Node) show(waiting bool) {
	if n.rt == nil {
		return
	}
	switch {
	case !waiting:
		n.rt.Status(registry.Status{})
	case n.Mode == ModeRepeat:
		n.rt.Status(registry.Status{Fill: "blue", Shape: "dot", Text: "repeating"})
	default:
		n.rt.Status(registry.Status{Fill: "blue", Shape: "dot", Text: "waiting"})
	}
}

// Close ends every wait, so Undeploy doesn't leave pending sends for a flow
// that no longer exists.
func (n *Node) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	for w := range n.waits {
		if w.timer != nil {
			w.timer.Stop()
		}
	}
	n.waits, n.byTopic = nil, nil
	if n.stop != nil {
		n.stop()
	}
	return nil
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	if n.DelayMs < 0 {
		return fmt.Errorf("trigger: delayMs cannot be negative")
	}
	switch n.Mode {
	case "", ModeEach, ModeIgnore, ModeExtend:
	case ModeRepeat:
		if n.DelayMs == 0 {
			return fmt.Errorf("trigger: repeating needs a time to wait")
		}
	default:
		return fmt.Errorf("trigger: unknown mode %q", n.Mode)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Mode = c.String("mode", ModeEach)
	n.FirstPayload = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if first, ok := config["firstPayload"]; ok && first != nil {
		n.FirstPayload = base.ParseValue(first)
	}
	n.SecondPayload = base.ParseValue(config["secondPayload"])
	n.SecondLatest = c.String("secondFrom", "first") == "latest"
	n.DelayMs = int64(c.Float("delayMs", 250))
	n.ResetPayload = c.String("resetPayload", "")
	n.SeparateTopics = c.Bool("separateTopics", false)
	return n.Validate()
}

var withNothing = append([]string{registry.TypedNothing}, registry.ValueTypes...)

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("trigger", func() registry.Node {
		return &Node{
			FirstPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"},
			DelayMs:      250,
		}
	}, registry.NodeMetadata{
		ID:          "trigger",
		Type:        "trigger",
		Name:        "Trigger",
		Description: "Sends a message immediately, then optionally a second message after a delay",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message that starts the trigger", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Immediate message, and the delayed second message if configured", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"mode": {
					Type:    "string",
					Default: ModeEach,
					Enum:    []string{ModeEach, ModeIgnore, ModeExtend, ModeRepeat},
					Label:   "Mode",
					Order:   1,
					Widget:  registry.WidgetSelect,
					Options: []registry.Option{
						{Value: ModeEach, Label: "Every message on its own"},
						{Value: ModeIgnore, Label: "Ignore messages during the wait"},
						{Value: ModeExtend, Label: "Messages start the wait again"},
						{Value: ModeRepeat, Label: "Repeat the message until a reset"},
					},
				},
				"firstPayload": {
					Type:       "object",
					Default:    map[string]interface{}{"type": "msg", "value": "payload"},
					Label:      "Send",
					Order:      2,
					Widget:     registry.WidgetTypedInput,
					TypedInput: &registry.TypedInputOptions{Types: withNothing, Default: "msg"},
				},
				"delayMs": {
					Type:        "number",
					Default:     float64(250),
					Min:         base.FloatPtr(0),
					Label:       "then wait",
					Order:       3,
					Widget:      registry.WidgetDuration,
					Unit:        "ms",
					Description: "With one wait for all messages, 0 is until a reset",
				},
				"secondPayload": {
					Type:        "object",
					Default:     map[string]interface{}{},
					Label:       "then send",
					Order:       4,
					Widget:      registry.WidgetTypedInput,
					TypedInput:  &registry.TypedInputOptions{Types: withNothing},
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{ModeEach, ModeIgnore, ModeExtend}},
				},
				"secondFrom": {
					Type:        "string",
					Default:     "first",
					Label:       "made from",
					Order:       5,
					Widget:      registry.WidgetSelect,
					Options:     []registry.Option{{Value: "first", Label: "the message that started the wait"}, {Value: "latest", Label: "the latest message"}},
					VisibleWhen: &registry.Condition{Property: "mode", Values: []string{ModeIgnore, ModeExtend}},
				},
				"separateTopics": {
					Type:    "boolean",
					Default: false,
					Label:   "Handle each topic separately",
					Order:   6,
					Widget:  registry.WidgetBoolean,
				},
				"resetPayload": {
					Type:        "string",
					Default:     "",
					Label:       "Reset if the payload is",
					Order:       7,
					Widget:      registry.WidgetText,
					Description: "A message with msg.reset always does",
				},
			},
		},
		Help: "**Sends one value, waits, then sends another.** Choose *nothing* as one of the two to send only the other.\n\nThe mode says what happens to messages that come during the wait:\n\n- *Every message on its own*: each is sent at once and has its own second message.\n- *Ignore*: the first message starts the wait, the others do nothing. This limits how often something is sent, for example one e-mail an hour.\n- *Start the wait again*: the second message comes when nothing has arrived for that long. With *nothing* as the first value and *the latest message* for the second this waits until an input has settled; with a fixed second value it reports that a device went silent.\n- *Repeat*: sends the first message every so often. A new message takes its place.\n\nA message with `msg.reset`, or with the payload you enter, ends the wait and is not sent on. *Handle each topic separately* gives every `msg.topic` its own wait; a reset then ends only that of its topic, or all if it has none.",
		Icon: "alarm-clock",
		Tags: []string{"function", "trigger", "timing"},
	})
	if err != nil {
		panic(err)
	}
}
