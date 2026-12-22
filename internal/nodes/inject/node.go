// Package inject provides the Inject node implementation.
//
// An Inject node originates messages: manually (the editor's inject button
// routes through FlowEngine.InjectMessage, which delivers the payload to the
// node's input, so Receive sends it), once when the flow is deployed
// (InjectOnce, after OnceDelay), and repeatedly as Repeat says: on a fixed
// interval, at a time of day on chosen weekdays, every n minutes between two
// hours, or on a cron expression - the repeat modes of Node-RED's inject
// node. The automatic variants run in Start (registry.Starter) for as long
// as the flow is deployed. All timing goes through a Clock so tests can
// drive it.
package inject

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Repeat modes (InjectConfig.Repeat).
const (
	RepeatNone     = "none"     // manual (and InjectOnce) only
	RepeatInterval = "interval" // every Interval ms
	RepeatTime     = "time"     // at At (HH:MM) on Days
	RepeatBetween  = "between"  // every BetweenEvery minutes from BetweenStart to BetweenEnd on Days
	RepeatCron     = "cron"     // on Crontab
)

// InjectNode implements a node that injects messages into a flow.
type InjectNode struct {
	config InjectConfig

	// schedule is the compiled repeat schedule; nil for RepeatNone.
	schedule schedule

	clock Clock

	// mu guards lastPayload and stopped.
	mu sync.Mutex

	// done stops Start when the node is closed.
	done chan struct{}

	// stopped guards against closing done twice.
	stopped bool

	// lastPayload stores the last manually injected payload.
	lastPayload map[string]interface{}
}

// InjectConfig contains the configuration for an Inject node.
type InjectConfig struct {
	// Payload is the message to inject.
	Payload map[string]interface{} `json:"payload"`

	// Topic is an optional topic for the message.
	Topic string `json:"topic"`

	// Props set message properties to typed values each time the node
	// fires, on top of Payload: a timestamp, a JSONata expression, context
	// or environment values (Node-RED's inject properties).
	Props []Prop `json:"props"`

	// Repeat selects the repeat mode (Repeat* constants). Empty means
	// RepeatInterval, the only mode configs written before the modes
	// existed knew.
	Repeat string `json:"repeat"`

	// Interval is the time between injections in milliseconds
	// (RepeatInterval); 0 means no repetition, as it always did.
	Interval int64 `json:"interval"`

	// At is the time of day "HH:MM" (RepeatTime).
	At string `json:"at"`

	// Days are the weekdays for RepeatTime and RepeatBetween as a cron
	// day-of-week field: "*" every day, "1-5" Monday to Friday, "0,6" the
	// weekend.
	Days string `json:"days"`

	// BetweenEvery is the interval in minutes, BetweenStart the first and
	// BetweenEnd the end hour (exclusive, 24 = midnight) of RepeatBetween.
	BetweenEvery int `json:"betweenEvery"`
	BetweenStart int `json:"betweenStart"`
	BetweenEnd   int `json:"betweenEnd"`

	// Crontab is a cron expression (RepeatCron), see Cron.
	Crontab string `json:"crontab"`

	// InjectOnce injects once when the flow is deployed, OnceDelay ms
	// after the start.
	InjectOnce bool  `json:"injectOnce"`
	OnceDelay  int64 `json:"onceDelay"`
}

// Prop is one inject property: Property is a message property expression
// ("payload", "payload.items[0]"), Value what it is set to.
type Prop struct {
	Property string           `json:"property"`
	Value    typedvalue.Value `json:"value"`
}

// NewInjectNode creates a new InjectNode with default configuration.
func NewInjectNode() *InjectNode {
	return &InjectNode{
		config: InjectConfig{
			Payload: map[string]interface{}{"payload": ""},
			Days:    "*",
		},
		clock: realClock{},
		done:  make(chan struct{}),
	}
}

// Receive handles a manual injection: the message given by the caller (or
// the configured payload when none is given) is sent on the output, with
// the configured topic. A given message is remembered and reused by later
// injections without one.
func (n *InjectNode) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if msg != nil {
		n.mu.Lock()
		n.lastPayload = msg
		n.mu.Unlock()
	}
	payload, err := n.injectPayload(ctx)
	if err != nil {
		return err
	}
	out.Send(0, payload)
	return nil
}

// Start runs the automatic injections for the lifetime of the flow: one
// message OnceDelay after the start when InjectOnce is set, then one per
// occurrence of the repeat schedule. It blocks until ctx is cancelled (flow
// undeployed) or the node is stopped, as the registry.Starter contract
// requires.
func (n *InjectNode) Start(ctx context.Context, out registry.Output) error {
	if n.config.InjectOnce {
		if !n.wait(ctx, time.Duration(n.config.OnceDelay)*time.Millisecond) {
			return nil
		}
		n.fire(ctx, out)
	}
	if n.schedule == nil {
		select {
		case <-ctx.Done():
		case <-n.done:
		}
		return nil
	}
	for {
		now := n.clock.Now()
		next := n.schedule.Next(now)
		if next.IsZero() {
			// No occurrence ahead (an impossible date): idle until stopped.
			select {
			case <-ctx.Done():
			case <-n.done:
			}
			return nil
		}
		if !n.wait(ctx, next.Sub(now)) {
			return nil
		}
		n.fire(ctx, out)
	}
}

// fire sends the configured message; a property that fails to resolve
// (a JSONata error) is reported as the node's error and nothing is sent.
func (n *InjectNode) fire(ctx context.Context, out registry.Output) {
	msg, err := n.configuredPayload(ctx)
	if err != nil {
		if rt, ok := base.Runtime(ctx); ok {
			rt.Error(err, nil)
		}
		return
	}
	out.Send(0, msg)
}

// wait sleeps for d on the node's clock and reports false when the flow
// stops first.
func (n *InjectNode) wait(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return false
		case <-n.done:
			return false
		default:
			return true
		}
	}
	c, stop := n.clock.After(d)
	defer stop()
	select {
	case <-ctx.Done():
		return false
	case <-n.done:
		return false
	case <-c:
		return true
	}
}

// configuredPayload returns a fresh copy of the configured payload with
// the properties applied (plus topic), so downstream nodes mutating the
// message never touch the config.
func (n *InjectNode) configuredPayload(ctx context.Context) (registry.Msg, error) {
	msg := registry.CloneMsg(n.config.Payload)
	if msg == nil {
		msg = registry.Msg{}
	}
	if err := n.applyProps(ctx, msg); err != nil {
		return nil, err
	}
	return n.withTopic(msg), nil
}

// applyProps sets every property in order; a JSONata expression sees the
// message built so far.
func (n *InjectNode) applyProps(ctx context.Context, msg registry.Msg) error {
	if len(n.config.Props) == 0 {
		return nil
	}
	values, props := base.Resolvers(ctx, msg)
	for _, p := range n.config.Props {
		v, err := p.Value.Resolve(values)
		if err != nil {
			return fmt.Errorf("inject: property %s: %w", p.Property, err)
		}
		ref := typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: p.Property}
		if err := ref.Set(props, v); err != nil {
			return fmt.Errorf("inject: property %s: %w", p.Property, err)
		}
	}
	return nil
}

// injectPayload returns the payload for a manual injection: a copy of the
// last message handed to Receive, or the configured message.
func (n *InjectNode) injectPayload(ctx context.Context) (registry.Msg, error) {
	n.mu.Lock()
	last := n.lastPayload
	n.mu.Unlock()
	if last == nil {
		return n.configuredPayload(ctx)
	}
	return n.withTopic(registry.CloneMsg(last)), nil
}

func (n *InjectNode) withTopic(payload map[string]interface{}) map[string]interface{} {
	if n.config.Topic != "" {
		if payload == nil {
			payload = make(map[string]interface{})
		}
		payload["topic"] = n.config.Topic
	}
	return payload
}

var (
	timeOfDay = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)
	weekdays  = regexp.MustCompile(`^(\*|[0-7](-[0-7])?(,[0-7](-[0-7])?)*)$`)
)

// CronExpression returns the cron expression c's repeat mode stands for
// ("" for none and interval). The time and between modes are the same
// expressions Node-RED's inject node writes into its crontab field.
func (c InjectConfig) CronExpression() (string, error) {
	days := c.Days
	if days == "" {
		days = "*"
	}
	if c.Repeat == RepeatTime || c.Repeat == RepeatBetween {
		if !weekdays.MatchString(days) {
			return "", fmt.Errorf("days %q must be *, a weekday 0-6 or a list or range of them", days)
		}
	}
	switch c.Repeat {
	case RepeatTime:
		m := timeOfDay.FindStringSubmatch(c.At)
		if m == nil {
			return "", fmt.Errorf("time %q must be HH:MM", c.At)
		}
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		return fmt.Sprintf("%d %d * * %s", min, h, days), nil
	case RepeatBetween:
		if c.BetweenEvery < 1 || c.BetweenEvery > 59 {
			return "", fmt.Errorf("every must be 1 to 59 minutes, got %d", c.BetweenEvery)
		}
		if c.BetweenStart < 0 || c.BetweenStart > 23 || c.BetweenEnd < 0 || c.BetweenEnd > 24 {
			return "", errors.New("between needs a start hour 0-23 and an end hour 0-24")
		}
		return fmt.Sprintf("*/%d %s * * %s", c.BetweenEvery, hourRange(c.BetweenStart, c.BetweenEnd), days), nil
	case RepeatCron:
		return strings.TrimSpace(c.Crontab), nil
	}
	return "", nil
}

// hourRange is the cron hour field from start to end (exclusive). A range
// that ends at or before its start wraps past midnight; equal hours mean
// that single hour, as in Node-RED.
func hourRange(start, end int) string {
	switch {
	case end == start:
		return strconv.Itoa(start)
	case end > start:
		if end-1 == start {
			return strconv.Itoa(start)
		}
		return fmt.Sprintf("%d-%d", start, end-1)
	case end == 0:
		return fmt.Sprintf("%d-23", start)
	default:
		return fmt.Sprintf("%d-23,0-%d", start, end-1)
	}
}

// NextFires returns the cron expression of a config's schedule and the next
// count times it fires after now. Both are empty for a node without one
// (none, interval); an error says what is wrong with the schedule. The
// editor previews schedules with it.
func NextFires(config map[string]interface{}, now time.Time, count int) (string, []time.Time, error) {
	n := NewInjectNode()
	if err := n.SetConfig(config); err != nil {
		return "", nil, err
	}
	cron, ok := n.schedule.(*Cron)
	if !ok {
		return "", nil, nil
	}
	expr, err := n.config.CronExpression()
	if err != nil {
		return "", nil, err
	}
	var next []time.Time
	for t := now; len(next) < count; {
		if t = cron.Next(t); t.IsZero() {
			break
		}
		next = append(next, t)
	}
	return expr, next, nil
}

// SetConfig implements registry.Node.
func (n *InjectNode) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	if payload, ok := config["payload"].(map[string]interface{}); ok {
		n.config.Payload = payload
	}
	n.config.Topic = c.String("topic", n.config.Topic)
	if raw, ok := config["props"].([]interface{}); ok {
		n.config.Props = nil
		for _, item := range raw {
			m, _ := item.(map[string]interface{})
			property, _ := m["property"].(string)
			n.config.Props = append(n.config.Props, Prop{Property: property, Value: base.ParseValue(m["value"])})
		}
	}
	n.config.Interval = c.Int64("interval", n.config.Interval)
	n.config.Repeat = c.String("repeat", n.config.Repeat)
	n.config.At = c.String("at", n.config.At)
	n.config.Days = c.String("days", n.config.Days)
	n.config.BetweenEvery = c.Int("betweenEvery", n.config.BetweenEvery)
	n.config.BetweenStart = c.Int("betweenStart", n.config.BetweenStart)
	n.config.BetweenEnd = c.Int("betweenEnd", n.config.BetweenEnd)
	n.config.Crontab = c.String("crontab", n.config.Crontab)
	n.config.InjectOnce = c.Bool("injectOnce", n.config.InjectOnce)
	n.config.OnceDelay = c.Int64("onceDelay", n.config.OnceDelay)
	return n.compile()
}

// compile validates the config and builds the schedule.
func (n *InjectNode) compile() error {
	cfg := &n.config
	if cfg.Interval < 0 {
		return errors.New("interval cannot be negative")
	}
	if cfg.OnceDelay < 0 {
		return errors.New("once delay cannot be negative")
	}
	for i, p := range cfg.Props {
		if segs, err := typedvalue.ParsePath(p.Property); err != nil {
			return fmt.Errorf("property %d: %w", i+1, err)
		} else if len(segs) == 0 {
			return fmt.Errorf("property %d: the message property is empty", i+1)
		}
		if p.Value.Type == typedvalue.TypeMsg {
			return fmt.Errorf("property %s: an inject node has no message to read from", p.Property)
		}
		if err := p.Value.Validate(); err != nil {
			return fmt.Errorf("property %s: %w", p.Property, err)
		}
	}
	if cfg.Repeat == "" {
		cfg.Repeat = RepeatInterval
	}
	n.schedule = nil
	switch cfg.Repeat {
	case RepeatNone:
	case RepeatInterval:
		if cfg.Interval > 0 {
			n.schedule = every(time.Duration(cfg.Interval) * time.Millisecond)
		}
	case RepeatTime, RepeatBetween, RepeatCron:
		expr, err := cfg.CronExpression()
		if err != nil {
			return err
		}
		cron, err := ParseCron(expr)
		if err != nil {
			return err
		}
		n.schedule = cron
	default:
		return fmt.Errorf("unknown repeat mode %q", cfg.Repeat)
	}
	return nil
}

// Stop ends a running Start loop. Idempotent.
func (n *InjectNode) Stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return
	}
	n.stopped = true
	close(n.done)
}

// Close implements registry.Closeable so the schedule stops when the flow
// is undeployed.
func (n *InjectNode) Close() error {
	n.Stop()
	return nil
}

// schedule yields the next injection time after a given time.
type schedule interface {
	Next(time.Time) time.Time
}

// every is the RepeatInterval schedule.
type every time.Duration

func (d every) Next(t time.Time) time.Time { return t.Add(time.Duration(d)) }

// Clock is the time source of the inject node; tests replace it.
type Clock interface {
	Now() time.Time
	// After returns a channel that receives once d has passed, and a
	// function that releases the timer.
	After(d time.Duration) (<-chan time.Time, func())
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) After(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

var (
	_ registry.InputNode = (*InjectNode)(nil)
	_ registry.Starter   = (*InjectNode)(nil)
	_ registry.Closeable = (*InjectNode)(nil)
)

// injectValueTypes are the types an inject property can take: every value
// type but msg (there is no message to read).
var injectValueTypes = []string{
	registry.TypedString, registry.TypedNumber, registry.TypedBool, registry.TypedJSON, registry.TypedBin,
	registry.TypedDate, registry.TypedJSONata, registry.TypedEnv, registry.TypedFlow, registry.TypedGlobal,
}

func init() {
	repeatIs := func(modes ...string) *registry.Condition {
		return &registry.Condition{Property: "repeat", Values: modes}
	}
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("inject", func() registry.Node {
		return NewInjectNode()
	}, registry.NodeMetadata{
		ID:          "inject",
		Type:        "inject",
		Name:        "Inject",
		Description: "Injects a message into a flow",
		Category:    "input",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Trigger input (optional)", Required: false},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Injected message", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"payload": {
					Type:        "object",
					Description: "The data to inject",
					Default:     map[string]interface{}{"payload": ""},
					Label:       "Message",
					Order:       1,
					Widget:      registry.WidgetJSON,
				},
				"props": {
					Type:        "array",
					Description: `Message properties set each time the node fires, [{"property":"payload","value":{"type":"date","value":""}}]`,
					Default:     []interface{}{},
					Label:       "Properties",
					Order:       2,
					Widget:      registry.WidgetList,
					Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"property": {
								Type:    "string",
								Default: "payload",
								Label:   "msg.",
								Order:   1,
								Widget:  registry.WidgetText,
							},
							"value": {
								Type:       "object",
								Default:    map[string]interface{}{"type": "date", "value": ""},
								Label:      "Value",
								Order:      2,
								Widget:     registry.WidgetTypedInput,
								TypedInput: &registry.TypedInputOptions{Types: injectValueTypes, Default: "str"},
							},
						},
						Required: []string{"property", "value"},
					},
				},
				"topic": {
					Type:        "string",
					Description: "Optional topic for the message",
					Default:     "",
					Label:       "Topic",
					Order:       3,
					Widget:      registry.WidgetText,
				},
				"repeat": {
					Type:        "string",
					Description: "When to inject automatically",
					Default:     RepeatInterval,
					Enum:        []string{RepeatNone, RepeatInterval, RepeatTime, RepeatBetween, RepeatCron},
					Options: []registry.Option{
						{Value: RepeatNone, Label: "none"},
						{Value: RepeatInterval, Label: "interval"},
						{Value: RepeatTime, Label: "at a specific time"},
						{Value: RepeatBetween, Label: "interval between times"},
						{Value: RepeatCron, Label: "cron expression"},
					},
					Label:  "Repeat",
					Order:  4,
					Widget: registry.WidgetSelect,
				},
				"interval": {
					Type:        "number",
					Description: "Time between injections in ms (0 = never)",
					Default:     0,
					Min:         base.FloatPtr(0),
					Label:       "Every",
					Order:       5,
					Widget:      registry.WidgetDuration,
					Unit:        "ms",
					VisibleWhen: repeatIs(RepeatInterval),
				},
				"at": {
					Type:        "string",
					Description: "Time of day, HH:MM (server time zone)",
					Default:     "12:00",
					Pattern:     `^([01]?\d|2[0-3]):[0-5]\d$`,
					Placeholder: "HH:MM",
					Label:       "At",
					Order:       6,
					Widget:      registry.WidgetTime,
					VisibleWhen: repeatIs(RepeatTime),
				},
				"betweenEvery": {
					Type:        "number",
					Description: "Minutes between injections",
					Default:     5,
					Min:         base.FloatPtr(1),
					Max:         base.FloatPtr(59),
					Label:       "Every (minutes)",
					Order:       7,
					Widget:      registry.WidgetNumber,
					VisibleWhen: repeatIs(RepeatBetween),
				},
				"betweenStart": {
					Type:        "number",
					Description: "First hour (0-23)",
					Default:     8,
					Min:         base.FloatPtr(0),
					Max:         base.FloatPtr(23),
					Label:       "From hour",
					Order:       8,
					Widget:      registry.WidgetNumber,
					VisibleWhen: repeatIs(RepeatBetween),
				},
				"betweenEnd": {
					Type:        "number",
					Description: "End hour, exclusive (1-24)",
					Default:     18,
					Min:         base.FloatPtr(0),
					Max:         base.FloatPtr(24),
					Label:       "Until hour",
					Order:       9,
					Widget:      registry.WidgetNumber,
					VisibleWhen: repeatIs(RepeatBetween),
				},
				"days": {
					Type:        "string",
					Description: "Weekdays (server time zone)",
					Default:     "*",
					Pattern:     `^(\*|[0-7](-[0-7])?(,[0-7](-[0-7])?)*)$`,
					Placeholder: "*",
					Label:       "On days",
					Order:       10,
					Widget:      registry.WidgetWeekdays,
					VisibleWhen: repeatIs(RepeatTime, RepeatBetween),
				},
				"crontab": {
					Type:        "string",
					Description: "Cron expression as in Node-RED (cronosjs): [second] minute hour day-of-month month day-of-week [year], with L, W, # and @daily etc.",
					Default:     "",
					Placeholder: "*/5 * * * *",
					Label:       "Cron",
					Order:       11,
					Widget:      registry.WidgetText,
					VisibleWhen: repeatIs(RepeatCron),
				},
				"injectOnce": {
					Type:        "boolean",
					Description: "Inject once when the flow is deployed",
					Default:     false,
					Label:       "Inject once after deploy",
					Order:       12,
					Widget:      registry.WidgetBoolean,
				},
				"onceDelay": {
					Type:        "number",
					Description: "Delay before the first injection after deploy",
					Default:     0,
					Min:         base.FloatPtr(0),
					Label:       "after",
					Order:       13,
					Widget:      registry.WidgetDuration,
					Unit:        "ms",
					VisibleWhen: &registry.Condition{Property: "injectOnce", Values: []string{"true"}},
				},
			},
		},
		Help: "**Starts a flow by hand or on a schedule.** Click the button on the node to inject the message now. " +
			"*Repeat* injects automatically: on an *interval*, *at a specific time* on chosen weekdays, every few minutes *between* two hours, " +
			"or on a *cron* expression (`minute hour day month weekday`, optionally with a leading seconds field). " +
			"Times use the server's time zone. The message is given as JSON, e.g. `{\"payload\": \"tick\"}`.",
		Icon: "circle-play",
		Tags: []string{"input", "inject", "trigger", "cron", "schedule"},
	})
	if err != nil {
		panic(err)
	}
}
