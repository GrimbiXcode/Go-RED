package extension

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Config describes one extension.
type Config struct {
	// Name appears in logs and errors.
	Name string `yaml:"name"`
	// Command is the program and its arguments; it runs without a shell.
	Command []string `yaml:"command"`
	// Dir is the working directory (empty: the server's).
	Dir string `yaml:"dir"`
	// Env adds environment variables. The process gets the server's
	// environment without its GORED_* settings.
	Env map[string]string `yaml:"env"`
}

// Check reports what makes c unusable.
func (c Config) Check() error {
	if c.Name == "" {
		return errors.New("extension without a name")
	}
	if len(c.Command) == 0 || c.Command[0] == "" {
		return fmt.Errorf("extension %s: no command", c.Name)
	}
	return nil
}

// Restart delays after a crash; a run longer than stableAfter starts over
// with the first.
const (
	firstDelay  = time.Second
	maxDelay    = 30 * time.Second
	stableAfter = time.Minute
)

// Extension is a running extension and its deployed nodes.
type Extension struct {
	cfg   Config
	types map[string]bool

	nextNode atomic.Uint64
	nextSeq  atomic.Uint64

	mu    sync.Mutex
	proc  *process // nil while the process is down
	nodes map[uint64]*instance

	hello    chan frame
	stopping chan struct{}
	stopOnce sync.Once
	finished chan struct{}
}

// Start launches the extension, waits for its node types and registers
// them. A type that is invalid or already registered is skipped with a
// warning; if none is left, or the extension does not answer, it is stopped
// and Start fails.
func Start(cfg Config, reg *registry.NodeRegistry) (*Extension, error) {
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	x := &Extension{
		cfg: cfg, types: map[string]bool{}, nodes: map[uint64]*instance{},
		hello: make(chan frame, 1), stopping: make(chan struct{}), finished: make(chan struct{}),
	}
	proc, hello, err := x.launch()
	if err != nil {
		return nil, fmt.Errorf("extension %s: %w", cfg.Name, err)
	}
	for _, meta := range hello.Nodes {
		if err := x.register(reg, meta); err != nil {
			slog.Warn("node type of an extension was skipped", "extension", cfg.Name, "type", meta.Type, "err", err)
		}
	}
	if len(x.types) == 0 {
		proc.stop()
		return nil, fmt.Errorf("extension %s offers no usable node type", cfg.Name)
	}
	x.attach(proc)
	go x.supervise(proc)
	return x, nil
}

// Types returns how many node types the extension provides.
func (x *Extension) Types() int { return len(x.types) }

// Close stops the process. Call it after the engine stopped.
func (x *Extension) Close() {
	x.stopOnce.Do(func() { close(x.stopping) })
	<-x.finished
}

// launch starts the process and waits for its hello.
func (x *Extension) launch() (*process, frame, error) {
	select {
	case <-x.hello: // left over from a run that was given up
	default:
	}
	proc, err := launch(x.cfg, x.handle)
	if err != nil {
		return nil, frame{}, err
	}
	timer := time.NewTimer(helloTimeout)
	defer timer.Stop()
	select {
	case hello := <-x.hello:
		if hello.Protocol != ProtocolVersion {
			proc.stop()
			return nil, frame{}, fmt.Errorf("speaks protocol %d, this server %d", hello.Protocol, ProtocolVersion)
		}
		return proc, hello, nil
	case <-proc.done:
		return nil, frame{}, errors.New("ended before it named its node types")
	case <-timer.C:
		proc.stop()
		return nil, frame{}, errors.New("did not name its node types in time")
	case <-x.stopping:
		proc.stop()
		return nil, frame{}, errors.New("stopped")
	}
}

func (x *Extension) register(reg *registry.NodeRegistry, meta registry.NodeMetadata) error {
	if err := meta.Check(); err != nil {
		return err
	}
	meta.ID = meta.Type
	if meta.Name == "" {
		meta.Name = meta.Type
	}
	if meta.Category == "" {
		meta.Category = "custom"
	}
	// Port IDs are the server's: the ones the Node-RED import gives wires.
	meta.Inputs = append([]registry.Port{}, meta.Inputs...)
	if len(meta.Inputs) > 1 {
		return errors.New("a node has at most one input")
	}
	for i := range meta.Inputs {
		meta.Inputs[i].ID = "input"
	}
	meta.Outputs = append([]registry.Port{}, meta.Outputs...)
	for i := range meta.Outputs {
		meta.Outputs[i].ID = "output"
		if i > 0 {
			meta.Outputs[i].ID = strconv.Itoa(i)
		}
	}
	hasInput := len(meta.Inputs) > 0
	err := reg.RegisterFactory(meta.Type, func() registry.Node {
		inst := &instance{ext: x, typ: meta.Type, key: x.nextNode.Add(1), closed: make(chan struct{})}
		if hasInput {
			return &inputInstance{inst}
		}
		return inst
	}, meta)
	if err == nil {
		x.types[meta.Type] = true
	}
	return err
}

// attach makes proc the current process and opens every deployed node in it.
func (x *Extension) attach(proc *process) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.proc = proc
	for _, inst := range x.nodes {
		proc.send(inst.openFrame())
		inst.rt.Status(registry.Status{})
	}
}

// supervise restarts the process whenever it ends, until Close.
func (x *Extension) supervise(proc *process) {
	defer close(x.finished)
	delay := firstDelay
	for {
		started := time.Now()
		select {
		case <-x.stopping:
			proc.stop()
			return
		case <-proc.done:
		}
		x.detach()
		if time.Since(started) > stableAfter {
			delay = firstDelay
		}
		for {
			slog.Warn("extension ended, starting it again", "extension", x.cfg.Name, "in", delay)
			select {
			case <-x.stopping:
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, maxDelay)
			next, _, err := x.launch()
			if err != nil {
				slog.Error("extension did not start", "extension", x.cfg.Name, "err", err)
				continue
			}
			proc = next
			x.attach(proc)
			break
		}
	}
}

func (x *Extension) detach() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.proc = nil
	for _, inst := range x.nodes {
		inst.rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "extension stopped"})
	}
}

// add registers a deployed instance and opens it.
func (x *Extension) add(inst *instance) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.nodes[inst.key] = inst
	if x.proc != nil {
		x.proc.send(inst.openFrame())
	} else {
		inst.rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "extension stopped"})
	}
}

// remove forgets inst and returns the process it was open in.
func (x *Extension) remove(inst *instance) *process {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.nodes, inst.key)
	return x.proc
}

func (x *Extension) current() *process {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.proc
}

// handle is called for every frame from the process, in order.
func (x *Extension) handle(p *process, f frame) {
	if f.Type == "hello" {
		select {
		case x.hello <- f:
		default:
		}
		return
	}
	x.mu.Lock()
	inst := x.nodes[f.Node]
	x.mu.Unlock()
	if inst == nil {
		return // undeployed meanwhile
	}
	inst.handle(f)
}
