// Package aggregate provides the node that makes one value of many: the
// average, the maximum, the sum and others over a time or a number of values.
package aggregate

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// The windows.
const (
	windowTime      = "time"      // one after the other, by the clock
	windowCount     = "count"     // one after the other, of so many values
	windowLastTime  = "lastTime"  // with every value: the newest so long
	windowLastCount = "lastCount" // with every value: the newest so many
)

const (
	maxTopics = 1000
	maxNames  = 200
	// maxValues is how many single values the node holds.
	maxValues = 100_000
	// maxRolling is how many values a rolling window has, since all of them
	// are looked at again with every new one.
	maxRolling = 10_000
	// ahead is how far clocks may differ: a value from further in the future
	// would close windows that others still belong to.
	ahead = time.Minute
	// keepEvery is how much a crash can lose.
	keepEvery = 10 * time.Second
	stateKey  = "windows"
)

// window collects the values of one topic.
type window struct {
	Start time.Time `json:"start"` // time windows: its begin; others: the first value
	End   time.Time `json:"end"`   // time windows: its end; others: the last value
	// Closed is the end of the last window that was sent.
	Closed time.Time          `json:"closed"`
	Count  int                `json:"count"` // messages
	Series map[string]*series `json:"series,omitempty"`
	// Recent are the messages of a rolling window.
	Recent []sample `json:"recent,omitempty"`

	latest registry.Msg
	heard  time.Time // when the last value came, by the clock of the server
}

type sample struct {
	At     time.Time          `json:"at"`
	Values map[string]float64 `json:"values"`
}

// state is what the node keeps in its context.
type state struct {
	// For are the settings it was collected with; with others it is useless.
	For     string             `json:"for"`
	Windows map[string]*window `json:"windows"`
}

// Node aggregates Value. Every msg.topic has a window of its own.
type Node struct {
	Value      typedvalue.Value
	Window     string
	Length     time.Duration
	Count      int
	Result     string
	Percentile float64
	Late       time.Duration
	Store      string

	mu       sync.Mutex
	rt       *registry.NodeRuntime
	windows  map[string]*window
	held     int // single values
	dirty    bool
	wake     chan struct{}
	now      func() time.Time
	location *time.Location
}

func (n *Node) rolling() bool { return n.Window == windowLastTime || n.Window == windowLastCount }

func (n *Node) settings() string {
	return fmt.Sprint(n.Window, " ", n.Length, " ", n.Count, " ", needsValues(n.Result))
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

// Open implements registry.Opener: it goes on with the windows from before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	var kept state
	if !base.LoadState(n.store(), stateKey, &kept) || kept.For != n.settings() {
		return nil
	}
	for topic, w := range kept.Windows {
		if w == nil {
			continue
		}
		if w.Series == nil {
			w.Series = map[string]*series{}
		}
		n.windows[topic] = w
		n.held += w.held()
	}
	return nil
}

func (w *window) held() int {
	count := 0
	for _, s := range w.Series {
		count += len(s.Values)
	}
	for _, r := range w.Recent {
		count += len(r.Values)
	}
	return count
}

// Start implements registry.Starter: it sends the windows whose time is over
// and keeps the state.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	defer func() {
		n.mu.Lock()
		n.keep()
		n.mu.Unlock()
	}()
	ticker := time.NewTicker(keepEvery)
	defer ticker.Stop()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		n.mu.Lock()
		now, next := n.now(), time.Time{}
		var send []registry.Msg
		if n.Window == windowTime {
			for _, topic := range slices.Sorted(maps.Keys(n.windows)) {
				w := n.windows[topic]
				if w.Count == 0 {
					continue
				}
				if due := n.due(w); !due.After(now) {
					send = append(send, n.close(topic, w))
				} else if next.IsZero() || due.Before(next) {
					next = due
				}
			}
		}
		n.mu.Unlock()
		for _, msg := range send {
			_ = registry.SendWait(ctx, out, 0, msg) // a loss is counted, otherwise the flow stops
		}
		wait := time.Hour
		if !next.IsZero() {
			wait = max(0, next.Sub(now))
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case <-n.wake:
		case <-ticker.C:
			n.mu.Lock()
			n.keep()
			n.mu.Unlock()
		}
	}
}

// Close keeps what came after Start returned.
func (n *Node) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.keep()
	return nil
}

// due is when a window is sent without a value that belongs to a later one.
// While old values come in, from a queue after an outage, it waits for more.
func (n *Node) due(w *window) time.Time {
	due := w.End
	if w.heard.After(due) {
		due = w.heard
	}
	return due.Add(n.Late)
}

func (n *Node) keep() {
	if !n.dirty {
		return
	}
	n.dirty = false
	base.KeepState(n.store(), stateKey, state{For: n.settings(), Windows: n.windows})
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	topic, _ := msg["topic"].(string)
	if reset, ok := msg["reset"]; ok && reset != nil && reset != false {
		n.forget(topic)
		return nil
	}
	raw, err := n.Value.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		return fmt.Errorf("aggregate: %w", err)
	}
	values, err := numbers(raw)
	if err != nil {
		return err
	}
	now := n.now()
	at, err := base.ReadingTime(msg, now)
	if err != nil {
		return fmt.Errorf("aggregate: %w", err)
	}
	if at.After(now.Add(ahead)) {
		return fmt.Errorf("aggregate: the value is from the future (%s)", at.UTC().Format(time.RFC3339))
	}

	n.mu.Lock()
	send, err := n.take(topic, values, at.In(n.location), now, msg)
	n.mu.Unlock()
	for _, m := range send {
		out.Send(0, m)
	}
	return err
}

// numbers are the values of a message: "" for a number, otherwise the
// numbers of an object by their names.
func numbers(raw any) (map[string]float64, error) {
	if f, ok := base.ToReading(raw); ok {
		return map[string]float64{"": f}, nil
	}
	object, _ := raw.(map[string]any)
	values := map[string]float64{}
	for name, v := range object {
		if _, isText := v.(string); isText {
			continue
		}
		if f, ok := base.ToReading(v); ok {
			values[name] = f
		}
	}
	switch {
	case len(values) == 0:
		return nil, fmt.Errorf("aggregate: the value is neither a number nor an object with numbers: %s", base.Quoted(raw))
	case len(values) > maxNames:
		return nil, fmt.Errorf("aggregate: more than %d values in one message", maxNames)
	}
	return values, nil
}

// take adds values and returns what is complete now. It needs n.mu.
func (n *Node) take(topic string, values map[string]float64, at, now time.Time, msg registry.Msg) ([]registry.Msg, error) {
	w := n.windows[topic]
	if w == nil {
		if len(n.windows) >= maxTopics {
			return nil, fmt.Errorf("aggregate: %d topics are open already", maxTopics)
		}
		w = &window{Series: map[string]*series{}}
	}
	if n.rolling() {
		return n.roll(topic, w, values, at, msg)
	}

	var send []registry.Msg
	if n.Window == windowTime {
		start, end := span(at, n.Length)
		if start.Before(w.Closed) || w.Count > 0 && start.Before(w.Start) {
			return nil, fmt.Errorf("aggregate: the value of %s is late, its window was sent already", at.UTC().Format(time.RFC3339))
		}
		if w.Count > 0 && start.After(w.Start) {
			send = append(send, n.close(topic, w))
		}
		w.Start, w.End = start, end
	} else {
		if w.Count == 0 {
			w.Start = at
		}
		w.End = at
	}

	single := needsValues(n.Result)
	if single && n.held+len(values) > maxValues {
		return send, fmt.Errorf("aggregate: this result needs every single value, and the node holds %d already", n.held)
	}
	for name, v := range values {
		s := w.Series[name]
		if s == nil {
			if len(w.Series) >= maxNames {
				return send, fmt.Errorf("aggregate: more than %d different names", maxNames)
			}
			s = &series{}
			w.Series[name] = s
		}
		s.add(v, single)
		if single {
			n.held++
		}
	}
	w.Count++
	w.latest, w.heard = msg, now
	n.windows[topic], n.dirty = w, true
	if n.Window == windowCount && w.Count >= n.Count {
		send = append(send, n.close(topic, w))
	}
	if w.Count == 1 { // the loop has to know about the new window
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
	return send, nil
}

// roll adds values to a rolling window and returns its result.
func (n *Node) roll(topic string, w *window, values map[string]float64, at time.Time, msg registry.Msg) ([]registry.Msg, error) {
	recent := w.Recent
	if len(recent) > 0 && at.Before(recent[len(recent)-1].At) {
		return nil, fmt.Errorf("aggregate: the value of %s is older than the one before", at.UTC().Format(time.RFC3339))
	}
	drop := 0
	if n.Window == windowLastCount {
		drop = max(0, len(recent)+1-n.Count)
	} else {
		for drop < len(recent) && !recent[drop].At.After(at.Add(-n.Length)) {
			drop++
		}
	}
	freed := 0
	for _, r := range recent[:drop] {
		freed += len(r.Values)
	}
	if len(recent)-drop >= maxRolling || n.held-freed+len(values) > maxValues {
		return nil, fmt.Errorf("aggregate: the rolling window has too many values, %d already", len(recent))
	}
	n.held += len(values) - freed
	w.Recent = append(slices.Clone(recent[drop:]), sample{at, values})
	n.windows[topic], n.dirty = w, true

	sum := &window{Start: w.Recent[0].At, End: at, Count: len(w.Recent), Series: map[string]*series{}, latest: msg}
	for _, r := range w.Recent {
		for name, v := range r.Values {
			s := sum.Series[name]
			if s == nil {
				s = &series{}
				sum.Series[name] = s
			}
			s.add(v, needsValues(n.Result))
		}
	}
	return []registry.Msg{n.message(topic, sum)}, nil
}

// close returns the message for a window and empties it.
func (n *Node) close(topic string, w *window) registry.Msg {
	msg := n.message(topic, w)
	n.held -= w.held()
	next := &window{Series: map[string]*series{}}
	if n.Window == windowTime {
		next.Closed = w.End
	}
	*w = *next
	n.dirty = true
	return msg
}

func (n *Node) message(topic string, w *window) registry.Msg {
	msg := w.latest
	if msg == nil { // from before a restart
		msg = registry.Msg{}
	}
	if topic != "" {
		msg["topic"] = topic
	}
	if s, single := w.Series[""]; single && len(w.Series) == 1 {
		msg["payload"] = n.results(s)
	} else {
		payload := map[string]any{}
		for name, s := range w.Series {
			if name == "" {
				name = "value"
			}
			if several, ok := n.results(s).(map[string]any); ok {
				for fn, v := range several {
					payload[name+"_"+fn] = v
				}
			} else {
				payload[name] = n.results(s)
			}
		}
		msg["payload"] = payload
	}
	if n.Window == windowTime {
		// So that the next node takes the result for this window.
		msg["timestamp"] = float64(w.Start.UnixMilli())
	}
	msg["aggregate"] = map[string]any{"result": n.Result, "count": w.Count, "start": stamp(w.Start), "end": stamp(w.End)}
	return msg
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (n *Node) results(s *series) any {
	if n.Result != fnAll {
		return s.result(n.Result, n.Percentile)
	}
	several := map[string]any{}
	for _, fn := range all {
		several[fn] = s.result(fn, 0)
	}
	return several
}

// forget drops the window of a topic, or without one all.
func (n *Node) forget(topic string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for t, w := range n.windows {
		if topic == "" || t == topic {
			n.held -= w.held()
			delete(n.windows, t)
			n.dirty = true
		}
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Value = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}
	if raw, ok := config["value"]; ok {
		n.Value = base.ParseValue(raw)
	}
	n.Store = strings.TrimSpace(c.String("store", ""))
	n.Window = c.String("window", windowTime)
	n.Result = c.String("result", fnAvg)
	n.windows, n.wake = map[string]*window{}, make(chan struct{}, 1)
	if n.now == nil {
		n.now = time.Now
	}
	if n.location == nil {
		n.location = time.Local
	}
	seconds := func(key string, def float64) (time.Duration, error) {
		f := c.Float(key, def)
		if !(f >= 0 && f <= 24*3600) {
			return 0, fmt.Errorf("aggregate: a time must be at most 24 hours")
		}
		return time.Duration(math.Round(f*1000)) * time.Millisecond, nil
	}
	var err error
	if n.Length, err = seconds("length", 900); err != nil {
		return err
	}
	if n.Late, err = seconds("late", 2); err != nil {
		return err
	}
	n.Count = c.Int("count", 10)
	switch n.Window {
	case windowTime, windowLastTime:
		n.Count = 0
		if n.Length < 100*time.Millisecond {
			return fmt.Errorf("aggregate: a window must be at least 0.1 seconds long")
		}
		if n.Window == windowTime && n.Length > time.Hour && n.Length%time.Second != 0 {
			return fmt.Errorf("aggregate: a window of more than an hour must have whole seconds")
		}
	case windowCount, windowLastCount:
		n.Length = 0
		if n.Count < 1 || n.Window == windowLastCount && n.Count > maxRolling {
			return fmt.Errorf("aggregate: the number of values must be from 1 to %d", maxRolling)
		}
	default:
		return fmt.Errorf("aggregate: unknown window %q", n.Window)
	}
	if n.Result != fnAll && n.Result != fnRange && !needsValues(n.Result) && !slices.Contains(all, n.Result) {
		return fmt.Errorf("aggregate: unknown result %q", n.Result)
	}
	n.Percentile = c.Float("percentile", 95)
	if !(n.Percentile >= 0 && n.Percentile <= 100) {
		return fmt.Errorf("aggregate: a percentile is from 0 to 100")
	}
	return nil
}
