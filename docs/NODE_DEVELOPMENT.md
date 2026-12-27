# Node Development Guide

How to write a node for Go-RED. Nodes are Go packages under
`internal/nodes/<package>`, compiled into the binary and registered from
`init()`; there is no plugin loader (see `docs/NODE_RED_PARITY_PLAN.md`,
phase 7, for the planned extension model). The package rules and the list of
built-in nodes are in `internal/nodes/AGENTS.md`.

---

## The node API (`internal/registry`)

The model follows Node-RED's: a node receives messages and sends any number
of messages on any of its output ports, now or later; it reports status,
warnings and errors; it reads context and environment.

```go
type Msg = map[string]any                                  // the Node-RED msg object

type Node interface {                                      // every node
    SetConfig(config map[string]any) error                 // decode + validate the editor config
}
type Output interface { Send(port int, msg Msg) }          // zero-based port index

type InputNode interface {                                 // a node with an input port
    Node
    Receive(ctx context.Context, msg Msg, out Output) error
}
type Starter interface {                                   // runs while deployed
    Node
    Start(ctx context.Context, out Output) error
}
type Closeable interface { Close() error }                 // release resources on undeploy
type EagerlyReadyNode interface { Starter; EagerlyReady() } // Deploy waits for SignalReady
type Opener interface { Open(rt *registry.NodeRuntime) error } // config node, before every Start

func Defer(ctx context.Context) func(error)                // finish the current message later
func AllowNext(ctx context.Context)                        // the rest needs no order, start the next message
func SendWait(ctx context.Context, out Output, port int, msg Msg) error // send from a source, waits while the flow is full
func CloneMsg(Msg) Msg                                     // deep copy
```

Which interfaces a node implements follows from its ports, and
`internal/nodes/schema_test.go` checks it: a node with an input port is an
`InputNode`; a source (outputs, no input) is a `Starter`; a config node
(`Category: "config"`) is neither.

### Lifecycle

1. Deploy creates one instance per node with the registered factory and calls
   `SetConfig` once. An error fails the deploy (the flow gets status
   `error`, the editor shows the message). `SetConfig` must validate; nothing
   else does.
2. The engine starts every `Starter` in its own goroutine. `Start` blocks
   until its context is cancelled (undeploy, redeploy, shutdown); it may
   return earlier when it has nothing to run.
3. `Receive` is called for every message wired to the node, in the order
   they came: the next call starts when the current one returned or called
   `AllowNext`. A user can choose to have a node's messages run at the same
   time, so keep shared state behind a mutex all the same.
4. Undeploy cancels the flow context, waits for `Start` and running
   `Receive` calls to return (six seconds at most in all), then calls `Close`
   once on every `Closeable` node. A failed deploy closes the instances it
   already created.

### Sending

- `out.Send(port, msg)` routes `msg` along the wires of output port `port`.
  The index follows `NodeMetadata.Outputs`, or the element index for a node
  whose ports come from `OutputsFrom` (`registry.OutputPortIDs` maps indexes
  to the port IDs connections use).
- Send never blocks and is safe from any goroutine, during `Receive` and
  after it returned (timers, callbacks, listeners), for as long as the node
  is deployed; afterwards messages are dropped.
- A source sends messages from outside (a request, a line, a tick) with
  `registry.SendWait(ctx, out, port, msg)`, from its own goroutine: it waits
  while the flow is full, so the source slows down instead of messages
  getting lost. Pass that on where the protocol can (stop reading,
  acknowledge later). Never call it in `Receive`. A callback that must not
  wait, because it also serves others (a shared broker connection), puts its
  messages into a `base.Inbox`; `mqttin` is the reference. Its `Receipt` says
  what became of a message: taken, or returned because the flow stopped.
- A node that keeps a message until it is handled sends it with
  `rt.SendTracked(ctx, port, msg, registry.Tracking{…})`: `Done` gets the outcome
  once, on the other node's goroutine, so it must not block. `OnFailure` says
  whether the node still has the message then (`registry.Kept`); otherwise the
  flow may store it as failed. `queuenode` is the reference. From `Receive` use
  `rt.ForwardTracked`, which does not wait; `retry` is the reference.
- An output node offers a buffer on disk with two lines: `Buffer:
  base.Buffer(…)` in its metadata and `base.AddBuffer` around its schema. It
  then gets a message again until `Receive` returns no error, so it must
  complete a message only when the other side has it, and return
  `registry.Permanent(err)` when the message itself is at fault and trying again
  is no use. A mistake in the node's settings is not permanent. `mqttout` is the
  reference.
- A message out of a buffer or a `queue` can come twice. `registry.EntryOf(ctx)`
  gives a number and a time that are the same each time, for whatever lets the
  other side recognise it; `influxwrite` makes the time of a point from them.
- A node that stores many messages together uses `base.Batch`: `Add` in
  `Receive`, `Run` in `Start`, `Close` in `Close`. `sqlinsert` is the reference.
- The node hands the message over: do not read or change `msg` after
  sending it. When one input produces several messages, every one but the
  last must be its own copy (`registry.CloneMsg`); see `switchnode`, `split`.
- `Receive` owns the message it gets (the engine copies on fan-out), so it
  may change and send it directly. No defensive copy is needed.
- The engine adds `_msgid` to a message that has none.
- On a server that records traces, the engine makes a step of every `Receive` and
  keeps it in `msg._traceparent`. A node that sends messages to another system
  passes `registry.Traceparent(msg)` along; one that gets them calls
  `registry.NoteRemoteTrace`. `registry.SpanOf(ctx)` is the step, for its kind and
  attributes (never payloads or secrets). `mqttout` and `mqttin` are the reference.

### Completing a message

Returning `nil` from `Receive` reports the message as handled (Complete
nodes fire), returning an error reports it as failed (debug sidebar, error
counter, Catch nodes get the message as it arrived). A node that holds the
message and finishes later calls `done := registry.Defer(ctx)` in `Receive`
and `done(err)` when it is finished; `delay` is the reference. A deferred
message holds no execution slot and is not bound by the execution timeout.

### Order

A node handles one message at a time unless it says otherwise. Before it
waits for something other messages need not wait for, it calls
`registry.AllowNext(ctx)`; what it did before that happens in order. `http
request` calls it before the request, `mqtt out` after handing the message to
the connection, `http response` before waiting for a client that may be slow.
A node whose effects must stay in order (`file`, `sqlite`, `tcp out`) does not
call it. Without the call, a slow `Receive` holds up the node's later
messages. The user's setting `ordered` overrides the call.

### The runtime (`*registry.NodeRuntime`)

The engine builds one runtime per deployed node. It is the `out` that
`Receive` and `Start` get, and `base.Runtime(ctx)` returns it from their
context. Outside the engine (unit tests) there is none and every method is a
no-op.

| Field / method | Node-RED | Use |
|---|---|---|
| `FlowID`, `NodeID`, `NodeType`, `NodeName` | `node.id`, ... | identity |
| `Send(port, msg)` | `node.send` | same as `out.Send` |
| `Lost(n)` | – | count messages from outside that the node had to discard |
| `Status(registry.Status{Fill, Shape, Text})` | `node.status` | editor indicator; Status nodes see it |
| `Warn(text)` | `node.warn` | debug sidebar, level warn |
| `Error(err, msg)` | `node.error` | failed message without returning (Catch nodes) |
| `Debug(registry.DebugOutput)` | – | debug sidebar entry (the debug node) |
| `NodeContext`, `FlowContext`, `GlobalContext` | `context`, `flow`, `global` | `registry.ContextStore` (Get/Set/Delete/Keys) of the default store; context survives a redeploy |
| `Context(scope, store)` | `flow.get(key, store)` | the same scope in a named context store (unknown name: default) |
| `Env(name)` | `env.get` | variables of groups and subflows, parameters of the server, flow environment, then what the server releases of the process environment; never a secret. A setting `${NAME}` is resolved before `SetConfig` sees it |
| `Deliver(nodeID, msg)` | – | hand a message to another node's input (link out); `flowId:nodeId` reaches a top-level `link in` of another running flow |
| `FindLink(nameOrID)` | – | resolve a `link in` by ID or name, own scope first, then every running flow (dynamic link call) |
| `GetNode(id)` | `RED.nodes.getNode` | a config node's live instance |
| `AttachPoint(path)`, `WritePoint(path, value)` | – | data points of the dashboards: attach in `Start` and detach on stop, so a dashboard can tell a stopped source; `WritePoint` refuses values that do not fit the point |
| `ListenPoint(path, take)` | – | commands for a data point (dashboard controls): listen in `Start`, detach on stop; `take` must not block |
| `Notify(notice)`, `WithdrawNotices(key)`, `Ask(question, done)` | – | notices and questions on the dashboards; `done` gets the answer, or nil when the time is up; a node takes its notices and questions back when it stops, nobody else does |
| `OnError`, `OnUncaught`, `OnStatus`, `OnComplete` | – | flow-wide events (catch, status, complete); `OnUncaught` gets the errors no `OnError` handler took |

Resolve config nodes with `GetNode` lazily in `Receive` or `Start`, never in
`SetConfig`: deploy configures nodes in no particular order.

---

## A complete node

```go
package mynode

import (
    "context"
    "errors"

    "github.com/GrimbiXcode/Go-RED/internal/nodes/base"
    "github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node prefixes msg.payload with a greeting.
type Node struct {
    Greeting string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
    n.Greeting = base.Config(config).String("greeting", "Hello")
    if n.Greeting == "" {
        return errors.New("my-node: greeting cannot be empty")
    }
    return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
    msg["payload"] = n.Greeting + " " + base.ToString(msg["payload"])
    out.Send(0, msg)
    return nil
}

func init() {
    err := registry.GetGlobalRegistry().RegisterFactory("my-node",
        func() registry.Node { return &Node{} },
        registry.NodeMetadata{
            ID: "my-node", Type: "my-node", Name: "My Node",
            Description: "Prefixes the payload with a greeting",
            Category:    "function",
            Inputs:      []registry.Port{{ID: "input", Name: "Input", Required: true}},
            Outputs:     []registry.Port{{ID: "output", Name: "Output", Required: true}},
            ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
                "greeting": {Type: "string", Label: "Greeting", Order: 1,
                    Widget: registry.WidgetText, Default: "Hello"},
            }},
            Help: "**Greets** every message.",
            Icon: "message-square", // a Lucide name from web/src/components/icons.ts
        })
    if err != nil {
        panic(err)
    }
}
```

Blank-import the package in `internal/packs/core.go`; a test fails if you forget
it. Nodes that bring a driver or a protocol of their own go into a pack that
the variant `core` leaves out: a file such as `internal/packs/modbus.go`, and
an entry with the types and their secret properties in `packs.go`.

### Configuration schema

`ConfigSchema` is what the edit tray renders and validates (field reference:
`docs/PROTOCOL.md`, "Node schemas"). Rules of thumb:

- Give every property a `Label`, an `Order` and a `Widget` (constants in
  `internal/registry/schema.go`); leave `Description` (the text
  under the field) empty unless label, unit, placeholder and options cannot say
  it: a syntax, what 0 or empty means, data loss. At most 60 characters;
  everything else goes into `Help`. Use `Group` to split long forms into sections.
- Use `WidgetTypedInput` with `registry.PropertyRefTypes` for a location
  (`{type, path}`, resolved with `typedvalue.PropertyRef`) and with
  `registry.ValueTypes` for a value (`{type, value}`, resolved with
  `typedvalue.Value`).
- Use `WidgetList` with `Items` for an ordered list of objects (rules), and
  `OutputsFrom` on the metadata when each element should own an output port;
  `OutputsFrom` on a number property gives that many ports (Function's
  `outputs`).
- Use `WidgetNodeSelect` with `NodeTypes` to reference a config node of the
  same flow or a shared one (`mqtt-broker`, `tls-config`, ...), `WidgetDuration` with `Unit`
  for times, `WidgetCode` with `Language` for code and templates.
- `VisibleWhen` hides a property until another one has a matching value; what
  hangs on a hidden property is hidden, too.
- Add a `Help` text in Markdown; the tray and the Info sidebar show it.

`internal/nodes/schema_test.go` runs `NodeMetadata.Check` over every
registered node, so an unknown widget or a `VisibleWhen` pointing at a
missing property fails the build.

---

### Letting people pick instead of type

A config node that can ask the other side what it has implements
`registry.Explorer`:

```go
Explore(ctx context.Context, query registry.ExploreQuery) (*registry.ExploreResult, error)
```

It answers `ExploreItems` with what is directly below `query.Parent` and, if
certificates have to be accepted, `ExplorePeer` with those of both sides. Give the
properties to fill in an `Explore: &registry.ExploreHint{Kind: "variable", Via:
"endpoint"}`; the editor does the rest. The engine asks an instance of its own,
made from the form as it is and opened with `Open`, never one that runs. The error
text is shown to the person, so say what to do. `opcuaendpoint` is the example.

## Shared helpers: `internal/nodes/base`

Do not copy config parsing and value conversion into a new node:

```go
c := base.Config(config)
n.Host = c.String("host", "localhost")
n.Port = c.Int("port", 1883)                        // float64, int, json.Number, "1883"
n.Timeout = c.Duration("timeoutMs", 5*time.Second)  // numbers are ms, strings via time.ParseDuration
n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
```

or decode the whole map into a tagged struct with `base.Decode(config, &s)`.
`base.ToFloat`, `ToInt`, `ToString`, `ToBytes`, `ToBool` convert message
values the way the built-in nodes do; `base.ParseValue` reads a typed value;
`base.Runtime(ctx)` returns the runtime and `base.Resolvers(ctx, msg)` builds
the typed-value resolvers over the message, flow and global context (keys may
name a store, `#:(file)::counter`, and nested keys read into the stored value
as in Node-RED) and the node's environment. The resolver carries the
context, so a `jsonata` value stops when the message is cancelled. Call
`Value.Validate()` from `Validate` so a bad literal, regular expression,
property expression or JSONata syntax error fails the deploy rather than
every message; `Value.Evaluate(r, extra)` runs a `jsonata` value with
additional bindings (`{"A": acc}` binds `$A`).

Bytes a node receives become a payload through `base.DecodeData(data, datatype)`
or `base.TextOrBuffer(data)`, never through `string(data)`: a string in a
message is always valid UTF-8, anything else is a `[]byte`
(docs/PROTOCOL.md, "Binary data"). `base.DataTypeProperty` lets the user
choose. A node that parses text reads it with `base.AsText`, which takes both.

A node that reads the environment or opens a file a flow names does it
through `internal/hostguard`, which knows what the administrator releases
(`flows` in the configuration): `hostguard.LookupEnv` for a variable,
`hostguard.File` for a path (open the path it returns, not the one the flow
gave), `hostguard.Command` and `hostguard.CommandEnviron` for a program. Put
`base.FilesHelp` into the help of a node that takes a path. Tests set limits
with `nodetest.Release`; without it they reach files, variables and the network,
but no commands.

A node that connects to another computer calls `hostguard.Dial` in place of
`net.Dialer.DialContext`, or uses `hostguard.Transport` for HTTP; a library that
dials itself needs a hook for it, and must not be used without one. For TLS give
the node the property `tlsconfig.Property` and call `tlsconfig.Dial`, or
`tlsconfig.Load` before each connection a library makes. Put
`base.NetworkHelp` into its help, and call `base.WarnTarget` in `Start` if the
target is part of the configuration. `internal/nodes/network_test.go` lists these
nodes.

## Context cancellation

`Receive`'s context is cancelled when the flow stops and when the execution
timeout expires; `Start`'s when the flow stops. The engine waits for both
for a few seconds before it closes the node, so a node that ignores its
context holds undeploy up and can leak a goroutine, timer or connection:

- dial with a context (`(&net.Dialer{}).DialContext(ctx, ...)`,
  `websocket.Dialer.DialContext`, `http.NewRequestWithContext`);
- derive deadlines from it (`if d, ok := ctx.Deadline(); ok { conn.SetDeadline(d) }`)
  and close a blocking connection when it ends (`context.AfterFunc`);
- never `time.Sleep`; select on a timer and `ctx.Done()`;
- in `Start`, return when `ctx` is done and close listeners so accept and
  read loops return;
- a `Receive` that may take longer than the engine's 30 seconds, such as a
  request with its own timeout, implements `registry.TimeLimited`;
- work that outlives `Receive` (timers, queues) must not use `Receive`'s
  context; stop it in `Close()` (delay, trigger, batch, join do);
- wrap the context error so callers can `errors.Is(err, context.Canceled)`.

Every network or timing node has a `ctx_test.go` proving that a cancelled
context makes `Receive` return promptly and that `Start` returns after
cancel; add one for a new node.

## Testing a node (`internal/nodes/nodetest`)

```go
out, err := nodetest.Single(t, nil, node, registry.Msg{"payload": 1.0}) // the one message on port 0
ports, err := nodetest.Ports(ctx, node, msg)                             // map["0"|"1"...]Msg
rec, err := nodetest.Run(ctx, node, msg)                                 // every send: rec.All(), rec.Port(i), rec.WaitFor(t, n, d)
stop := nodetest.Start(t, node, rt, rec)                                 // Start in a goroutine, waits for SignalReady
rt := registry.NewNodeRuntime(registry.RuntimeOptions{Events: bus, GetNode: ..., Debug: ...})
```

Construct the node directly, call `SetConfig`, then drive it with these
helpers. End-to-end behaviour through the engine lives in
`internal/engine/phaseN_*_test.go`.
