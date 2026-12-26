package extension

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// closeTimeout bounds how long an undeploy waits until the extension has
// closed a node (and with it a port or connection a redeploy needs again).
const closeTimeout = 5 * time.Second

// instance is one deployed node whose work happens in the extension.
type instance struct {
	ext    *Extension
	typ    string
	key    uint64
	config map[string]any

	open     sync.Once
	rt       *registry.NodeRuntime
	refs     refTable
	closed   chan struct{}
	closeAck sync.Once

	mu      sync.Mutex
	pending map[uint64]chan error
}

// inputInstance is an instance of a type with an input port.
type inputInstance struct{ *instance }

// SetConfig implements registry.Node. The extension checks the
// configuration when it opens the node and reports problems as errors.
func (n *instance) SetConfig(config map[string]any) error {
	n.config = config
	return nil
}

// ensureOpen opens the node in the extension; Start and the first Receive
// may come in any order.
func (n *instance) ensureOpen(ctx context.Context) {
	n.open.Do(func() {
		n.rt, _ = registry.RuntimeFromContext(ctx)
		n.ext.add(n)
	})
}

func (n *instance) openFrame() frame {
	f := frame{Type: "open", Node: n.key, NodeType: n.typ, Config: n.config}
	if n.rt != nil {
		f.ID, f.Flow, f.Name = n.rt.NodeID, n.rt.FlowID, n.rt.NodeName
	}
	return f
}

// Start implements registry.Starter.
func (n *instance) Start(ctx context.Context, _ registry.Output) error {
	n.ensureOpen(ctx)
	<-ctx.Done()
	return nil
}

// Close implements registry.Closeable.
func (n *instance) Close() error {
	opened := true
	n.open.Do(func() { opened = false })
	if !opened {
		return nil
	}
	proc := n.ext.current()
	if proc != nil {
		proc.send(frame{Type: "close", Node: n.key})
		timer := time.NewTimer(closeTimeout)
		defer timer.Stop()
		select {
		case <-n.closed:
		case <-proc.done:
		case <-timer.C:
		}
	}
	n.ext.remove(n)
	return nil
}

// Receive implements registry.InputNode. It hands the message over and
// waits until the extension is done with it, so the flow's limit on
// concurrent executions and the node timeout hold for extensions too.
func (n *inputInstance) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	n.ensureOpen(ctx)
	proc := n.ext.current()
	if proc == nil {
		return stoppedError(n.ext.cfg.Name)
	}
	seq := n.ext.nextSeq.Add(1)
	result := make(chan error, 1)
	n.mu.Lock()
	if n.pending == nil {
		n.pending = map[uint64]chan error{}
	}
	n.pending[seq] = result
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pending, seq)
		n.mu.Unlock()
	}()

	encoded, _ := encode(map[string]any(msg), &n.refs).(map[string]any)
	proc.send(frame{Type: "input", Node: n.key, Seq: seq, Msg: encoded})
	// The extension gets the messages in order and decides itself what to do
	// at the same time, as in Node-RED.
	registry.AllowNext(ctx)
	select {
	case err := <-result:
		return err
	case <-proc.done:
		return stoppedError(n.ext.cfg.Name)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// handle takes a frame the extension sent for this node.
func (n *instance) handle(f frame) {
	message := func() registry.Msg {
		if f.Msg == nil {
			return nil
		}
		m, _ := decode(map[string]any(f.Msg), &n.refs).(map[string]any)
		return m
	}
	switch f.Type {
	case "send":
		if m := message(); m != nil {
			n.rt.Send(f.Port, m)
		}
	case "done":
		n.mu.Lock()
		result := n.pending[f.Seq]
		delete(n.pending, f.Seq)
		n.mu.Unlock()
		if result == nil {
			return // timed out
		}
		if f.Error != "" {
			result <- errors.New(f.Error)
		} else {
			result <- nil
		}
	case "error":
		n.rt.Error(errors.New(f.Error), message())
	case "status":
		n.rt.Status(registry.Status{Fill: f.Fill, Shape: f.Shape, Text: f.Text})
	case "log":
		n.rt.Debug(registry.DebugOutput{Payload: f.Text, Level: f.Level})
	case "closed":
		n.closeAck.Do(func() { close(n.closed) })
	}
}
