# Go—RED Architecture

## Overview

This document describes the technical architecture of Go—RED.

---

## System Architecture

One binary serves the editor and runs the flows. The diagrams in this
document are Mermaid and render on GitHub.

### Component Diagram

```mermaid
flowchart LR
    subgraph Browser
        Editor["Editor (React, web/)"]
    end
    subgraph Binary["go-red binary (cmd/go-red)"]
        HTTP["HTTP layer<br/>REST /api, WebSocket /ws, /metrics<br/>config, auth, origin policy, rate limit"]
        WebUI["internal/webui<br/>embedded editor build"]
        Engine["internal/engine<br/>flows, dispatch, events"]
        Registry["internal/registry<br/>node types, schemas, NodeRuntime"]
        Nodes["internal/nodes/*<br/>135 built-in nodes, shared base helpers"]
        NodeRED["internal/nodered<br/>flows.json import/export"]
        State["internal/state<br/>flow files, backups, quarantine"]
    end
    Disk[("dataDir/<br/>flows, backups, quarantine")]

    Editor -- "REST (writes and reads)" --> HTTP
    Editor <-- "WebSocket (events, snapshots)" --> HTTP
    HTTP --> WebUI
    HTTP --> Engine
    HTTP --> NodeRED
    Engine --> Registry
    Registry --> Nodes
    Engine --> State
    State --> Disk
```

The REST API is the only write path; the WebSocket carries events and
read-only queries (`docs/PROTOCOL.md`).

### Core Components

1. **Flow Engine** (`internal/engine`) - flow lifecycle, message routing, runtime events
2. **Node Registry** (`internal/registry`) - node types, their schemas and the `NodeRuntime` nodes talk to
3. **Nodes** (`internal/nodes/*`, shared helpers in `internal/nodes/base`) - the built-in node implementations
4. **Persistence** (`internal/state`) - the data directory layout, the flow store (versioned files, backups, quarantine), the encrypted credential store and the `localfilesystem` context store
5. **Data points and dashboards** (`internal/points`, `internal/dashboard`) - named values that flows write, and the pages that show them
6. **HTTP layer** (`cmd/go-red`) - REST, WebSocket hub, configuration, security, metrics

---

## Data Flow

Every deployed flow is a runtime (`internal/engine/runtime.go`) with its own
node instances, wiring and scheduler (`scheduler.go`):

1. Deploy builds the runtime from a snapshot of the definition: one instance
   per enabled node (`SetConfig`), and per instance and output port the list
   of instances its wires lead to. Routing never looks at the definition
   again; cross-flow targets will plug into the one ID lookup (`deliver`).
   Subflow instances are expanded here (`plan`, `scope.go`): see
   "Subflows and scopes" below.
2. A node sends with `out.Send(port, msg)` (`registry.Output`), from
   `Receive`, from `Start` (sources such as inject, tcp in) or later from a
   timer or callback. Send queues one delivery per wired target:
   the first target gets the message, every further target a deep copy, so
   concurrently running nodes never share mutable values. The editor's
   inject button (`InjectMessage`) and Link Out (`NodeRuntime.Deliver`) hand
   a message to a node's input the same way.
3. The scheduler keeps a lane (first in, first out) per node and runs the
   next message of every lane in worker goroutines, at most as many at once
   as the flow's `maxConcurrency` (default `-max-inflight`). See "Order" and
   "Full flows" below.
4. Each `Receive` gets a context with the execution timeout, derived from
   the flow's context, so undeploy cancels it. Returning reports the message
   as handled or failed (Complete and Catch nodes); a node that finishes
   later uses `registry.Defer` and holds no slot meanwhile.

```mermaid
flowchart LR
    Emit["registry.SendWait<br/>(inject, tcp in, http in, ...)"] --> R{"room?<br/>-max-messages"}
    R -- "no: wait (or lose, count, show)" --> R
    R -- yes --> L
    Inject["InjectMessage<br/>(editor; refused when full)"] --> L
    Out["out.Send(port, msg)<br/>one delivery per wire, never waits"] --> L
    L[["one lane per node<br/>first in, first out"]] --> Q[["ready queue"]]
    Q --> E1["worker: node.Receive(ctx, msg, out)"]
    Q --> E2["worker: node.Receive(ctx, msg, out)"]
    E1 --> Out
    E2 --> Out
```

**Order.** By default (`Node.processing` empty) the next message of a node
starts when `Receive` returned for the current one, or as soon as the node
called `registry.AllowNext`: a node that waits for an answer (http request,
tcp request, exec, e-mail, the extension nodes) does so once its request is
prepared, so others need not wait for it. A chain of nodes that do not wait
keeps the order of its source. `ordered` runs one message at a time until it
is complete, deferred completions included (at most the execution timeout);
`topic` does so per `msg.topic`; `parallel` runs without lanes, in any order.

**Full flows.** Sources send with `registry.SendWait`, which waits while
`-max-messages` messages are queued. So `tcp in` stops reading (the peer
waits), `mqtt in` acknowledges later (the broker holds back from QoS 1),
`http in` answers `503` when there is no room within its response timeout,
and a timer skips beats. With `config.overflow` `drop` these messages are
lost instead. Sends inside a flow never wait, because a node could wait for
room only it can make; they may exceed the limit up to 100 times, which only a
loop that multiplies messages reaches. Every loss, also of messages still
queued when a flow stops or a node is replaced, is counted per node and shown
in the debug sidebar.

**Tracked messages.** `NodeRuntime.SendTracked` is `SendWait` for a node that
keeps the message: the engine tells it once whether every node wired to the
port completed it, failed, or never got it (flow stopped, node removed). A
delivery carries this callback through lanes, deploys and handovers. The
`queue` node builds on it (and `retry`, with `ForwardTracked`, which does not
wait): `internal/queue` keeps its messages in SQLite, with
one writer that puts everything waiting into one transaction and one sync.

**Buffers.** A node whose metadata has `Buffer` can get a hidden `queue` node in
front (`internal/engine/buffer.go`), named `<node>#buffer`. The plan of a flow
leads every wire of the node through it. To the outside the two are one node:
events, counters and failed messages carry the node's ID, and the status is the
buffer's while messages wait, else the node's. After a failure the buffer calls
back what it has sent behind that message (`registry.Tracking.Void`), so nothing
overtakes it.

**Failed messages.** A flow with `config.keepFailed` stores what its nodes fail
on (`internal/engine/failed.go`), in a queue of its own in the same file. The
sender of a tracked message says with a `registry.Handling` whether it still
has the message; Catch nodes and nodes that watch failures say so with
`NodeErrorEvent.Handle`. What nobody takes care of is noted and stored by a
goroutine of the engine, so a failing node does not wait for the disk.
Without the setting it costs nothing.

**Endpoints.** `internal/nodes/httpserver` owns every port that flows listen
on. `http in` and `websocket-listener` mount an endpoint with a listener and
an access profile; the package checks each request (server policy, origin,
address, credentials, rate, roles, body size) before the node's handler sees
it. It fails closed: an endpoint without a profile answers `403` unless the
server's `httpNodes.allowAnonymous` covers it, and a reference to a missing
listener or profile keeps the endpoint from opening. The order of the checks
is in `PROTOCOL.md`.

There is no engine-wide worker pool and no engine-wide lock on the hot path;
the scheduler's own mutex is per flow and never held while node code runs.
Undeploy (and redeploy, which is
stop-then-start) cancels the flow context, discards the queue, waits for the
source nodes and the executions in flight (six seconds at most, so a node
that is stuck cannot block the API or a shutdown), then closes node resources. All
network and timing nodes honor cancellation (dial with context, deadlines
from the context, `ctx.Done()` in every wait), so a stop never leaves a
goroutine, timer or connection behind; `go test -race` and goroutine-leak
tests keep it that way.

A deploy of modified nodes (`partial.go`) keeps the flow's
scheduler, scope and unchanged instances and swaps the rest in place: the
instance map and each instance's wires are atomic pointers that senders
read without a lock; a replaced instance is retired (no new executions,
its own context cancelled, Start and running executions awaited, event
subscriptions removed, Close) before the new wiring is stored and the new
instances start. The scheduler holds messages for a replaced instance
meanwhile and hands them to its successor in order. Anything outside the nodes themselves (environment,
groups, concurrency, subflow scopes) changing means a full redeploy.

### Subflows and scopes

Subflows (`engine.Subflow`) are global definitions; a node of type
`subflow:<id>` places one. Deploy copies every subflow a flow uses
(transitively) into its snapshot, so editing a subflow changes nothing
that runs until the flows using it are deployed again (they are marked as
changed). `plan` expands each instance into its inner nodes, with full IDs
`<instance>/<inner>` (nested: `a/b/c`). The instance itself, its input
and each of its outputs become virtual nodes that are collapsed before the
wiring is built, so a message goes straight from one real node to the
next at no extra cost.

Every instance opens a scope below the scope it sits in (the flow is the
root scope). A scope has its own event bus (Catch, Status and Complete see
only their scope; nodes see local IDs), its own flow context, and an
environment: the instance's property overrides over the subflow's
defaults, then the environment of the instance in its parent scope. A
node's lookup is NR_* built-ins (`NR_NODE_ID`, `NR_FLOW_NAME`,
`NR_SUBFLOW_PATH`, ...), then its groups' variables (innermost first), then
its scope, ending in the parameters of the server (`internal/parameters`), the flow's environment and the process.
A property that is `${NAME}` gets its value from the same lookup, once, when the node
is made (`registry.NodeMetadata.ResolveEnv`): the definition keeps the reference, and a
runtime the set of parameters it started with, so that all nodes of a flow agree. An error no
Catch node in a subflow handles is passed to the parent scope as an error
of the instance node. `Deliver` resolves IDs within the scope, `GetNode`
in the scope, then outwards, so config nodes of the flow work inside
subflows, and last among the shared config nodes. A target `flowId:nodeId` reaches a top-level `link in` of another
running flow: the engine publishes the running flows in an atomic table on
every deploy and undeploy, which nodes read without the engine lock (a
deploy holding the lock waits for running nodes, so taking it there would
deadlock). `link call` keeps its waiting calls in a process-wide table
keyed by the event ID on the message, see `docs/PROTOCOL.md`.

Links to other servers (`remote link in/out/call`, shared code in
`internal/nodes/remotelink`) go through the `mqtt-broker` node instead of the engine. They receive
with `mqttin.Source`, which is `mqtt in` without its settings, and send behind the buffer
that output nodes have.

### Shared config nodes

Config nodes for all flows (`internal/engine/shared.go`) are the nodes of a
flow of their own, `_shared`, with a runtime that always exists. Storage,
masking of secrets, history and the REST API treat it as a flow; the lists of
flows, the counts and the metrics leave it out. Every node instance remembers
which config nodes it asked for (`GetNode`), found or not. That is how a
deploy knows the users of a changed shared node in all running flows,
including those that reach it through a subflow, a variable or another config
node. It prepares the new instances first, so that a failure changes nothing,
then ends the users, replaces the shared nodes, and starts the users again
from the definition they were deployed with.

Connections are therefore shared by nodes that come and go: a consumer has to
take back what it registered when its context ends (`mqttbroker.Subscribe`
and `OnMessage` return the function for it).

### Flow lifecycle

A flow definition (what the editor edits and the flow store persists)
and a running instance (a snapshot taken at deploy time) are separate
objects; editing never touches what runs until the next deploy.

```mermaid
stateDiagram-v2
    [*] --> draft: POST /api/flows, import, load from disk
    draft --> draft: PUT /api/flows/{id} (autosave of the definition)
    draft --> running: deploy - snapshot, init nodes, start dispatcher and emitters
    running --> running: PUT (definition changes, instance untouched;<br/>updatedAt > deployedAt lights Deploy)
    running --> running: deploy again = stop old instance, start new one
    running --> draft: undeploy - cancel context, wait for emitters and executions, Close nodes
    draft --> error: deploy fails (node init) - reason in the debug feed
    error --> running: deploy after the fix
    running --> [*]: DELETE (stops first)
    draft --> [*]: DELETE
```

Flows that were running, and those whose last deploy failed, are deployed
again at startup (`LoadAllFlows`). A flow with edits that were never deployed
runs as it did before: every deploy is kept (`engine.DeployLog`, implemented by
`internal/deploys`), and `RollBack` goes back to any of them. `PROTOCOL.md`
(*Earlier deploys*) says what is kept and what happens to secrets.

---

## Design Decisions

### Why Go?

- Goroutines for lightweight concurrency
- Channels for safe communication
- Interfaces for flexible plugin system
- Compilation for fast execution
- Standard library support for HTTP/WebSocket

### Why React?

- Component-based architecture
- Rich ecosystem (React Flow for flow editor)
- TypeScript for type safety
- Large developer community

---

## Performance Considerations

The numbers in `docs/PERFORMANCE.md` come from `go test -bench` in
`internal/engine` (inject → function → debug, switch fan-out, split → join)
against real nodes; run them before repeating any throughput claim. Per
hop the engine costs one queue send, one goroutine and one message clone;
the JavaScript function node dominates every flow that uses it.

## Configuration, security and persistence

`cmd/go-red` reads its configuration from defaults, an optional YAML file,
`GORED_*` environment variables and flags, in that order of precedence
(`config.go`). The HTTP layer (`auth.go`) applies an origin policy to every
request (same origin always, `-allowed-origins` for others, with CORS
headers), an optional bearer token on the API, the WebSocket handshake and
`/metrics`, and a per-client rate limit on import and deploy. Without a
login configured, `setup.go` keeps the server on the loopback address, or
locked until the first user exists; `listen.go` opens the port, with TLS if
set. `ops.go`
serves `/api/version` and a hand-written Prometheus exposition of the
engine's counters. `docs/PROTOCOL.md` lists every knob.

`internal/state` writes one file per flow atomically (temp file, fsync,
rename), stamps a `schemaVersion` and migrates older files through a chain
of small functions on load; the previous version of a file is kept in
`backups/` (rate limited and pruned) and files that cannot be parsed are
moved to `quarantine/` at startup.

**Credentials.** Secret properties (schema widget `credential`) stay in the
engine's definitions for deploy, but leave the engine only masked
(`"__PWRD__"`) or not at all (exports). `state.CredentialFlowStore`, the
engine's flow store, moves them out of every flow it saves into the
AES-256-GCM encrypted `credentials.json` and back in on load; flow files
that still hold secrets in the clear are cleaned on load, backups and
quarantined files once at startup (`state.ScrubSecrets`).

**Context.** Node, flow and global context live in named context stores
(`EngineConfig.ContextStores`, configured like Node-RED's `contextStorage`):
`memory` (`registry.MemoryStorage`) or `localfilesystem`
(`state.FileContextStorage`, JSON files under `context/<store>/`, written in
the background every `flushInterval` and on undeploy and shutdown). A store
hands out the same context per scope instance, so context survives a
redeploy; deleting a flow, or removing a node and redeploying, deletes it:
each deploy calls `ContextStorage.Clean` with the node IDs of the new
definition, and `localfilesystem` looks at its files too, so context of
nodes removed while the server was down goes as well.
Nodes pick a store per access: `flow.get(key, "file")` in the Function node,
`#:(file)::key` in typed values (Change, Switch, ...). Both copy values on
the way in and out, so changing a message never changes the context.

---

### Fleet

`internal/fleet` has both sides. The `Agent` of a server dials the hub's
WebSocket, sends a report when `fleetStatus` (`cmd/go-red/fleet.go`) says
something new, and tries again when the connection ends; no flow waits for it.
The `Hub` keeps who joined (on disk, secrets as hashes) and the last report
(in memory).

A hub can ask to look: at the log (`internal/logtail`
keeps the last lines) or the debug output of a flow. The administrator of the
server allows each of them (`Agent.Allow`), and the server checks it on every request and
again when it changes. A `Feed` holds what was not sent yet, within limits:
whoever fills it never waits, and what does not fit is counted. One goroutine of the agent
reports, answers and sends the parts, so nothing on the connection overlaps.

A hub can also offer flows (`Rollouts`, `rollout.go`), if the administrator allows
that too. The hub decides which server is next, the server everything else: `trials`
(`trial.go`) fetches the content, and an `Installer` (`cmd/go-red/rolloutedge.go`)
checks it, notes what runs now, installs it and says what is wrong during the
trial. The state is on disk before anything changes. After a crash during the trial those flows
are not started (`interruptedFlows`, before `LoadAllFlows`) and then put back,
so a flow that brings the server down does so once. What was before are
kept deploys (`internal/deploys`), and going back is a rollback like that of a user.

In a standby group the hub also decides whether a server runs its flows. `Standbys`
(`standby.go`) gives a lease to one member; `duty` (`duty.go`) asks for it, and
stops the flows when it ran out. It has its own goroutines: one watches the
time, one writes, and one switches the engine, because a deploy can hold the engine's
lock and a broken line can block a write. Answers are handled where they are read.
`FlowEngine.Fence` therefore needs no lock: it cancels the context all flows
run in. `SetPassive` (`internal/engine/passive.go`) then waits for the nodes and
puts runtimes that are ready but not started in their place, so everything else
works on a reserve as it does elsewhere. Flows with `runOnReserve` do not take part: their
contexts do not descend from the one that `Fence` cancels, nor do those of the
shared config nodes they use (`hotSharedLocked`), and only the other shared nodes are replaced.
A `leader gate` in such a flow asks `NodeRuntime.Leads` for every message, which
looks at the lease and the clock without waiting for a deploy.

## Frontend Architecture (Web UI)

The editor in `web/` is a React 18 + TypeScript app built with Vite. Its
state lives in Zustand stores under `web/src/store/`; there is no React
context for application state.

| Store | Holds | Notes |
|---|---|---|
| `flowStore` | flow list, the open flow's **working copy**, undo/redo history, save versions, deploy | the only place that edits a flow; each edit applies a pure function from `lib/flowDocument.ts`, autosave is `store/autosave.ts` |
| `nodeTypesStore` | the node type catalogue (`GET /api/nodes`) | read-only |
| `editorStore` | selection, open config tray, sidebar tab, dialogs | UI-only, never persisted |
| `runtimeStore` | node status, per-node counters and the debug feed the server pushes for the subscribed flow | server-owned, read-only for the UI; filled by `flow:snapshot` and runtime events (`store/bindServerEvents.ts`) |
| `contextStore`, `libraryStore`, `projectStore` | context values, library entries, saved versions | loaded when their panel or dialog opens; their writes go through REST |
| `notificationStore` | toasts | raised from stores and components alike |

### One write path

Every edit (add/move/remove node, connect, configure, rename) mutates the
working copy in `flowStore` and is recorded in the undo history. A debounced
`PUT /api/flows/{id}` (600 ms after the last edit, flushed before deploy,
on flow switch and on page unload) saves the working copy as the flow's
**draft definition**. The running instance is only replaced on
`POST /api/flows/{id}/deploy`, which the engine serves from a snapshot of
the definition. Consequently:

- nothing is ever lost to a reload: the draft is what the server holds;
- the Deploy button lights up when the draft differs from what is running
  (`updatedAt > deployedAt`, or a local edit since the last deploy); its
  menu deploys every modified flow, restarts every running flow and
  chooses whether a running flow restarts every node or only the modified
  ones (remembered in the browser);
- open tabs follow each other: without unsaved edits a tab loads what
  another one saved. Each save sends the `revision`; when somebody else was
  faster (`409`), the server merges both versions (`internal/flowmerge`) and
  the tab saves the result. `ConflictDialog` asks only about what both
  changed differently. Undo takes back only one's own changes;
- the WebSocket carries no mutations. It is an event and query channel:
  `flow:status`, `flow:list` and `flow:delete` go to every client after REST
  mutations and runtime changes; the client `subscribe`s to the open flow,
  receives a `flow:snapshot` (node status, counters, debug history) and from
  then on `node:status`, `debug:message`, `flow:metrics` and `flow:failed` for that flow;
  `message:send` is the inject action, `flow:get`/`state:sync` are read-only
  queries. Exactly one connection per browser tab (`lib/wsClient.ts`); after
  a reconnect the client subscribes again and the snapshot catches it up.
  Every message is listed in `docs/PROTOCOL.md`.

### Runtime feedback

The engine publishes typed events (`internal/engine/events.go`): flow
status, node status, debug entries and per-node counters. Publishing is
non-blocking (bounded queue, one dispatcher goroutine, drops are counted),
so a slow client can never slow a flow down. The engine also keeps what a
late client needs to catch up: the last 200 debug entries per flow, the
latest status per node and the counters since deploy; the WebSocket handler
turns that into the `flow:snapshot` answer to `subscribe` and forwards live
events only to subscribed clients. Nodes report status through
`NodeRuntime.Status` (Node-RED style `fill/shape/text`) and the Debug
node writes to the sidebar through `NodeRuntime.Debug` instead of stderr;
node execution errors become error entries in the same feed. In the UI the
canvas shows the status under the node, the Info tab shows status and
counters of the selected node, and the Debug tab is the live feed with
filter and clear.

```mermaid
sequenceDiagram
    participant N as Node (Receive/Start)
    participant E as Engine (events.go)
    participant H as WebSocket hub
    participant C as Editor (runtimeStore)

    C->>H: subscribe {flowId}
    H->>E: GetDebugLog, GetNodeStatuses, GetMetrics
    H-->>C: flow:snapshot (history, statuses, counters)
    N->>E: NodeRuntime.Status / Debug / Warn / Error
    E->>E: remember (ring buffer, latest status, counters)
    E-)H: event (non-blocking queue, own dispatcher goroutine)
    H-->>C: node:status / debug:message
    loop every second
        E-)H: flow:metrics (only when counters changed)
        H-->>C: flow:metrics
    end
```

### Canvas

`@xyflow/react` (v12) renders the working copy. Node positions are written
back to the store once per drag; store updates that arrive mid-drag keep the
dragged node's on-screen position, the current selection and xyflow's
measured node sizes (a node without a measurement is hidden until xyflow
re-measures it, so the merge never drops it).

### Editing ergonomics

Everything that edits several nodes at once is a store action in
`store/editorActions.ts` or `flowStore`, never canvas-local state, so undo,
autosave and the keyboard, the context menus and the tab menu all share one
implementation:

- **Clipboard** (`lib/clipboard.ts`): copy/paste/duplicate keep a JSON
  clip of nodes and the connections between them in memory and in
  `localStorage`, so it works across flows and browser tabs; pasting mints
  new ids, remaps the connections, offsets the nodes and selects them.
- **Layout** (`lib/layout.ts`): snap-to-grid (20 px), align and distribute
  the selection, and an auto-layout of the whole flow with dagre (left to
  right, ordered by the wires). Arrow keys nudge the selection by 1 px,
  with Shift by one grid step.
- **Context menus** (`components/ContextMenu.tsx`) on nodes, selections,
  wires and the empty canvas; a double-click on the canvas opens
  **Quick-Add** (`components/QuickAdd.tsx`, search and Enter); a click on a
  palette entry adds the node in the middle of the visible canvas; dropping a
  palette entry or an unconnected node onto a wire splices it in
  (`insertNodeOnEdge`, `spliceNodeIntoEdge`).
- **Shortcuts** (`hooks/useEditorShortcuts.ts`): `Ctrl+Z/Y`, `Ctrl+S`
  deploy, `Ctrl+C/V/D`, `Ctrl+A`, `Ctrl+F` palette search, `Ctrl+E`
  export, `Space+drag` pans, `+`/`-` zoom, `?` opens the reference
  (`components/ShortcutHelp.tsx`). Shortcuts, `Delete`/`Backspace` and
  the arrow keys are ignored while typing, with focus in a dialog (such as
  the edit tray) and while a modal dialog is open (`lib/keyboard.ts`), so
  they never act on the canvas behind it.
- **Flow tabs** (`components/FlowTabs.tsx`): double-click renames inline,
  dragging reorders (persisted as `Flow.order`, see `docs/PROTOCOL.md`),
  the context menu duplicates or deletes, and a dot marks flows that
  changed since their last deploy.

### Search, comparison, library and versions

- **Search and config nodes** ask the server (`GET /api/search`,
  `GET /api/config-nodes`), because the editor holds only the open flow.
- **Config nodes of all flows** (`store/sharedStore.ts`) are held beside the
  open flow. They are saved at once, not with its autosave and not undoable;
  an overtaken save is applied again, and an edit tray asks before it replaces
  what somebody else changed in the same node. They are on no canvas: the
  Config nodes tab adds, opens, deploys and deletes them, and the tray of a
  config node moves it between "this flow" and "all flows".
- **Comparison** (`lib/flowDiff.ts`) works on two flow documents. The same
  view shows the draft against the deployed snapshot and one saved version
  against another.
- **Library** (`internal/state/library.go`) keeps flow parts, function code
  and templates as files in the data directory. `internal/examples` adds the
  flows that come with the program; they are embedded library entries.
- **Project** (`internal/history`, `internal/flowmerge`,
  `cmd/go-red/project*.go`): versions are commits in `<dataDir>/project`,
  made with go-git. `history` knows Git and nothing of flows; `flowmerge`
  merges two versions of a file by content and knows neither Git nor the
  engine. The drafts in the engine are the working copy: switching and
  merging compute the files, `applyProject` writes them through the engine
  and puts everything back when one is refused, and only then the branch
  moves. See `docs/PROTOCOL.md`, "Project".

### Data points and dashboards

Flows and dashboards meet only in data points (`internal/points`). A `point`
node writes through `NodeRuntime.WritePoint`; the engine knows just the
interface `registry.PointSink`. Writing takes the lock of that one point and
marks it in the subscriptions that watch it, so a slow browser never holds
up a flow: the goroutine of its socket (`cmd/go-red/dashboards.go`) takes the
newest values when it is ready. While the node runs it is attached to the
point (`AttachPoint`), which is how a dashboard knows that a source stopped.

Commands go the other way: `Manager.Operate` hands the wanted value to the
`command` nodes that listen (`NodeRuntime.ListenPoint`) and marks it as
pending; the next matching write confirms it, a timer ends the wait. Wanted
and actual value are separate all the way to the browser, so no page claims
a state the device has not reported.

The dashboard page (`web/src/dashboard/`) is a second Vite entry
(`dashboard.html`, served for `/d/...`) without the editor's code. "Show on
dashboard" (`showOnDashboard` in `store/editorActions.ts`) creates point,
node, wire and tile, and deploys the new node only if the flow ran without
open changes.

`internal/timeline` keeps the history of points that ask for one. A point
hands its value to a `Series`, which only touches memory; one goroutine
writes to SQLite in batches, so no flow waits for the disk. A mark says when
the last writer went, which is how a chart knows a gap. The chart
(`web/src/dashboard/Chart.tsx`, uPlot) is a chunk that the first chart loads.

`internal/notices` holds what `notify` and `ask` nodes put on the pages
(`NodeRuntime.Notify`, `Ask`; the engine knows only `registry.NoticeSink`).
`Ask` returns at once and calls back with the answer or when the time is up;
meanwhile the `ask` node keeps its message open with `registry.Defer`. Pictures of points do not travel through the socket:
it carries an ID, and the page fetches the picture when it is ready for one.
The `alarm` node posts notices with an `Acknowledge` callback; its state is
in `internal/nodes/alarm/state.go`, free of clocks and messages, and is kept
in the node's context. `counter` (`meter.go`) and `aggregate` (`series.go`)
are built the same way. `escalate` has its rules in `due`, which only
needs a time; `Start` sends what it returns and takes back what the stopping flow
no longer took. A `notify-channel` node has one goroutine that sends for all
`notify` nodes, so that messages keep their order and those that wait share a
request.
Custom tiles run in a sandboxed iframe (`web/src/dashboard/sandbox.ts`); the
page passes them the points they list and takes nothing back but a height.

Rights are one string per login (`adminauth.Permission`); `allowed` in
`cmd/go-red/auth.go` is the only place that decides, and closes everything it
does not list to dashboard users; `rules` in `rights.go` says what each
route that changes something needs. Which area a flow is in belongs to the
logins, not to the flow, so nobody gives themselves rights by editing or importing one. A sign-in through a provider
(`cmd/go-red/oidc.go`) ends in a token like every other login; its session
stays in memory and is confirmed at the provider while it is used. The same database keeps the log of commands
(`timeline.Store.Log`), written in the same batches as the history.

Dashboards are edited in that page (a chunk of its own, loaded on demand).
The draft lives in the browser with undo and stays there when editing is
closed; publishing replaces the dashboard
as a whole under a revision check (`Store.Publish`), and `Watch` sends the
result to every open page.

### Import and export

The export dialog offers Go-RED's own JSON or a Node-RED `flows.json`; the
import dialog accepts both and shows a preview (format, number of tabs,
node types without a Go-RED counterpart) before it posts the file. The
conversion is server-side in `internal/nodered` (one flow per tab, wires to
connections, config nodes without a tab to shared ones, per-type
property mapping, warnings for what could not be mapped); the protocol
document lists the mapping.

### Editing nodes

The edit tray (`components/NodeEditTray.tsx`) is generated from the node
type's `configSchema` (schema v2, see `docs/PROTOCOL.md`): `src/schema`
resolves labels, widgets, order, groups and visibility, and validates the
config (required, min/max, pattern, select values, typed inputs, list
items) on every change; *Done* is enabled only while the form is valid.
Widgets live in `components/config/` (text, number, select, typed input,
a parameter instead of a value, CodeMirror 6 code and JSON editors with `msg.` completions, rule lists with
drag ordering, key/value maps, durations with unit conversion, node
references). Output ports can depend on the config (`outputsFrom`): the
canvas draws and labels them, and saving a node drops the connections on
ports that no longer exist in the same undo step. Node `description`
(Markdown) and the type's `help` are shown in the Info sidebar; disabled
nodes are kept in the flow but skipped by the engine.

```mermaid
flowchart TD
    M["registry.NodeMetadata<br/>type, name, category, icon, help,<br/>inputs/outputs, outputsFrom"] --> S["Schema (v2)<br/>properties, required"]
    S --> P["Property<br/>type, label, description, order, group,<br/>widget, options, min/max/pattern,<br/>items (list schema), nodeTypes, visibleWhen"]
    M -- "GET /api/nodes" --> G["web/src/types/generated.ts<br/>(go generate)"]
    G --> R["src/schema<br/>resolve widgets, order, visibility;<br/>validate on every change"]
    R --> T["NodeEditTray.tsx<br/>widgets in components/config/"]
    R --> Ports["canvas ports<br/>outputsFrom → handles and labels"]
    T -- "config JSON" --> Store["flowStore → PUT /api/flows/{id}"]
```

### Look and theme

All colors are design tokens (`web/src/styles/tailwind.css`): CSS custom
properties with a light and a dark value each, mapped to Tailwind utilities
(`bg-panel`, `text-muted`, `border-line`, `bg-accent`, `bg-cat-input`, ...).
Components never use raw grays, so the theme switch (`lib/theme.ts`: system
preference by default, user choice in the main menu, persisted) needs no
per-component work; `index.html` applies the stored theme before the first
paint. `src/test/tokens.test.ts` parses the stylesheet and fails when a
text/background pair drops below 4.5:1 or a category fill would not carry
white text. Node types name a Lucide icon (`NodeMetadata.icon: "timer"`);
`components/icons.ts` holds the curated set and the per-category fallback.
Nodes are 36 px cards with an icon well, round ports in the node color,
accent outline on selection and stripes when disabled (`.gr-node*` rules);
wires pulse briefly when `flow:metrics` reports traffic on their source.
`/styleguide` renders tokens, categories, node states, widgets and debug
entries in both themes from the real components.

### Routing and language

`/flow/:id` is the URL of an open flow; a reload restores it (the server
falls back to `index.html` for client routes). UI strings come from
`web/src/i18n/` (English default, German), selectable in the main menu.
