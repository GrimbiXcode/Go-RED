// Package function provides the Function node: JavaScript (goja) that runs
// for every message, with Node-RED's function node API: msg, node.send,
// node.done, node.status, node.warn/error, context/flow/global, env,
// timers, several outputs and On Start / On Stop code.
//
// Each instance owns one JavaScript runtime. Like a Node-RED function node
// it runs one piece of code at a time (a message, a timer callback, On Start
// or On Stop), so state kept in closures and context needs no locking;
// different Function nodes run in parallel.
package function

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/dlclark/regexp2/v2"
	"github.com/dop251/goja"
	"golang.org/x/sync/semaphore"
)

// finalizeTimeout bounds the On Stop code when no timeout is configured,
// so a stuck finalizer cannot block an undeploy.
const finalizeTimeout = 10 * time.Second

// closeGrace is how long Close waits for code that is still running although
// it was interrupted.
const closeGrace = time.Second

// regexTimeout ends a regular expression that keeps backtracking. goja only
// interrupts between JavaScript instructions, not inside a match, and turns
// a match that timed out into "no match". The limit is therefore longer than
// the engine's timeout for a message: the interrupt is pending by the time
// the match ends, and the message fails instead of getting a wrong result.
const regexTimeout = time.Minute

func init() {
	// goja compiles expressions with lookaheads or back references with
	// regexp2 and offers no option of its own; the rest runs on Go's
	// regexp, which does not backtrack.
	regexp2.DefaultMatchTimeout = regexTimeout
}

// maxOutputs caps the outputs setting.
const maxOutputs = 64

var (
	awaitPattern = regexp.MustCompile(`\bawait\b`)
	promiseType  = reflect.TypeOf((*goja.Promise)(nil))
)

// Config is the Function node's configuration, Node-RED's func, outputs,
// initialize, finalize and timeout.
type Config struct {
	// Code runs for every message (Node-RED's func).
	Code string
	// Outputs is the number of output ports.
	Outputs int
	// Initialize runs once when the node starts (On Start).
	Initialize string
	// Finalize runs once when the node stops (On Stop).
	Finalize string
	// Timeout bounds every run of the code; 0 means only the engine's
	// per-execution timeout applies.
	Timeout time.Duration
	// UseMsg selects Node-RED semantics (true, the default). False is the
	// legacy Go-RED mode in which the code receives the message as input
	// and its return value becomes the message (see Receive).
	UseMsg bool
}

// Node is a configured Function node.
type Node struct {
	cfg      Config
	usesDone bool

	vm         *goja.Runtime
	conv       *converter
	onMessage  goja.Callable
	onStart    goja.Callable
	onStop     goja.Callable
	nodeObject *goja.Object

	// sem serializes every use of vm; a waiting Receive gives up when its
	// context ends.
	sem *semaphore.Weighted

	// interruptMu guards interruptActive, so an interrupt (cancellation,
	// timeout) can only hit the run it was meant for.
	interruptMu     sync.Mutex
	interruptActive bool

	// runCtx lives from SetConfig to Close; timer callbacks and On Start
	// run under it.
	runCtx    context.Context
	cancelRun context.CancelFunc

	startOnce sync.Once
	ready     chan struct{} // closed once On Start has finished
	initErr   error         // On Start's error, read after ready
	started   bool          // On Start ran (guarded by sem)
	rt        *registry.NodeRuntime
	out       registry.Output // for node.send outside a message

	timers    timers
	closeOnce sync.Once
	closing   chan struct{}
}

// New returns an unconfigured Function node.
func New() *Node { return &Node{} }

var errCancelled = errors.New("cancelled")

type timeoutError struct{ d time.Duration }

func (e timeoutError) Error() string { return fmt.Sprintf("timed out after %s", e.d) }

// SetConfig implements registry.Node: it decodes the configuration and
// compiles the code, so a syntax error fails the deploy.
func (n *Node) SetConfig(config map[string]any) error {
	cfg := Config{Outputs: 1, UseMsg: true}
	cfg.Code, _ = config["code"].(string)
	cfg.Initialize, _ = config["initialize"].(string)
	cfg.Finalize, _ = config["finalize"].(string)
	if v, ok := config["useMsg"].(bool); ok {
		cfg.UseMsg = v
	}
	if v, ok := number(config["outputs"]); ok {
		if v < 0 || v > maxOutputs || v != float64(int(v)) {
			return fmt.Errorf("outputs must be a whole number between 0 and %d", maxOutputs)
		}
		cfg.Outputs = int(v)
	}
	if v, ok := number(config["timeout"]); ok {
		if v < 0 {
			return errors.New("timeout cannot be negative")
		}
		cfg.Timeout = time.Duration(v * float64(time.Second))
	}
	if strings.TrimSpace(cfg.Code) == "" {
		return errors.New("code cannot be empty")
	}

	n.cfg = cfg
	n.usesDone = strings.Contains(cfg.Code, "node.done")
	n.vm = goja.New()
	n.conv = &converter{vm: n.vm}
	n.sem = semaphore.NewWeighted(1)
	n.ready = make(chan struct{})
	n.closing = make(chan struct{})
	n.runCtx, n.cancelRun = context.WithCancel(context.Background())
	n.timers = timers{byID: map[int64]*timer{}}
	n.installGlobals()

	param := "msg"
	if !cfg.UseMsg {
		param = "input"
	}
	var err error
	if n.onMessage, err = n.compile("On Message", cfg.Code, param+", node"); err != nil {
		return err
	}
	if n.onStart, err = n.compile("On Start", cfg.Initialize, "node"); err != nil {
		return err
	}
	if n.onStop, err = n.compile("On Stop", cfg.Finalize, "node"); err != nil {
		return err
	}
	return nil
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	}
	return 0, false
}

// compile wraps code in a function with the given parameters, async when it
// uses await. The wrapper starts on the code's first line, so line numbers
// in errors match the editor. Empty code yields a nil Callable.
func (n *Node) compile(what, code, params string) (goja.Callable, error) {
	if strings.TrimSpace(code) == "" {
		return nil, nil
	}
	fn := "function"
	if awaitPattern.MatchString(code) {
		fn = "async function"
	}
	src := "(" + fn + "(" + params + ") {" + code + "\n})"
	prog, err := goja.Compile(what, src, false)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	v, err := n.vm.RunProgram(prog)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	call, ok := goja.AssertFunction(v)
	if !ok {
		return nil, fmt.Errorf("%s: code does not compile to a function", what)
	}
	return call, nil
}

// Start implements registry.Starter: it runs On Start and then holds until
// the flow stops, which also interrupts On Start and timer callbacks. Close
// runs On Stop.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	context.AfterFunc(ctx, n.cancelRun)
	n.start(ctx, out)
	<-ctx.Done()
	return nil
}

// start runs On Start once, from Start or from the first Receive, whichever
// comes first. An On Start that returns a promise is ready once the promise
// settles; messages wait for it.
func (n *Node) start(ctx context.Context, out registry.Output) {
	n.startOnce.Do(func() {
		if rt, ok := registry.RuntimeFromContext(ctx); ok {
			n.rt = rt
		}
		n.out = out
		if n.onStart == nil {
			n.markStarted()
			close(n.ready)
			return
		}
		if !n.acquire(n.runCtx) {
			n.initErr = errCancelled
			close(n.ready)
			return
		}
		defer n.release()
		n.started = true
		v, err := n.guard(n.runCtx, func() (goja.Value, error) {
			return n.onStart(goja.Undefined(), n.nodeObject)
		})
		finish := func(err error) {
			if err != nil {
				n.initErr = fmt.Errorf("On Start: %s", errorText(err))
				n.rt.Error(n.initErr, nil)
			}
			close(n.ready)
		}
		if err != nil {
			finish(err)
			return
		}
		if !n.whenSettled(v, func(goja.Value) { finish(nil) }, finish) {
			finish(nil)
		}
	})
}

func (n *Node) markStarted() {
	_ = n.sem.Acquire(context.Background(), 1)
	n.started = true
	n.sem.Release(1)
}

// Receive implements registry.InputNode. It runs the code with the message
// and sends what the code returns: a message on output 1, an array with
// one entry per output (null for none, an array for several messages), or
// nothing for null and undefined. Code that calls node.done completes the
// message when it calls it; code that returns a promise completes when the
// promise settles and sends its value.
//
// In legacy mode (useMsg false) the code receives the message as input; a
// returned object is sent as the message, undefined sends the (possibly
// modified) input, and any other value is sent as {payload: value}.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	n.start(ctx, out)
	select {
	case <-n.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	if n.initErr != nil {
		return n.initErr
	}
	if !n.acquire(ctx) {
		return ctx.Err()
	}
	defer n.release()

	var done func(error)
	nodeArg := n.nodeObject
	if n.usesDone {
		done = registry.Defer(ctx)
		nodeArg = n.messageNode(done)
	}

	input := n.conv.toJS(msg)
	v, err := n.guard(ctx, func() (goja.Value, error) {
		return n.onMessage(goja.Undefined(), input, nodeArg)
	})
	if err != nil {
		return errors.New(errorText(err))
	}

	if !n.cfg.UseMsg {
		return n.sendLegacy(out, v, input)
	}

	async := n.whenSettled(v,
		func(result goja.Value) {
			err := n.sendResult(out, result)
			switch {
			case done == nil:
				registry.Defer(ctx)(err)
			case err != nil:
				n.rt.Error(err, msg)
			}
		},
		func(err error) {
			err = errors.New(errorText(err))
			if done != nil {
				done(err)
				return
			}
			registry.Defer(ctx)(err)
		})
	if async {
		// Defer must be called while Receive runs; the callbacks above
		// call the same (idempotent) completion later.
		registry.Defer(ctx)
		return nil
	}
	return n.sendResult(out, v)
}

// whenSettled handles a promise: if v is one it calls onValue or onError
// when it settles (immediately when it already has) and reports true.
// The callbacks run inside the VM, holding the semaphore.
func (n *Node) whenSettled(v goja.Value, onValue func(goja.Value), onError func(error)) bool {
	// Check the export type first: exporting an ordinary result (the
	// message) just to test its type would copy it.
	obj, ok := v.(*goja.Object)
	if !ok || obj.ExportType() != promiseType {
		return false
	}
	p, ok := obj.Export().(*goja.Promise)
	if !ok {
		return false
	}
	switch p.State() {
	case goja.PromiseStateFulfilled:
		onValue(p.Result())
		return true
	case goja.PromiseStateRejected:
		onError(rejection(p.Result()))
		return true
	}
	then, _ := goja.AssertFunction(v.ToObject(n.vm).Get("then"))
	_, err := then(v,
		n.vm.ToValue(func(call goja.FunctionCall) goja.Value { onValue(call.Argument(0)); return goja.Undefined() }),
		n.vm.ToValue(func(call goja.FunctionCall) goja.Value { onError(rejection(call.Argument(0))); return goja.Undefined() }),
	)
	if err != nil {
		onError(err)
	}
	return true
}

func rejection(v goja.Value) error {
	if v == nil || goja.IsUndefined(v) {
		return errors.New("promise rejected")
	}
	if obj, ok := v.(*goja.Object); ok {
		if m := obj.Get("message"); m != nil && !goja.IsUndefined(m) {
			return errors.New(m.String())
		}
	}
	return errors.New(v.String())
}

// sendResult sends the value the code returned.
func (n *Node) sendResult(out registry.Output, v goja.Value) error {
	result, err := n.conv.fromJS(v)
	if err != nil {
		return errors.New(errorText(err))
	}
	return n.send(out, result)
}

// send sends an exported return value or node.send argument the Node-RED
// way. The messages share nothing, also when [msg, msg] sends one twice.
func (n *Node) send(out registry.Output, result any) error {
	switch t := result.(type) {
	case nil:
		return nil
	case map[string]any:
		if n.cfg.Outputs > 0 {
			out.Send(0, t)
		}
		return nil
	case []any:
		for port, entry := range t {
			if port >= n.cfg.Outputs {
				break
			}
			switch e := entry.(type) {
			case nil:
			case map[string]any:
				out.Send(port, e)
			case []any:
				for _, m := range e {
					switch mm := m.(type) {
					case nil:
					case map[string]any:
						out.Send(port, mm)
					default:
						return fmt.Errorf("function tried to send a message of type %s", jsType(m))
					}
				}
			default:
				return fmt.Errorf("function tried to send a message of type %s", jsType(e))
			}
		}
		return nil
	default:
		return fmt.Errorf("function tried to send a message of type %s", jsType(t))
	}
}

// sendLegacy implements the useMsg=false semantics.
func (n *Node) sendLegacy(out registry.Output, v, input goja.Value) error {
	if n.cfg.Outputs == 0 {
		return nil
	}
	if v == nil || goja.IsUndefined(v) {
		v = input
	}
	result, err := n.conv.fromJS(v)
	if err != nil {
		return errors.New(errorText(err))
	}
	if m, ok := result.(map[string]any); ok {
		out.Send(0, m)
		return nil
	}
	out.Send(0, registry.Msg{"payload": result})
	return nil
}

func jsType(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// acquire takes the VM, giving up when ctx ends or the node closes.
// Timer callbacks pass runCtx, which Close cancels.
func (n *Node) acquire(ctx context.Context) bool {
	if n.sem.Acquire(ctx, 1) != nil {
		return false
	}
	select {
	case <-n.closing:
		n.sem.Release(1)
		return false
	default:
		return true
	}
}

func (n *Node) release() { n.sem.Release(1) }

// guard runs f (which uses the VM) and interrupts it when ctx ends or the
// configured timeout passes. It must be called holding the semaphore.
func (n *Node) guard(ctx context.Context, f func() (goja.Value, error)) (goja.Value, error) {
	interrupt := func(reason any) {
		n.interruptMu.Lock()
		defer n.interruptMu.Unlock()
		if n.interruptActive {
			n.vm.Interrupt(reason)
		}
	}
	n.interruptMu.Lock()
	n.interruptActive = true
	n.interruptMu.Unlock()

	stopCtx := context.AfterFunc(ctx, func() { interrupt(errCancelled) })
	var timer *time.Timer
	if n.cfg.Timeout > 0 {
		d := n.cfg.Timeout
		timer = time.AfterFunc(d, func() { interrupt(timeoutError{d}) })
	}

	v, err := f()

	stopCtx()
	if timer != nil {
		timer.Stop()
	}
	n.interruptMu.Lock()
	n.interruptActive = false
	n.interruptMu.Unlock()
	n.vm.ClearInterrupt()
	return v, err
}

// errorText turns a goja error into the message shown in the editor.
func errorText(err error) string {
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		switch reason := interrupted.Value().(type) {
		case timeoutError:
			return "function " + reason.Error()
		case error:
			if errors.Is(reason, errCancelled) {
				return "function cancelled"
			}
			return reason.Error()
		}
		return "function interrupted"
	}
	var exc *goja.Exception
	if errors.As(err, &exc) {
		return exc.Error()
	}
	return err.Error()
}

// Close implements registry.Closeable: it stops the timers, runs On Stop
// if On Start ran, and releases the runtime.
func (n *Node) Close() error {
	if n.closing == nil {
		return nil
	}
	n.closeOnce.Do(func() {
		close(n.closing)
		n.cancelRun()
		n.timers.stopAll()
		if n.onStop == nil {
			return
		}
		// Running Receive calls and timer callbacks have ended (the engine
		// waits for them; callbacks are interrupted by cancelRun) unless
		// one is stuck where no interrupt reaches it. Then the VM cannot be
		// used, and On Stop does not run.
		waitCtx, cancelWait := context.WithTimeout(context.Background(), closeGrace)
		defer cancelWait()
		if n.sem.Acquire(waitCtx, 1) != nil {
			log.Printf("function %s: On Stop skipped: the code is still running", n.nodeID())
			return
		}
		defer n.release()
		if !n.started {
			return
		}
		d := n.cfg.Timeout
		if d == 0 {
			d = finalizeTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		v, err := n.guard(ctx, func() (goja.Value, error) {
			return n.onStop(goja.Undefined(), n.nodeObject)
		})
		if err == nil {
			_ = n.whenSettled(v, func(goja.Value) {}, func(e error) { err = e })
		}
		if err != nil {
			log.Printf("function %s: On Stop: %s", n.nodeID(), errorText(err))
		}
	})
	return nil
}

func (n *Node) nodeID() string {
	if n.rt != nil {
		return n.rt.NodeID
	}
	return ""
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("function", func() registry.Node {
		return New()
	}, registry.NodeMetadata{
		ID:          "function",
		Type:        "function",
		Name:        "Function",
		Description: "Runs JavaScript for every message",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Input message", Required: true},
		},
		OutputsFrom: &registry.OutputsFrom{Property: "outputs", Min: 1},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"code": {
					Type:     "string",
					Default:  "return msg;",
					Label:    "On Message",
					Order:    1,
					Widget:   registry.WidgetCode,
					Language: "javascript",
				},
				"outputs": {
					Type:    "number",
					Default: 1,
					Label:   "Outputs",
					Order:   2,
					Widget:  registry.WidgetNumber,
					Min:     floatPtr(0),
					Max:     floatPtr(maxOutputs),
				},
				"initialize": {
					Type:     "string",
					Default:  "",
					Label:    "On Start",
					Group:    "Lifecycle",
					Order:    3,
					Widget:   registry.WidgetCode,
					Language: "javascript",
				},
				"finalize": {
					Type:     "string",
					Default:  "",
					Label:    "On Stop",
					Group:    "Lifecycle",
					Order:    4,
					Widget:   registry.WidgetCode,
					Language: "javascript",
				},
				"timeout": {
					Type:        "number",
					Default:     0,
					Label:       "Timeout",
					Order:       5,
					Widget:      registry.WidgetDuration,
					Unit:        "s",
					Min:         floatPtr(0),
					Description: "0 = no limit",
				},
				"useMsg": {
					Type:        "boolean",
					Default:     true,
					Label:       "Node-RED semantics (msg)",
					Group:       "Compatibility",
					Order:       6,
					Widget:      registry.WidgetBoolean,
					Description: "Off: the code gets \"input\" and returns the payload",
				},
			},
			Required: []string{"code"},
		},
		Help: "**Runs JavaScript** for every message, like Node-RED's function node.\n\n" +
			"The code receives the message as `msg` and returns what to send: a message for output 1, an array with one entry per output (`[msg, null]`; an inner array sends several messages on that output), or `null` to send nothing.\n\n" +
			"- `node.send(msg)` sends at any time, also from timers; `node.done()` completes the message when the code calls it.\n" +
			"- `node.status({fill, shape, text})`, `node.warn(text)`, `node.error(err, msg)`, `node.log(text)`.\n" +
			"- `context`, `flow` and `global` with `get(key)`, `set(key, value)` and `keys()`; keys may be paths (`a.b[0]`).\n" +
			"- `Buffer`, as in Node.js: `msg.payload.readInt16BE(0)`, `Buffer.from(\"02\", \"hex\")`. Binary payloads arrive as one.\n" +
			"- `env.get(name)` reads the flow's environment, then the process environment.\n" +
			"- `setTimeout`, `setInterval` and their `clear` functions; timers stop when the flow stops.\n" +
			"- `await` and returned promises: the result is sent when the promise settles.\n\n" +
			"*On Start* runs once before the first message (it may return a promise), *On Stop* when the flow stops. Values are copied in and out of `context`; change an object and `set` it again.",
		Icon: "code",
		Tags: []string{"function", "javascript", "script", "process"},
	})
	if err != nil {
		panic(err)
	}
}

func floatPtr(v float64) *float64 { return &v }
