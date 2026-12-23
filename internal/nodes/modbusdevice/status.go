package modbusdevice

import (
	"errors"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Reporter shows at a node how its requests go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	text := ""
	if err != nil {
		text = short(err)
	}
	return r.reporter.Report(rt, ok, err, text)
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
