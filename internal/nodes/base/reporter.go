package base

import (
	"errors"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Reporter shows at a node how its work goes. Only changes are sent, since a
// node may work many times a second.
type Reporter struct {
	mu   sync.Mutex
	last registry.Status
	err  string
}

// Report shows ok, or short for err, at the node. It reports whether err is
// another one than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error, short string) (news bool) {
	status := registry.Status{Fill: "green", Shape: "dot", Text: ok}
	text := ""
	if err != nil {
		text = err.Error()
		status = registry.Status{Fill: "red", Shape: "ring", Text: short}
		if errors.Is(err, hostguard.ErrTargetNotReleased) {
			status = NotReleased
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
