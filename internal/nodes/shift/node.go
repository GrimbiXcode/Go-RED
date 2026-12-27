// Package shift provides the node that says to which shift and day of a work
// calendar a message belongs.
package shift

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/workcalendar"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	portDuring = iota
	portOutside
)

// Node is a shift node.
type Node struct {
	calendar string
	now      func() time.Time
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	calendar, err := workcalendar.Find(rt, n.calendar)
	if err != nil {
		return fmt.Errorf("shift: %w", err)
	}
	t, err := base.ReadingTime(msg, n.now())
	if err != nil {
		return fmt.Errorf("shift: %w", err)
	}
	name, _ := calendar.Holiday(t)
	msg["calendar"] = map[string]any{"day": t.In(calendar.Location()).Format(time.DateOnly), "workday": calendar.Workday(t), "holiday": name}
	s, ok := calendar.ShiftAt(t)
	if !ok {
		delete(msg, "shift")
		out.Send(portOutside, msg)
		return nil
	}
	msg["shift"] = s.Map()
	out.Send(portDuring, msg)
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if n.calendar = base.Config(config).String("calendar", ""); n.calendar == "" {
		return errors.New("shift: choose a work calendar")
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("shift", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "shift",
		Type:        "shift",
		Name:        "Shift",
		Description: "Says to which shift a message belongs",
		Category:    "function",
		Icon:        "calendar-clock",
		Tags:        []string{"function", "shift", "calendar", "holiday", "time"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message; msg.timestamp counts if there is one", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "During a shift", Description: "With msg.shift", Required: true},
			{ID: "outside", Name: "Outside", Description: "Messages between the shifts"},
		},
		ConfigSchema: registry.Schema{Required: []string{"calendar"}, Properties: map[string]registry.Property{"calendar": workcalendar.Property(1)}},
		Help: "**To which shift does this belong?** The `work-calendar` decides, by the time in `msg.timestamp` or else now.\n\n" +
			"During a shift the message leaves at the first output with `msg.shift`: `name`, `start` and `end` in ms, and `day`, the day on which the shift began, such as `2027-01-04`. With it, values of a night shift can be put together although a day ended meanwhile.\n\n" +
			"Between the shifts it leaves at the second output. Connect both if everything should go on.\n\n" +
			"`msg.calendar` has the `day` of the calendar, whether it is a `workday`, and the name of a `holiday`.",
	})
	if err != nil {
		panic(err)
	}
}
