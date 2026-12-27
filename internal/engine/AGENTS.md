# internal/engine — flow engine

The engine owns flow definitions, deploys them into per-flow runtimes, routes
messages between node instances and publishes runtime events. It imports
`internal/registry` and nothing else from `internal/` (node packages appear
only in `_test.go` files).

## Files

| File | Contents |
|---|---|
| `secrets.go` | masking of secret (credential) properties of flows and subflows: `maskedClone`, `maskNodes`, `restoreSecrets`/`restoreNodes`, `stripNodes`, `ExportFlow` |
| `context.go` | `ContextScope` aliases, named context stores: default, lookup, clean, flush, close |
| `engine.go` | `EngineConfig`, `FlowStore`, `SubflowStore`, `FlowEngine`, sentinel errors (incl. `ErrSubflow*`), `ValidateFlowID`, definition API, deploy/undeploy (context of removed nodes, also inside subflow instances, is deleted), `InjectMessage` |
| `runtime.go` | `flowRuntime`, `nodeInstance`, wiring, `send`/`sendWait`/`deliver`/`enqueue`, `execute`/`completion`, `lose`/`reportLosses`, `stop` |
| `scheduler.go` | order and limits of a flow's messages: lanes, ready queue, workers, waiting sources; `hold`/`replace`/`release` keep messages for a node a deploy replaces |
| `failed.go` | failed messages of flows with `FlowConfig.KeepFailed`: `keepFailed` notes them, `failedLoop` stores them in `EngineConfig.Queues`; list, resend, delete, `FailedEvent` |
| `buffer.go` | the buffer in front of an output node (`NodeMetadata.Buffer`): `plan` adds it as `<node>#buffer`, `entry` leads messages to it, `sharedStatus` and `statusOf` make both one node to the outside (`nodeInstance.shown`) |
| `passive.go` | the reserve of a standby group: `Fence` (stops all work without a lock), `SetPassive`, prepared runtimes that did not start, flows that run there as well (`hot`) with their shared nodes, `leads`, `Fingerprints` (does another server run the same?) |
| `partial.go` | deploy of modified nodes: `changedNodes`, `nodeSwap` (prepare, retire, install), `DeployFlows` |
| `deploylog.go` | `DeployLog` (what ran is kept there), `startLocked` (a restart runs it again), `RollBack`, `Dependencies` |
| `shared.go` | config nodes shared by all flows (the flow `SharedFlowID`): their deploy together with their users, `getNode`/`lookups`, `ShareNode`/`UnshareNode`, `SharedUsedBy` |
| `flow.go` | `Flow`, `Node`, `NodeConnection`, `FlowConfig`, `FlowStatus`, `NewFlow`, `AddNode`/`RemoveNode`/`AddConnection`/`RemoveConnection`, `Validate` (incl. groups), `Clone`, `Groups` |
| `subflow.go` | `Subflow`, `Group`, `EnvVar`, `SubflowPort`, `SubflowTypePrefix`, `$in`/`$out` pseudo nodes, `SubflowID`, `NewSubflow`, `Validate`, `Clone`, `validateGroups` |
| `scope.go` | scopes (event bus, flow context per instance `<flowID>/<instance>`, env chain, NR_* built-ins, error escalation), `plan`/`planner` with subflow expansion, `collectSubflowsLocked`, `contextIDs` |
| `parameters.go` | what `${NAME}` stands for (`envFunc`, `nodeConfig`), `SetParameters`, which flows run with old ones (`OutdatedFlows`, `RestartOutdated`), `ParameterUses` |
| `explore.go` | `Explore`: questions of the editor to a config node (`registry.Explorer`), answered by instances made for that from the form or the draft; `explorers` keeps a few of them for a minute |
| `subflows.go` | subflow registry: `SetSubflowStore`, `GetSubflow`, `GetAllSubflows` (masked), `CreateSubflow`, `UpdateSubflow`, `DeleteSubflow`, `LoadAllSubflows`, `SubflowsUsedBy` (stripped), cycle check |
| `histogram.go` | runtimes per node (`Runtimes` in `NodeStats`), measured from `execute` to `completion.finish` |
| `events.go` | `Event` types, the event hub, debug log, node status, counters, `/metrics` helpers |
| `mocks_test.go` | test helpers: `funcNode`, `passthrough`, `captureSinkNode`, `register`, `registerReal`, `newFlow`, `wire`, `runtimeOf` |
| `runtime_test.go`, `dispatch_test.go`, `scheduler_test.go`, `eagerly_ready_test.go`, `engine_test.go`, `events_test.go`, `flow_test.go`, `order_test.go` | unit tests |
| `phase1_…` … `phase6_…_test.go` | end-to-end tests with real nodes |
| `bench_test.go` | benchmarks behind `docs/PERFORMANCE.md` |

## Definition vs. runtime

`FlowEngine.flows` holds the editable definition of every known flow
(deployed or not); `FlowEngine.active` holds a `flowRuntime` per deployed
flow. `deployLocked` builds the runtime from `def.Clone()`; the runtime's
`def` is never mutated afterwards. Editing a definition (`UpdateFlow`) does
not touch the running flow until `DeployFlow`. `Deploy` on a running flow is
the redeploy: the old runtime is stopped first. `Flow.UpdatedAt` later than
`Flow.DeployedAt` means "has undeployed changes".

`GetFlow`/`GetAllFlows` return clones. `Deploy` and `AddFlow` take ownership
of the pointer; callers must not mutate it afterwards.

A credential property may refer to a file of the server (`${secret:name}`,
`registry.SecretRef`, `hostguard.Secret`): that is not masked, and `withSecrets`
puts the value in when the node is created.

Secrets (properties with `registry.WidgetCredential`) stay in the
definitions because deploy needs them, but `GetFlow`/`GetAllFlows` return
every set one as `registry.SecretPlaceholder` (`"__PWRD__"`), `UpdateFlow`
and `Deploy` put the stored value back where a write left the placeholder,
`AddFlow` drops placeholders, and `ExportFlow` returns a copy without them.
The flow store receives the real values; `internal/state` encrypts them.

## Public API (all on `*FlowEngine`)

- Construction: `NewFlowEngine(config, registry)`, `DefaultEngineConfig()`,
  `SetFlowStore`, `Start` (event dispatcher + metrics loop), `Stop`
  (stops every flow, idempotent).
- Subflows: `SetSubflowStore`, `LoadAllSubflows` (call before
  `LoadAllFlows`), `CreateSubflow`, `UpdateSubflow` (validates on a copy,
  refuses self-nesting, touches `UpdatedAt` of every flow using it),
  `DeleteSubflow` (`ErrSubflowInUse` while placed anywhere), `GetSubflow`,
  `GetAllSubflows`.
- Definitions: `CreateFlow`, `AddFlow`, `UpdateFlow(id, func(*Flow) error)`,
  `DeleteFlow`, `GetFlow`, `GetAllFlows` (sorted by `Order`, `CreatedAt`,
  ID), `LoadAllFlows` (redeploys flows that were `FlowStatusActive` when
  saved; failures become `FlowStatusError`).
- Shared config nodes: `GetFlow`/`UpdateFlow`/`DeployFlow(SharedFlowID)`;
  `ShareNode`, `UnshareNode` (`ErrNodeInUse`, `ErrNodeExists`),
  `SharedUsedBy` (exports). `e.flows` and `e.active` always hold this flow:
  leave it out wherever flows are listed or counted.
- Runtime: `Deploy(flow)`, `DeployFlow(id)`, `Undeploy(id)`, `IsDeployed`,
  `InjectMessage(flowID, nodeID, msg)` (hands `msg` to the node's input),
  `GlobalContext`.
- Observability: `SubscribeEvents`, `GetDebugLog`/`ClearDebugLog`,
  `GetNodeStatuses`, `GetMetrics`, `NodeStats`, `FlowCounts`,
  `EventsDropped`, `MessagesDropped`, `QueuedMessages`.

`EngineConfig`: `MessageBufferSize` (messages waiting per flow before sources
wait, 1000),
`MaxInflightPerFlow` (1024), `DefaultTimeout` (one `Receive`, 30 s;
`registry.TimeLimited` nodes may ask for more),
`ContextStores` (named `registry.ContextStorage`s; nil means one memory
store) and `DefaultContextStore` (empty: `"default"`).

Context (`context.go`): the default storage backs every node's
`NodeContext`/`FlowContext`/`GlobalContext`, `NodeRuntime.Context(scope,
store)` opens a named one (unknown names fall back to the default, logged
once). Storages hand out the same store per scope instance, so context
survives redeploy and undeploy; every deploy (full or nodes) calls
`cleanContexts`, which has each storage `Clean` the node contexts and
subflow-instance flow contexts that `contextIDs` no longer lists (on disk
too), and `DeleteFlow` removes the flow's and all its nodes' context. `Undeploy`
flushes every storage, `Stop` closes them after the flows stopped.
`OpenContext(store, scope, id)` hands the admin API the same stores the
nodes use (a node is found by its ID among the flows' top-level nodes;
`ErrUnknownContextStore`, `ErrFlowNotFound`, `ErrNodeNotFound`);
`DistinctContextStores` lists the store names without a `default` alias.

Unknown node types (`missing.go`): a node whose type is not registered
runs as a `missingNode`, which drops its messages with one warning, shows
the status `unknown type: <type>` and never completes a message. Its wires
are left out, since its ports are unknown.

Sentinel errors: `ErrFlowNotFound`, `ErrFlowExists`, `ErrFlowNotDeployed`,
`ErrInvalidFlowID`, `ErrInvalidFlow`, `ErrNodeInit`, `ErrPersist`,
`ErrSubflowNotFound`, `ErrSubflowExists`, `ErrSubflowInUse`,
`ErrInvalidSubflow`, `ErrUnknownContextStore`, `ErrNodeNotFound`. Return them
wrapped (`fmt.Errorf("%w: %s", ErrFlowNotFound, id)`); `cmd/go-red` maps them
to status codes. `ErrPersist` may wrap file-system details and is never
echoed to clients. `ValidateFlowID` enforces
`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$` and lets `SharedFlowID` pass.

## Locking

- `e.mu` (RWMutex) protects `flows`, `active` and `subflows`. Functions with the
  `Locked` suffix require it held; everything else takes it.
- `persistLocked` calls the flow store under `e.mu`, so nothing mutates
  the flow while it is serialized.
- `debugMu`, `statusMu` and `stopMu` are independent and never nested with
  `e.mu` inside a node execution. A runtime is immutable after deploy except
  for atomic counters, `lastMetrics` (metrics loop only) and what the
  scheduler guards with its own mutex, so the message path takes no engine
  lock. No node code and no `e.mu` under the scheduler's lock.

## Runtime (`runtime.go`)

Deploy: `plan(def, subflows)` (`scope.go`) turns the snapshot into scopes,
a flat list of node specs and wires (disabled nodes and wires touching them
are dropped; subflow instances are expanded into their nodes with full IDs
`instance/inner`, see `docs/ARCHITECTURE.md`). A missing subflow, a subflow
containing itself or nesting beyond `maxSubflowDepth` fails the deploy with
`ErrNodeInit` naming the instance. `newFlowRuntime` initialises the scopes,
creates and configures one `nodeInstance` per spec
(`registry.InitializeNode`), builds its `NodeRuntime` (local node ID, node
context keyed by full ID, the scope's flow context, event bus and env chain,
send, scope-relative deliver and get node, debug, error) and
then the wiring: per instance and output port the target instances, port
index from `registry.OutputPortIDs` (empty `SourcePort` = port 0; unknown
ports and targets without input are dropped with a warning). The first
failing node closes what was created and fails the deploy with
`ErrNodeInit`. `start` calls every `registry.Opener`, then launches every `registry.Starter` (an error of either is reported at the node, `startFailed`; the flow runs on) and waits for `EagerlyReadyNode`s to call `SignalReady` (at most
`eagerReadyTimeout` = 2 s).

Messages: `nodeInstance.send` (the node's `Output`) adds `_msgid` when
missing and enqueues one `delivery{target, msg}` per wired target — the
first target gets `msg`, the others `registry.CloneMsg` copies.
`flowRuntime.deliver(nodeID, msg)` is the only runtime lookup by ID (Link
Out via `NodeRuntime.Deliver`, `InjectMessage`); routing across flows will
extend it. `enqueue` never blocks; only beyond `hardLimit` (100 times
`MessageBufferSize`) is a message lost. `sendWait` (behind
`registry.SendWait`, for sources) first reserves room and waits for it, or
fails with `FlowConfig.Overflow` `drop`. `InjectMessage` is refused when the
flow is full. Every loss goes through `lose` (node counter,
`MessagesDropped`, log); `reportLosses` (metrics loop) and `discardQueuedFor`
(stop, replaced node) write the debug entries.

Traces (`trace.go`, only with `EngineConfig.Tracer`): `execute` makes a span of
every `Receive`, ended by its `completion`, and marks the message
(`registry.KeyTrace`) before the node and the snapshot for Catch nodes get it;
`route` gives messages of sources one. `Receive` gets a `tracedOutput`, which marks
messages the node makes anew.

Scheduling (`scheduler.go`): a message waits in its target's lane (one per
topic with `ProcessingTopic`, none with `ProcessingParallel`); a lane with a
message whose turn it is stands in the ready queue; workers, at most
`FlowConfig.MaxConcurrency` or `MaxInflightPerFlow`, take tasks from it and
run `execute`. A turn ends when `Receive` returns or calls `AllowNext`, in the
strict modes with the completion (`limitTurn` bounds a deferred one). A worker
ends only when nothing is ready, so ready tasks never wait beside a free
slot. `execute` counts the message, gives
`Receive` a context with `DefaultTimeout`, the runtime and the deferral hook,
and completes the message on return — or, after `registry.Defer`, when the
node calls `done`. Completion publishes `NodeCompleteEvent`; failure (`fail`)
counts, logs, writes a debug entry and publishes `NodeErrorEvent`. Catch and
Complete get a copy of the message as it arrived, made only when someone
subscribed.

Undeploy (`stopRuntimeLocked` → `flowRuntime.stop`): cancel the flow
context, discard and count what is queued, wait for `Start` goroutines and for running
`Receive` calls, `stopGrace` (6 s) at most in all because `e.mu` is held
meanwhile, then `Close()` every
`registry.Closeable`. `Undeploy` on a known idle flow is a no-op, on an
unknown flow `ErrFlowNotFound`. There is no retry logic.

## Runtime events (`events.go`)

`Event` is implemented by `FlowStatusEvent`, `NodeStatusEvent`
(`NodeStatus{Fill, Shape, Text, Timestamp}`, passed through from
`NodeRuntime.Status`), `DebugEvent` (`DebugLevelDebug|Warn|Error`) and
`FlowMetricsEvent` (per-node `NodeMetrics{Messages, Errors, Dropped}`, at most once
per second while counters change). Publishing goes through a bounded queue
(`eventQueueSize` = 4096) drained by one dispatcher goroutine; a full queue
drops and counts (`EventsDropped`). Subscribers run on that goroutine and
must not block. The WebSocket hub re-reads `GetNodeStatuses`/`GetDebugLog`/
`GetMetrics` on subscribe because the stream may drop. Debug entries are
kept per flow in a ring of `debugLogSize` = 200; statuses until undeploy.

## Testing patterns

- `mocks_test.go`: build mocks with `funcNode{receive: ...}`, register them
  into an isolated `registry.NewNodeRegistry()` with `register`/
  `registerSink` (the metadata decides the ports), copy real types with
  `registerReal`. Register the same sink pointer you inspect later.
- `createTestEngine()` (`engine_test.go`) uses the global registry with the
  real inject/function/debug nodes; `memoryFlowStore` is the in-memory
  `FlowStore`.
- `runtime_test.go` covers routing, copies, async sends, deferred
  completion, errors, lifecycle and runtime services; `dispatch_test.go` the
  slot bound, undeploy waiting for executions, full-queue drops and
  goroutine leaks over redeploys. Keep them green when touching dispatch.
- Benchmarks: `BenchmarkFunctionChain`, `BenchmarkInjectFunctionDebug`,
  `BenchmarkSwitchFanout`, `BenchmarkSplitJoin`; update
  `docs/PERFORMANCE.md` when the hot path changes.
- Run `go test -race ./internal/engine/...` before committing.

## Rules

- No engine-wide lock, channel or log line on the per-message path.
- Wire shapes go through `internal/dto` (see `internal/AGENTS.md`).
- New optional node capabilities are interfaces or `NodeRuntime` services in
  `internal/registry`; the engine never depends on concrete node packages.
- Undeploy must always terminate: anything a node can block on watches the
  flow context, and cleanup is best effort (`closeNodes` logs, never
  returns).
