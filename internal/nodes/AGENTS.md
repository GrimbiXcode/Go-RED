# internal/nodes — built-in nodes

One Go package per node type, each self-registering into the global registry from
`init()`. Node packages import `internal/registry`, `internal/nodes/base`,
`internal/typedvalue` and, in a few cases, a sibling node package; never
`internal/engine`. The general guide is `docs/NODE_DEVELOPMENT.md`; the field reference
for schemas is `docs/PROTOCOL.md`, "Node schemas".

## Layout

```
internal/nodes/
├── AGENTS.md
├── schema_test.go        checks every registered node's metadata (see below)
├── base/                 shared helpers: config.go, context.go, typed.go, values.go
├── mailutil/             server connection, login and OAuth of the e-mail nodes
├── httpserver/           ports, routes and access checks of HTTP endpoints
├── framefields/          the table of fields of buffer parser and buffer builder
├── nodetest/             test helpers: Recorder, Run, Single, Ports, Start, Runtime
└── <package>/            node.go, node_test.go, ctx_test.go for network/timing nodes
                          (httpin also has body.go, schema.go and response_handle.go)
```

Registered type, package and interfaces (`I` = `InputNode`, `S` = `Starter`,
`O` = `Opener`, `C` = `Closeable`, `R` = `EagerlyReadyNode`; every node is a `registry.Node`):

| Category | Type → package (interfaces) |
|---|---|
| `input` | `inject` (I S C), `certificate check` → `certcheck` (I S O), `fleet status` → `fleetstatus` (I S O), `scheduler` (S) |
| `output` | `debug` (I) |
| `function` | `function` (I S C, goja), `change` (I), `range` → `rangenode` (I), `rbe` (I), `template` (I), `delay` (I S C), `trigger` (I C), `alarm` (I S O), `escalate` (I S O), `counter` (I O), `aggregate` (I S O C), `watchdog` (I S O), `validate` (I), `deduplicate` (I S O), `instance` (I), `shift` (I), `state machine` → `statemachine` (I S O), `oee` (I S O), `unit` (I), `health` (I S O C), `leader gate` → `leadergate` (I S), `exec` → `execnode` (I S) |
| `parser` | `json` → `jsonnode`, `yaml` → `yamlnode`, `csv` → `csvnode`, `xml` → `xmlnode`, `html` → `htmlnode`, `buffer parser` → `bufferparser`, `buffer builder` → `bufferbuilder` (all I) |
| `flow-control` | `junction` (I), `comment` (–), `catch` (S R), `status` (S R), `complete` (S R), `link in` → `linkin` (I, via Deliver), `link out` → `linkout` (I), `link call` → `linkcall` (I C), `remote link in` → `remotelinkin` (S O), `remote link out` → `remotelinkout` (I), `remote link call` → `remotelinkcall` (I S O), `switch` → `switchnode` (I), `split` (I), `join` (I S C), `sort` → `sortnode` (I), `batch` (I S C), `retry` (I S O), `circuit breaker` → `circuitbreaker` (I S O) |
| `storage` | `file` (I S), `file in` → `filein` (I S), `watch` (S), `sqlite` → `sqlitenode` (I), `sql query` → `sqlquery` (I S), `sql insert` → `sqlinsert` (I S C), `influxdb write` → `influxwrite` (I S C), `influxdb query` → `influxquery` (I S), `sftp`, `s3` (I S), `sftp in`, `s3 in` (S O) → `filetransfer`, `queue` → `queuenode` (I S O C) |
| `network` | `http in` → `httpin` (S), `http response` → `httpresponse` (I S), `openapi` (I), `idempotency` (I S O), `http request` → `httprequest` (I S), `mqtt in` → `mqttin` (S), `mqtt out` → `mqttout` (I), `kafka in` (S O), `kafka out` (I) → `kafka`, `websocket in` → `websocketin` (S), `websocket out` → `websocketout` (I), `tcp in` → `tcpin` (S), `tcp out` → `tcpout` (I S C), `tcp request` → `tcprequest` (I S C), `udp in` → `udpin` (S), `udp out` → `udpout` (I), `e-mail` → `emailout` (I), `e-mail in` → `emailin` (I S), `serial in` → `serialin` (S), `serial out` → `serialout` (I S), `serial request` → `serialrequest` (I S), `feedparse` (S) |
| `dashboard` | `point` (I S), `command` (S), `notify` (I S), `ask` (I C) |
| `protocol` | `modbus read` → `modbusread` (I S), `modbus write` → `modbuswrite` (I S), `opcua read` → `opcuaread` (I S), `opcua write` → `opcuawrite` (I S), `opcua subscribe` → `opcuasubscribe` (S), `opcua method` → `opcuamethod` (I S), `opcua browse` → `opcuabrowse` (I), `s7 read` → `s7read` (I S), `s7 write` → `s7write` (I S), `logix read` → `logixread` (I S), `logix write` → `logixwrite` (I S), `bacnet read` → `bacnetread` (I S), `bacnet write` → `bacnetwrite` (I S), `bacnet subscribe` → `bacnetsubscribe` (S), `bacnet discover` → `bacnetdiscover` (I O C), `knx in` → `knxin` (S), `knx out` → `knxout` (I S), `knx read` → `knxread` (I S) |
| `config` | `http-listener` → `httplistener`, `http-auth` → `httpauth`, `http-login` → `httplogin` (O), `http-client` → `httpclientnode` (O C), `notify-channel` → `notifychannel` (O C), `on-call` → `oncall`, `work-calendar` → `workcalendar`, `kafka-cluster` → `kafka` (O C), `sftp-server`, `s3-bucket` → `filetransfer` (O C), `modbus-device` → `modbusdevice` (O C), `s7-plc` → `s7plc` (O C), `logix-plc` → `logixplc` (O C), `bacnet-network` → `bacnetnetwork` (O C), `bacnet-device` → `bacnetdevice` (O C), `knx-gateway` → `knxgateway` (O C), `opcua-endpoint` → `opcuaendpoint` (O C), `sql-connection` → `sqlconnection` (O C), `influxdb-connection` → `influxconnection` (O C), `tls-config` → `tlsconfig` (O C), `http proxy` → `httpproxy`, `mqtt-broker` → `mqttbroker` (C), `websocket-listener` → `websocketlistener` (O C), `websocket-client` → `websocketclient` (C), `sqlitedb` (C), `serial-port` → `serialport` (C) |

Package names differ from the registered type where the type is a Go keyword
(`switch`, `range`) or would shadow an import (`exec`, `json`, `yaml`, `csv`, `xml`,
`html`, `sort`); `NodeMetadata.Type` and the factory key stay the Node-RED name.

A new node must be blank-imported in `internal/packs` (`core.go`, or the file of a
pack that the build tag `core` leaves out; then also in the table in `packs.go`).
`packs_test.go` fails if it is in none.

## Registration and the node contract

`internal/nodes/debug/node.go` (sink), `switchnode` (several ports), `split`
(several messages), `delay` (asynchronous, `registry.Defer`, `Close`) and
`catch` (event subscriber) are the reference implementations. The shape every
node follows:

```go
func init() {
    err := registry.GetGlobalRegistry().RegisterFactory("my-type",
        func() registry.Node { return &Node{} },   // no arguments; config comes via SetConfig
        registry.NodeMetadata{ID: "my-type", Type: "my-type", Name: "...", Description: "...",
            Category: "...", Icon: "...", Inputs: ..., Outputs: ..., ConfigSchema: ..., Help: "..."})
    if err != nil { panic(err) }
}
```

- `SetConfig` is called once at deploy with the JSON-decoded editor config
  (numbers are `float64`); read it with `base.Config` accessors or
  `base.Decode`, validate, and return the error. It is the only validation
  step; there is no `GetConfig`.
- A node with an input port implements `Receive(ctx, msg, out)`: it owns
  `msg`, may change it and sends with `out.Send(port, msg)` — any number of
  messages, on any port (index into `Outputs`, or the element index for
  `OutputsFrom`), now or later from timers and callbacks. Every message but
  the last derived from one input is a `registry.CloneMsg` copy. Returning an
  error fails the message (counter, debug entry, Catch nodes).
- A node that holds a message and finishes later calls `registry.Defer(ctx)`
  and the returned `done(err)` (delay).
- Messages of a node run one after the other. A node calls
  `registry.AllowNext(ctx)` before it waits for something the next message
  need not wait for (`httprequest`, `execnode`, `mqttout` after Publish);
  nodes whose effects must stay in order (`filenode`, `sqlitenode`, `tcpout`)
  do not.
- Sources (`watch`, `tcpin`, `httpin`, ...) implement `Start(ctx, out)`: block
  until `ctx` is done, close the listener or subscription, stop sending.
  They have no `Receive`. They send with `registry.SendWait`, never from
  `Receive`; a callback that must not block uses `base.Inbox` (`mqttin`,
  `udpin`, `serialin`).
- An output node with a buffer on disk (`mqttout`, `httprequest`, `sqlquery`, `sqlinsert`:
  `base.Buffer`, `base.AddBuffer`) gets a message again until it returns no error. It returns
  `registry.Permanent(err)` if the message itself is at fault, not its settings.
- Implement `registry.Closeable` when you hold connections, timers or queued
  work (`delay`, `trigger`, `batch`, `join`, the config nodes). Work that
  outlives `Receive` must not use `Receive`'s context.
- Event subscribers (`catch`, `status`, `complete`) implement
  `EagerlyReadyNode` and call `registry.SignalReady(ctx)` right after
  subscribing in `Start`.
- Report state with `rt.Status(registry.Status{Fill, Shape, Text})` (the
  node picks the colour: red error, yellow connecting, green connected/
  listening, grey otherwise), warnings with `rt.Warn` and non-fatal errors
  with `rt.Error(err, msg)`.
- Link Out reaches Link In with `rt.Deliver(nodeID, msg)` (`flowId:nodeId`
  across flows); Link Call waits for a Link Out in return mode, which calls
  `linkcall.Return`.
- Sequence metadata is a plain `"parts"` key on the message (`split`, `join`,
  `sortnode`); the engine adds `_msgid`. `split` writes each part back into the
  msg property it split (a flow/global one goes to `payload`) and records the
  path in `parts.property`; `join` reads the parts and writes the result there.
  With a time limit it marks what it sends too early with `msg.incomplete {received, count}`.
  `filein` sends the lines or pieces of a file from its own goroutine as the flow has room for
  them, and calls `done` of the message that asked for them after the last.
- Byte streams: `internal/nodes/tcputil` cuts one into telegrams (`Framing`, `Reader`) and
  keeps the connections that `tcp out` answers on. `base.Delimiter` reads separators such as
  `\r\n` or `\x03`.
- Errors nobody caught: `rt.OnUncaught` (`catch` with `uncaught`) is called after all
  `OnError` handlers, and only if none of them took the error (`evt.Handle`).

`schema_test.go` checks that the implemented interfaces match the ports: a
node with an input port is an `InputNode`, a source a `Starter`, a config
node neither.

## Context cancellation

The engine cancels a node's context on undeploy, redeploy and per-node timeout, then
waits for the execution before closing resources. A node that ignores its context holds
undeploy up and can leak. Rules (details in `docs/NODE_DEVELOPMENT.md`, "Context
cancellation"): dial with a context (`DialContext`, `http.NewRequestWithContext`),
derive deadlines from `ctx.Deadline()`, never `time.Sleep` (select on a timer and
`ctx.Done()`), return from `Start` and close listeners when `ctx` ends, release queued
work in `Close()`, wrap the context error so `errors.Is(err, context.Canceled)` works.
Every network or timing node has a `ctx_test.go` proving that a cancelled context makes
`Receive` return promptly and `Start` return after cancel; add one for a new such node.

## Config nodes

`Category: "config"`, no ports, referenced by ID from a consumer's string property
(`Widget: registry.WidgetNodeSelect` with `NodeTypes`). The consumer resolves the live
instance lazily with `rt.GetNode(id)` inside `Receive`/`Start` and type-asserts a small
interface exported by the config package: `mqttbroker.Broker`, `tlsconfig.Provider`,
`sqlitedb.Database`, `serialport.Port`,
`httpproxy.Provider`; `websocketin`/`websocketout` reach `websocketlistener`/
`websocketclient` the same way, the listener as the concrete type, because its clients
have names (`SendTo`, `OnClient`, `Client.Msg`). Deploy launches `Start` goroutines without ordering, so a
config node must be usable when `Open` (or `SetConfig`) returns: `mqttbroker` and
`websocketclient` connect in `Open`, and they implement `Closeable`, not `Starter`.

A config node may be shared by all flows (`internal/engine/shared.go`) and outlive the
nodes that use it. Whatever a consumer registers on it must be taken back when the
consumer's context ends: `Broker.Subscribe` and `OnMessage` return the function for it
(`base.Handlers` keeps such a list). Callbacks must not wait for a flow.

## Inject schedules

`inject` compiles its `repeat` mode into a `schedule` (`Next(time)`): `interval`
(every `interval` ms; 0 = never, also what a config without `repeat` means),
`time`, `between` and `cron`, the last three as a `Cron` (`cron.go`, a small
parser with `Next` and no dependency, for the syntax of cronosjs, Node-RED's
cron library: 5 to 7 fields, `@daily` and the like, wrap-around ranges, `L`,
`LW`, `W`, `#`; `cron_cronos_test.go` holds times computed with cronosjs). `InjectConfig.CronExpression`
turns `time`/`between` into the crontab shapes Node-RED writes. All waiting
goes through the node's `Clock` (`Now`, `After`); `schedule_test.go` drives a
fake clock instead of sleeping.

## Shared process-wide services

- `httpclient` (no node) is how `http request` and others reach a server: `Connection`
  (TLS, proxy), `Login`, and `Shared`, the client of `http-client` with its base address,
  connections and pause after failures.
- `http response` never writes to the client itself: it hands a `httpin.Reply` to the
  `ResponseHandle` in the message, and the goroutine of the request in `httpin` writes it.
  `OnReply` hears of the answer, also if the client is gone.
- `httpserver` (no node) owns the ports of `http in` and `websocket-listener`:
  `GORED_HTTP_NODE_PORT` (default 1880, `0` for a random port in tests), separate from the
  editor's `-port`, and those of `http-listener` nodes. A node that serves HTTP takes its
  properties from `ListenerProperty`/`AuthProperty`/`RolesProperty`, calls `Resolve`, then
  `Mount`, and shows `Mounted.Closed()` in red. Never open a port or a mux beside it: the
  checks before the handler (policy, credentials, limits) are what keeps endpoints shut.
  Nothing is open without `httpserver.SetPolicy`, in tests too.
- `httpauth` implements `httpserver.Profile`. A new method needs its secrets in
  `SecretHeaders`, errors that name no secret, and comparisons in constant time.
  Return `NoCredentials` when there are none and `Denied` when they are wrong (only that counts
  against the rate limit), and add it to `BrowserCredentials` if browsers send it by themselves.
- `httpclient` (no node) is what nodes that send HTTP requests share: `Connection.Transport`
  (hostguard, TLS, proxy) and `Login`. Whoever sends a `Login` calls `Authorize` for each
  request, `Answer` after it, `Redirect` in `CheckRedirect` and `Redact` on errors, so that no
  other server and no log gets the secret. A new method goes there, `httplogin` only configures it.
- A node that connects by TCP takes `tlsconfig.Property` and dials with `tlsconfig.Dial`; one
  whose library makes the connection calls `tlsconfig.Load` for each attempt, never once, so
  that renewed certificates are used. `tlsconfig.Failed(err)` tells what stays wrong until
  somebody acts from a peer that is just not there: show the first at the node. With TLS 1.3 a
  refused client certificate shows only after the handshake (`Conn.Confirm`).
- `httpin.KeyResponseHandle` carries a `*httpin.ResponseHandle`
  on the message so `httpresponse` can answer the pending request.
- Paths, variables and commands a flow names go through `internal/hostguard` (`File`,
  `LookupEnv`, `Command`); `release_test.go` has the nodes that take a path. `sqlitedb` also
  turns `ATTACH` off, because SQL would open files past it.
- Every outgoing connection goes through `hostguard.Dial` (or `tlsconfig.Dial`), `Transport` or `Proxy`
  (`flows.network`), never `net.Dial` or `http.DefaultClient`; `network_test.go` has the
  nodes. `mqttbroker/dial.go` replaces the dialing of the client libraries for that.
- `mqttbroker` has a `link` per version of MQTT (`link3.go`, `link5.go`, each with its own
  library); consumers only see `Broker`, `Publication` and `Message`. Whoever gets a `Message`
  ends it with `Ack` or `Return`. A kept session never unsubscribes in a stop and never
  acknowledges what no node has taken, see `subscriptions.go`.
- `modbusdevice` keeps one `modbus.Line` per connection and counts its users; `modbus.Client`
  decides what may be repeated: never a write that may have arrived. A protocol for another
  kind of controller belongs into a package beside `internal/modbus`, with the same pattern:
  named values in the config node, writing off by default, every write logged.
- `s7plc` shares one `s7.Client` among nodes with equal settings. `internal/s7` never repeats a
  write, and gives up a connection whose answer is open. New types go into `tag.go`, with a
  value in `TestWriteAndReadEveryType`.
- `logixplc` is the same for `internal/logix`. The controller says what type a tag has, so
  values are checked by the client, after it has asked and before the first write. What it
  learned is kept per connection and forgotten when a request on the tag is refused.
- `bacnetnetwork` shares one UDP port per settings. Other nodes hold a `bacnetnetwork.Use`,
  which stands for a config node or for the usual settings, and never open a port themselves.
  `internal/bacnet` checks every packet it sends against the policy, because UDP has no
  connection that `hostguard.Dial` could check.
- `knxgateway` shares one connection per settings and connects in Open, not for the first
  message, because `knx in` has to hear what others send. Listeners of `internal/knx` must
  return at once; put messages into a `base.Inbox`.
- `opcuaendpoint` has the connection and the permissions (`MayWrite`, `MayCall`); the other
  `opcua…` packages find it with `opcuaendpoint.Find`. Everything about the protocol is in
  `internal/opcua`, the only package that imports the library: it dials through
  `hostguard.Dialer`, repeats reads but never a write or a call, and makes a new session when
  the library gives up. Tests use `opcuaendpoint/endpointtest` with the server in
  `internal/opcua/opcuatest`; a server costs seconds with `-race`, so share it within a test.
- `sqlconnection` and `sqlitedb` implement `sqldb.Database`. Values reach a database only as
  arguments made by `sqldb.Dialect.Argument`, names only through its quoting; never put text
  from a message into a statement. A test of SQL belongs into `eachDatabase` (`sqlinsert`).
- `kafka`: a `kafka in` tells the brokers only what has nothing unfinished before
  it in its partition (`delivery.Ack`). Records find their partition before
  `AllowRebalance`, so one that has gone to another member is noticed. The client
  retries on its own and says little; `check` asks the brokers for the status and
  for the reason of a failed write.
- `base.Tracker` follows messages of a source until the next or a chosen node is
  through with them (`base.AddConfirmation`); `mqtt in` and `kafka in` use it.
- `filetransfer` has the nodes for SFTP and S3, which do the same with another `filestore.Store`. `Incoming`
  separates a file the flow is through with (`handled`, kept in the context) from putting it away, so that a
  server that is gone at that moment does not make the file come twice.
- `influxwrite` gives a point without a time the one of the entry (`registry.EntryOf`), so that a
  message that comes again replaces its point instead of adding one. Everything about the
  protocol, and what differs between the versions, is in `internal/influx`.
- `execnode` runs only released commands (`flows.commands`), argv-based, never a shell. `httprequest` enforces timeouts, a response-size cap and a redirect cap.

## Config schema rules (enforced by `schema_test.go`)

Every registered node must pass `NodeMetadata.Check()` and have `Help` (Markdown) and
`Description`. Every property needs `Label`, `Widget` and a unique `Order > 0`;
`WidgetDuration` needs `Unit`, `WidgetCode` needs `Language`, `WidgetTypedInput` is
`Type: "object"`, `WidgetList`/`WidgetStringList` are `Type: "array"`,
`WidgetKeyValue`/`WidgetJSON` are `object` or `array`. A node's own `Default`s must pass
`Schema.Validate`, except required placeholders (empty URL); field texts stay under 61 characters, list item fields have none. `Icon` is a Lucide
name from the set in `web/src/components/icons.ts`; add the icon there in the same
change if it is new. Category colours live in the frontend and are keyed by the
category string, so a new category needs a frontend change too.

## `base` helpers (use them, do not copy them)

```go
c := base.Config(config)                       // Has, String, Int, Int64, Float, Bool,
host := c.String("host", "localhost")          // Duration (number = ms, or "1.5s"),
                                               // StringSlice, Map, Slice
base.Decode(config, &settings)                 // JSON round trip into a tagged struct
base.ToFloat, base.ParseFloat, base.ToInt, base.ToBool, base.ToString, base.ToBytes, base.FloatPtr
base.DecodeData(data, datatype), base.TextOrBuffer(data) // received bytes -> payload: never a string that is not UTF-8
base.DataTypeProperty(order), base.AsText(v)   // its config property; the text of a string or []byte, for parsers
base.ParseValue(raw)                           // {type, value} -> typedvalue.Value
base.ParsePropertyRef(raw, def)                // {type, path}  -> typedvalue.PropertyRef
base.Runtime(ctx)                              // *registry.NodeRuntime (ok == false in unit tests)
base.ToReading(v), base.ReadingTime(msg, now)  // a measured value (also as text) and when: msg.timestamp or now
base.KeepState(store, key, v), base.LoadState  // a struct in the node's context, as plain JSON values
base.Batch[T]                                  // stores what many messages bring together; a bad one does not take the others with it
base.Resolvers(ctx, msg), base.Resolver(ctx, msg) // typedvalue resolvers over msg/flow/global/env
```

`base` has table-driven tests for every helper; a node package tests only what it adds.

## Testing patterns

- `node_test.go`: construct the node directly, call `SetConfig`, then drive
  it with `nodetest`: `Single(t, ctx, node, msg)` (the one message on port
  0), `Ports(ctx, node, msg)` (map by port index), `Run(ctx, node, msg)`
  (a `Recorder` with every send, `WaitFor` for asynchronous ones),
  `Start(t, node, rt, out)` (runs `Start`, waits for `SignalReady`, stop
  asserts it returns); `NewFullFlow()` is an output whose flow is full until
  `Open`. Without a runtime every `NodeRuntime` method is a
  no-op; build one with `registry.NewNodeRuntime(registry.RuntimeOptions{...})`
  (`nodetest.Runtime` records its sends) and attach it with
  `nodetest.Context(rt)`.
- `ctx_test.go`: cancelled or short-deadline contexts against a real local
  listener (`net.Listen("tcp", "127.0.0.1:0")`), fake clients for brokers,
  assertions on prompt return and `errors.Is(err, context.Canceled)`.
- End-to-end behaviour through the engine lives in
  `internal/engine/phaseN_*_test.go`.
- `schema_test.go` fails for a node whose metadata is malformed or whose
  interfaces do not match its ports; run `go test ./internal/nodes/...`
  after touching any node.
