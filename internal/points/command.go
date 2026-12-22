package points

import (
	"math"
	"slices"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ListenPoint implements registry.PointSink: take gets every command of the
// point from now until detach is called.
func (m *Manager) ListenPoint(path string, src registry.PointSource, take func(registry.PointCommand) bool) (detach func()) {
	if ValidPath(path) != nil {
		return func() {}
	}
	l := &listener{src: src, take: take}
	e := m.find(path, true)
	e.mu.Lock()
	e.listeners = append(e.listeners, l)
	e.changed()
	e.mu.Unlock()
	return sync.OnceFunc(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		// A new slice: Operate may be walking over the old one.
		e.listeners = slices.DeleteFunc(slices.Clone(e.listeners), func(o *listener) bool { return o == l })
		e.changed()
	})
}

// Operate sends a command to the flows that listen to the point. The point
// keeps its value until the device reports the new one; only a point without
// feedback takes the value of the command. A command is never kept for
// later: without a listener it is refused.
//
// While a command is pending, the same one again is ErrPending, so two
// people (or a double tap) do not trigger a device twice. Another value
// replaces the pending one.
func (m *Manager) Operate(path string, value any, user string) (Point, error) {
	e := m.find(path, false)
	if e == nil {
		return Point{}, ErrNotFound
	}
	e.mu.Lock()
	c := e.def.Control
	if c == nil {
		e.mu.Unlock()
		return Point{}, ErrNoControl
	}
	value, err := c.accept(value)
	if err != nil {
		e.mu.Unlock()
		return Point{}, err
	}
	if len(e.listeners) == 0 {
		e.mu.Unlock()
		return Point{}, ErrNoListener
	}
	if e.cmd != nil && e.cmd.Status == CommandPending && e.cmd.Value == value {
		e.mu.Unlock()
		return Point{}, ErrPending
	}
	e.dropCommand(CommandReplaced)
	cmd := &Command{ID: m.lastCommand.Add(1), Value: value, User: user, At: m.now().UTC(), Status: CommandPending}
	// Pending before the flow gets it: the report may be faster than this
	// function.
	e.cmd, e.before = cmd, e.value
	e.timer = time.AfterFunc(c.Wait(), func() { e.expire(cmd) })
	listeners := e.listeners
	out := registry.PointCommand{ID: cmd.ID, Path: path, Name: e.def.Label(), Value: value, User: user, At: cmd.At}
	e.changed()
	e.mu.Unlock()

	taken := false
	for _, l := range listeners {
		if l.take(out) {
			taken = true
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	cmd.taken = taken
	if e.cmd == cmd {
		switch {
		case !taken:
			e.dropCommand(CommandUnconfirmed)
			e.changed()
		case c.NoFeedback:
			e.timer.Stop()
			cmd.Status = CommandSent
			if c.Kind != ControlButton {
				// The definition may have changed meanwhile, then e.cmd
				// would not be cmd any more.
				e.value, e.shows, e.updated, e.source = value, e.def.Kind, m.now().UTC(), listeners[0].src
				e.record()
			}
			e.changed()
		}
	}
	if !taken {
		return Point{}, ErrNoListener
	}
	// Not e.log: another command may have replaced this one already.
	if m.history != nil {
		m.history.Log(cmd.logged(path))
	}
	return e.snapshot(), nil
}

// expire ends the wait for a report.
func (e *entry) expire(cmd *Command) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cmd == cmd && cmd.Status == CommandPending {
		cmd.Status = CommandUnconfirmed
		e.log()
		e.changed()
	}
}

// dropCommand forgets the command; one that still waits ends with status.
// The caller holds e.mu.
func (e *entry) dropCommand(status CommandStatus) {
	if e.cmd != nil && e.cmd.Status == CommandPending {
		e.cmd.Status = status
		e.log()
	}
	if e.timer != nil {
		e.timer.Stop()
	}
	e.cmd, e.before, e.timer = nil, nil, nil
}

// confirm looks whether the value that was just written is what the last
// command asked for. A late report still counts, so that a slow device is
// not called unconfirmed for good. The caller holds e.mu.
func (e *entry) confirm() {
	if e.cmd == nil || (e.cmd.Status != CommandPending && e.cmd.Status != CommandUnconfirmed) {
		return
	}
	if e.def.Control.reached(e.cmd.Value, e.before, e.value) {
		e.timer.Stop()
		e.cmd.Status = CommandConfirmed
		e.log()
	}
}

// reached reports whether value fulfils a command for target. A slider
// allows for a device that rounds to its own steps. A button has no target:
// it is confirmed when the point changes.
func (c *Control) reached(target, before, value any) bool {
	if c.Kind == ControlButton {
		return value != before
	}
	a, ok1 := target.(float64)
	b, ok2 := value.(float64)
	if ok1 && ok2 {
		return math.Abs(a-b) <= c.Step/2+1e-9*math.Max(1, math.Abs(a))
	}
	return target == value
}

// accept checks a value that somebody sent for the control.
func (c *Control) accept(value any) (any, error) {
	switch c.Kind {
	case ControlButton:
		return true, nil
	case ControlSwitch:
		if v, ok := value.(bool); ok {
			return v, nil
		}
	case ControlSlider:
		if v, ok := value.(float64); ok && v >= c.Min && v <= c.Max {
			return v, nil
		}
	case ControlSelect:
		if v, ok := value.(string); ok && slices.ContainsFunc(c.Options, func(o Option) bool { return o.Value == v }) {
			return v, nil
		}
	}
	return nil, ErrValue
}
