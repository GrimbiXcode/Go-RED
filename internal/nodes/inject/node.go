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
func (n *InjectNode) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	if msg != nil {
		n.mu.Lock()
		n.lastPayload = msg
		n.mu.Unlock()
	}
	out.Send(0, n.injectPayload())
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
		out.Send(0, n.configuredPayload())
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
		out.Send(0, n.configuredPayload())
	}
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

// configuredPayload returns a fresh copy of the configured payload (plus
// topic), so downstream nodes mutating the message never touch the config.
func (n *InjectNode) configuredPayload() registry.Msg {
	return n.withTopic(registry.CloneMsg(n.config.Payload))
}

// injectPayload returns the payload for a manual injection: a copy of the
// last message handed to Receive, or of the configured payload.
func (n *InjectNode) injectPayload() registry.Msg {
	n.mu.Lock()
	source := n.config.Payload
	if n.lastPayload != nil {
		source = n.lastPayload
	}
	payload := registry.CloneMsg(source)
	n.mu.Unlock()
	return n.withTopic(payload)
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

// SetConfig implements registry.Node.
func (n *InjectNode) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	if payload, ok := config["payload"].(map[string]interface{}); ok {
		n.config.Payload = payload
	}
	n.config.Topic = c.String("topic", n.config.Topic)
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
				"topic": {
					Type:        "string",
					Description: "Optional topic for the message",
					Default:     "",
					Label:       "Topic",
					Order:       2,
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
					Order:  3,
					Widget: registry.WidgetSelect,
				},
				"interval": {
					Type:        "number",
					Description: "Time between injections in ms (0 = never)",
					Default:     0,
					Min:         base.FloatPtr(0),
					Label:       "Every",
					Order:       4,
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
					Order:       5,
					Widget:      registry.WidgetText,
					VisibleWhen: repeatIs(RepeatTime),
				},
				"betweenEvery": {
					Type:        "number",
					Description: "Minutes between injections",
					Default:     5,
					Min:         base.FloatPtr(1),
					Max:         base.FloatPtr(59),
					Label:       "Every (minutes)",
					Order:       6,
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
					Order:       7,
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
					Order:       8,
					Widget:      registry.WidgetNumber,
					VisibleWhen: repeatIs(RepeatBetween),
				},
				"days": {
					Type:        "string",
					Description: "Weekdays as a cron list: * every day, 1-5 Monday to Friday, 0,6 the weekend (0 = Sunday)",
					Default:     "*",
					Pattern:     `^(\*|[0-7](-[0-7])?(,[0-7](-[0-7])?)*)$`,
					Placeholder: "*",
					Label:       "On days",
					Order:       9,
					Widget:      registry.WidgetText,
					VisibleWhen: repeatIs(RepeatTime, RepeatBetween),
				},
				"crontab": {
					Type:        "string",
					Description: "Cron expression: [second] minute hour day-of-month month day-of-week",
					Default:     "",
					Placeholder: "*/5 * * * *",
					Label:       "Cron",
					Order:       10,
					Widget:      registry.WidgetText,
					VisibleWhen: repeatIs(RepeatCron),
				},
				"injectOnce": {
					Type:        "boolean",
					Description: "Inject once when the flow is deployed",
					Default:     false,
					Label:       "Inject once after deploy",
					Order:       11,
					Widget:      registry.WidgetBoolean,
				},
				"onceDelay": {
					Type:        "number",
					Description: "Delay before the first injection after deploy",
					Default:     0,
					Min:         base.FloatPtr(0),
					Label:       "after",
					Order:       12,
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
