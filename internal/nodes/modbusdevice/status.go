package modbusdevice

import (
	"errors"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Reporter shows at a node how its requests go. Only changes are sent, since
// a node may read many times a second.
type Reporter struct {
	mu   sync.Mutex
	last registry.Status
	err  string
}

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	status := registry.Status{Fill: "green", Shape: "dot", Text: ok}
	text := ""
	if err != nil {
		text = err.Error()
		status = registry.Status{Fill: "red", Shape: "ring", Text: short(err)}
		if errors.Is(err, hostguard.ErrTargetNotReleased) {
			status = base.NotReleased
		}
	}
	r.mu.Lock()
	changed := status != r.last
	news = err != nil && text != r.err
	r.last, r.err = status, text
	r.mu.Unlock()
	if changed {
		rt.Status(status)
	}
	return news
}

func short(err error) string {
	var refused modbus.Exception
	switch {
	case errors.As(err, &refused):
		return refused.Error()
	case errors.Is(err, modbus.ErrNoAnswer):
		return "no answer"
	case errors.Is(err, modbus.ErrDamaged):
		return "damaged answer"
	case errors.Is(err, modbus.ErrNotConnected):
		return "not connected"
	}
	return "error"
}
