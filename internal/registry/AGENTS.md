# internal/registry — node API, node types, runtime services

The registry defines what a node is (the node API), holds the catalogue of
node types, and is the only package a node implementation depends on. It
imports nothing else from `internal/`; `engine` imports it, never the other
way round. Everything a node needs from the engine reaches it through
`NodeRuntime`.

## Files

| File | Contents |
|---|---|
| `node.go` | `Msg`, `Node`, `NodeFactory`, `Output`, `InputNode`, `Starter`, `Opener`, `Closeable`, `EagerlyReadyNode`, `OutputPortIDs`, `CloneMsg`, `Defer`/`AllowNext`/`EntryOf`/`WithExecution`, `SendWait`, `ErrFlowFull` |
| `runtime.go` | `NodeRuntime`, `RuntimeOptions`, `Status`, `DebugOutput`, `WithRuntime`, `RuntimeFromContext` |
| `registry.go` | `Port`, `Property`, `Schema`, `NodeMetadata`, `NodeType`, `NodeRegistry` |
| `schema.go` | schema v2: `Widget*`/`Typed*` constants, `Option`, `TypedInputOptions`, `Condition`, `OutputsFrom`, `Schema.Check`, `NodeMetadata.Check`, `Schema.Validate` |
| `envref.go` | `${NAME}` as a setting: `EnvRef`, `IsReference`, `NodeMetadata.ResolveEnv` (converts and checks), `EnvNamesIn` |
| `eventbus.go` | `EventBus` (copy-on-write handler lists) with `NodeErrorEvent`, `NodeStatusEvent`, `NodeCompleteEvent`; `Handling`: what a handler of an error says becomes of the message |
| `context_store.go` | `ContextStore`, `ContextScope`, `ContextStorage`, `MemoryStorage`, `MemoryContext` |
| `ready.go` | `WithReady`, `SignalReady` for `EagerlyReadyNode` |
| `explore.go` | `Explorer`: a config node that shows what the other side has; `ExploreHint` for the properties it fills in |

## The node API

```go
type Msg = map[string]any
type Node interface { SetConfig(config map[string]any) error }
type Output interface { Send(port int, msg Msg) }
type InputNode interface { Node; Receive(ctx context.Context, msg Msg, out Output) error }
type Starter interface { Node; Start(ctx context.Context, out Output) error }
type Opener interface { Node; Open(rt *NodeRuntime) error } // config node that needs others: runs before every Start
type Closeable interface { Close() error }
type EagerlyReadyNode interface { Starter; EagerlyReady() }
type NodeFactory func() Node
```

Semantics (the full guide is `docs/NODE_DEVELOPMENT.md`):

- `SetConfig` decodes and validates; it is called once per instance and the
  only validation step. `GetConfig`/`Validate` are not part of the API.
- `Receive` may send any number of messages on any port, now or later, and
  owns `msg`. Returning reports the message done or failed; `Defer(ctx)`
  postpones that to a later `done(err)`. Calls for one node come one after the
  other; `AllowNext(ctx)` lets the next one start earlier.
- `SendWait(ctx, out, port, msg)` is `Send` for messages from outside: it
  waits while the flow is full, or returns `ErrFlowFull`. For sources only.
- `Send` is index based. `OutputPortIDs(meta, config)` maps indexes to the
  port IDs connections carry and mirrors `outputPortIds` in
  `web/src/schema/ports.ts` (declared `Outputs`; one port per element of the
  `OutputsFrom` array, IDs `"0"`, `"1"`, ...; `"output"` for a type without
  any ports). Change both together.
- `CloneMsg` deep-copies maps, slices, `[]byte`, `[]string` and
  `map[string]string` and shares everything else (handles). The engine uses
  it on fan-out; nodes use it when one input produces several messages.
- `WithExecution(ctx, Execution{Defer, AllowNext, Entry})` is the engine's side of
  `Defer`, `AllowNext` and `EntryOf`; nodes never call it.

## NodeRuntime

One per deployed node, built by the engine with
`NewNodeRuntime(RuntimeOptions{...})`. It implements `Output` and is passed
as `out` to `Receive` and `Start`; `RuntimeFromContext` returns it from
their context. Every option is optional and every method nil-safe, so a node
unit-tested without an engine gets no-ops.

- Fields: `FlowID`, `NodeID`, `NodeType`, `NodeName`, `NodeContext`,
  `FlowContext`, `GlobalContext` (`ContextStore` of the default store, may be
  nil); `Context(scope, store)` for a named store.
- `SendWait(ctx, port, msg)` behind the function `SendWait`, `Lost(n)` for
  messages a source had to discard.
- `Send(port, msg)`, `Deliver(nodeID, msg) bool` (to another node's input;
  link out), `GetNode(id) (Node, bool)` (config nodes; resolve lazily).
- `Status(Status{Fill, Shape, Text})` publishes a `NodeStatusEvent`; the
  node chooses the colour, the engine does not interpret text.
- `Warn(text)`, `Debug(DebugOutput)`: debug sidebar.
- `Error(err, msg)`: a failed message without returning an error. With the
  engine's `Error` option set it goes through the engine (counter, debug,
  Catch); otherwise it is published on `Events` directly.
- `Env(name)`: the `Env` option (flow environment first) or the process.
- `OnError`, `OnStatus`, `OnComplete`: subscribe for the flow's lifetime;
  call once, from `Start`.

## ContextStore

An interface (`Get`, `Set`, `Delete`, `Keys`) without errors: persistent
stores keep their working set in memory and write in the background, as
Node-RED's `localfilesystem` does. `MemoryContext` is the in-memory one.
`typedvalue` reads it through its own `ContextGetter`/`ContextAccessor`
interfaces.

`ContextStorage` is one *named* store (an entry of Node-RED's
`contextStorage`): `Open(scope, id)` hands out the `ContextStore` of a scope
instance (`ContextScopeGlobal` with id `""`, `ContextScopeFlow` with the flow
ID, `ContextScopeNode` with `"<flowID>/<nodeID>"`) and returns the same store
until `Delete`, which is how context outlives a redeploy; `Clean(flowID,
keep)` removes the node contexts of a flow and the flow contexts below it
(`CleanCandidate`) that `keep` refuses, also ones not opened since a
restart; `Flush` and `Close` are for persistent stores. `MemoryStorage` is the `memory` module;
`state.FileContextStorage` is `localfilesystem`. The engine holds the
configured storages (`EngineConfig.ContextStores`) and fills
`NodeRuntime.NodeContext/FlowContext/GlobalContext` from the default one;
`NodeRuntime.Context(scope, store)` picks a named one (empty or unknown name:
the default). `CloneValue` deep-copies a value for stores that must not
share it.

## EventBus

One per deployed flow. The engine publishes `NodeErrorEvent` for every failed
message (with a copy of the message as it arrived, made only when someone
listens: `HasErrorHandlers`), `NodeCompleteEvent` for every handled one
(`HasCompleteHandlers`), and subscribes itself to `NodeStatusEvent` for the
editor. Handlers run synchronously on the publishing goroutine in
registration order and must not block; there is no replay, hence
`EagerlyReadyNode`. A `complete` node whose output feeds back into its own
scope re-triggers itself forever; scope it.

## Registry

`GetGlobalRegistry()` is the process-wide catalogue every built-in node
registers into from `init()`; `NewNodeRegistry()` gives tests an isolated
one. `RegisterFactory(type, factory, meta)` rejects an empty type, a nil
factory and duplicates. `Lookup`, `GetMetadata`, `GetAllNodes` (backs
`GET /api/nodes`), `IsRegistered`, and `InitializeNode(type, config)` (new
instance plus `SetConfig`, what deploy uses). Errors are plain; there are no
sentinel errors here. There is no plugin loader.

## Metadata and schema (the editor contract)

`NodeMetadata{ID, Type, Name, Description, Category, Inputs, Outputs []Port,
ConfigSchema Schema, Icon, Tags, OutputsFrom *OutputsFrom, Color, Help,
DefaultName}`; `Schema{Properties map[string]Property, Required []string}`.
`Property` has the value rules `Type`, `Default`, `Enum`, `Min`/`Max`,
`Pattern` and the schema v2 editor hints (`Label`, `Placeholder`, `Group`,
`Order`, `Widget`, `Language`, `Unit`, `Options`, `TypedInput`, `Items`,
`NodeTypes`, `Multiple`, `VisibleWhen`, `Explore`). Field meanings: `docs/PROTOCOL.md`,
"Node schemas".

- `Schema.Check()` / `NodeMetadata.Check()` reject unknown widgets,
  languages, units and typed-input types, a list without `Items`, a select
  without `Enum`/`Options`, a required or `VisibleWhen` property that does
  not exist, and an `OutputsFrom` that does not name an array property.
  `internal/nodes/schema_test.go` runs it on every registered node, and also
  checks that the node interfaces match the ports.
- `Schema.Validate(config) []string` applies the value rules; the editor
  mirrors them client-side.
- These structs are part of the wire contract: `cmd/gentypes` generates them
  into `web/src/types/generated.ts`; follow the regeneration steps in
  `internal/AGENTS.md`.

## Testing patterns

- `registry_test.go`: registration and `InitializeNode` with a small
  `configNode`.
- `node_test.go`: `OutputPortIDs`, `CloneMsg` depth, `Defer`.
- `runtime_test.go`: nil-safety and every service of `NodeRuntime`.
- `schema_test.go`, `eventbus_test.go`, `context_store_test.go`,
  `ready_test.go`: one test per behaviour; add a case for every new rule.
