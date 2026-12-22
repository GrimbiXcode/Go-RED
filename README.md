# Go-RED

Go-RED is a flow editor and runtime in the style of Node-RED, written in Go.
You wire nodes together in the browser, deploy, and messages flow through
them. The editor is compiled into the server, so the whole thing is one
binary with no Node.js at run time. Flows are JSON files on disk, and
Node-RED `flows.json` exports can be imported.

<table>
  <tr>
    <td><img src="docs/screenshots/editor-light.png" alt="Go-RED editor, light theme: a deployed flow with the debug sidebar" width="100%"></td>
    <td><img src="docs/screenshots/editor-dark.png" alt="Go-RED editor, dark theme" width="100%"></td>
  </tr>
</table>

> **Status:** usable, not yet a drop-in replacement for Node-RED. The
> Node-RED admin API and users are
> missing; the plan to close the remaining gaps is
> [`docs/NODE_RED_PARITY_PLAN.md`](docs/NODE_RED_PARITY_PLAN.md).

## Getting started

You need Go 1.25+ and Node 22 (Node only to build the editor).

```bash
git clone https://github.com/GrimbiXcode/Go-RED.git && cd Go-RED
make start
```

`make start` checks your tools, installs the editor's dependencies, builds
the binary with the editor embedded and starts it on
<http://localhost:8080>. `make start PORT=9090 DATA_DIR=/tmp/flows` changes
port and data directory; `make help` lists every target.

With Docker instead (needs neither Go nor Node):

```bash
make docker-build && make docker-run      # http://localhost:8080, flows in ./data
```

First flow: drag an **Inject**, a **Function** and a **Debug** node onto the
canvas, wire them in that order and press **Deploy**. Click the inject
node's button; the message appears in the **Debug** tab on the right. Edits
are saved as you make them; only **Deploy** changes what runs.

## Features

**Editor.** Undo/redo, copy/paste across flows, rubber-band selection, snap
to grid, align, distribute and auto-layout, context menus, quick-add by
double-click, dropping a node onto a wire to insert it, keyboard shortcuts
(`?` lists them), flow tabs you can reorder, light and dark theme, English
and German. Node settings are edited in a tray generated from each node's
schema, with validation. Search across all flows, a context viewer, a list
of config nodes, a comparison before deploying, a library of reusable parts,
and versions of all flows in a local Git repository.

**Dashboard.** Right-click a node and choose "Show on dashboard": its value
appears at `/d/home`, on phones and large screens. Values come from data
points, so a page can change without touching the flow. Limits colour a
tile, and old values or a lost connection are never shown as current.
Switches, buttons, sliders, selections and forms send commands to a flow and show a
new state only when the device has confirmed it. Dashboards are edited in
place, with real values: drag tiles, choose size and view, then publish.
Tables and pictures
have tiles too, and a tile of your own HTML runs in a sandbox. Flows show
notices and ask questions, and go on with the answer.
A point can keep its history for up to a
year; charts survive a restart and show where nothing was recorded. Users can
be limited to single dashboards, to look or to operate, and a tablet on the
wall is paired with a code instead of a password.

**Nodes.** 61 built-in node types, compiled in:

| Category | Nodes |
|---|---|
| common | inject, debug, comment, catch, status, complete, junction, link in, link out, link call |
| function | function (JavaScript), switch, change, range, template, delay, trigger, filter (rbe), exec |
| sequence | split, join, sort, batch |
| parser | json, xml, yaml, csv, html |
| storage | file, file in, watch, sqlite |
| network | http in, http response, http request, mqtt in/out, websocket in/out, tcp in/out, tcp request, udp in/out, e-mail (SMTP), e-mail in (IMAP, POP3), serial in/out, serial request, feed (RSS, Atom) |
| dashboard | point, command, notify, ask |
| config | mqtt-broker, tls-config, http proxy, websocket-listener, websocket-client, sqlitedb, serial-port |

**Runtime.** Every deployed flow has its own message queue and a bounded
number of concurrent node executions. Nodes send asynchronously and on any
output, report status on the canvas, and stop cleanly on undeploy. The
Debug tab shows a live feed with history; the Info tab shows each node's
status and message counters.

**Node-RED import and export.** Import a `flows.json` (each tab becomes a
flow; unsupported node types are listed before you import, properties that
could not be mapped are reported after)
and export any flow back as `flows.json`.

**Operations.** One binary; one JSON file per flow, with schema versions,
backups and a quarantine for unreadable files; optional access token,
origin policy and rate limits; `GET /api/health`, `GET /api/version` and a
Prometheus endpoint at `GET /metrics`; configuration by flag, environment
variable or YAML file.

**Performance.** On 4 vCPUs a chain through a JavaScript function node
handles about 90 000 – 100 000 messages per second. The figures and how they were
measured are in [`docs/PERFORMANCE.md`](docs/PERFORMANCE.md).

## Go-RED and Node-RED

| | Go-RED | Node-RED |
|---|---|---|
| Runtime | one Go binary | Node.js |
| Editor | React, embedded in the binary | bundled with the runtime |
| Built-in nodes | 61: close to the Node-RED core palette, plus e-mail, serial port, SQLite and feed | core palette; the others as npm packages |
| Function node | JavaScript (goja): `msg`, several outputs, `node.send`/`done`/`status`, context, `env`, timers, `await`, On Start/On Stop; no npm modules | JavaScript (V8), the same API, npm modules |
| Additional nodes | Go packages compiled in, or extension processes in any language (prototype), which can also host many Node-RED contrib nodes (`docs/EXTENSIONS.md`) | npm packages installed at run time |
| Subflows, groups | yes: nested subflows with instance env, groups with env; edited on the canvas, imported and exported (no subflow status output) | yes |
| JSONata | yes: a Go port of the reference that passes its official test suite, in Change, Switch, Inject, Join (reduce) and Sort; a few µs per evaluation (`docs/PERFORMANCE.md`) | yes |
| Links | link out, link in and link call (with return and timeout), within a flow and across flows | yes |
| Deploy | per flow or across flows; full, modified flows or modified nodes only; a save based on an older version is refused and the editor asks | full, modified flows, modified nodes |
| Context | node, flow and global; named `memory` and `localfilesystem` stores | memory and persistent stores |
| Credentials | separate file, AES-256-GCM encrypted, never returned by the API or exported | separate, encrypted |
| Concurrency | per-flow queue, bounded goroutines, every node cancellable | one event loop |
| Access control | bearer token, origin policy, rate limits | users and roles |
| Metrics | Prometheus built in | via plugin |
| Persistence | one versioned JSON file per flow, with backups | `flows.json` |

## Configuration

Every setting can be given as a flag, as a `GORED_*` environment variable or
as a key in a YAML file (`-config go-red.yaml` or `GORED_CONFIG`). Flags win
over the environment, the environment wins over the file; unknown keys in
the file are an error.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `-port` | `GORED_PORT` | `8080` | HTTP port of the editor and the API |
| `-data-dir` | `GORED_DATA_DIR` | `data` | where flows, backups and quarantined files are kept |
| `-auth-token` | `GORED_AUTH_TOKEN` | – | bearer token for the API, the WebSocket and `/metrics` (at least 16 characters from `A-Z a-z 0-9 . _ ~ -`); the editor asks for it once |
| `-allowed-origins` | `GORED_ALLOWED_ORIGINS` | – | additional browser origins (`scheme://host[:port]`, comma-separated, or `*`); the editor's own origin is always allowed |
| `-rate-limit` | `GORED_RATE_LIMIT` | `60` | import and deploy requests per client and minute (`0` turns it off) |
| `-max-inflight` | `GORED_MAX_INFLIGHT` | `1024` | concurrent node executions per flow (a flow's `maxConcurrency` overrides it) |
| `-max-messages` | `GORED_MAX_MESSAGES` | `1000` | message queue size per flow; a full queue drops and counts |
| `-backup-keep`, `-backup-interval` | `GORED_BACKUP_KEEP`, `GORED_BACKUP_INTERVAL` | `5`, `10m` | backups kept per flow and the minimum time between two |
| `-credential-secret` | `GORED_CREDENTIAL_SECRET` | generated | key that encrypts node credentials in `<dataDir>/credentials.json`; without it a random key is kept in `<dataDir>/.credential-secret` (with a warning) |
| `-context-storage` | `GORED_CONTEXT_STORAGE` | `default=memory` | named context stores as `name=module` (`memory`, `localfilesystem`), e.g. `default=memory,file=localfilesystem`; `default=<name>` makes another store the default (YAML: `contextStorage`, see below) |
| `-context-flush-interval` | `GORED_CONTEXT_FLUSH_INTERVAL` | `30s` | how often `localfilesystem` stores write changed context (also on undeploy and shutdown) |
| `-import-context <dir>` | – | – | one-off: copy a Node-RED `localfilesystem` context directory (`<userDir>/context`) into a `localfilesystem` store (`-import-context-store`, default `default`) and exit; run it with the server stopped, after importing the flows. Flows are matched by their node IDs, using the installation's `flows.json` next to the directory (or `-import-context-flows`) |
| `-hash-password` | – | – | one-off: read a password from standard input, print its bcrypt hash for `adminAuth` and exit |
| `-web-dir` | `GORED_WEB_DIR` | embedded | serve the editor from a directory (development) |
| `-log-level` | `GORED_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

```yaml
# go-red.yaml
port: 8080
authToken: change-me-to-something-long
allowedOrigins: [https://dashboard.example]
rateLimit: 30
contextStorage:            # like Node-RED's contextStorage
  default: { module: memory }
  file: { module: localfilesystem, flushInterval: 10s }
extensions:                # processes that provide node types (file only), see docs/EXTENSIONS.md
  - name: upper
    command: [node, extensions/example/upper.js]
adminAuth:                 # like Node-RED's adminAuth (file only)
  users:
    - username: admin
      password: "$2a$10$..." # echo -n secret | go-red -hash-password
      permissions: "*"       # or read, or a list such as [dashboard:home:operate]
```

With `adminAuth` the editor asks for a user name and password and the API
accepts the tokens of `POST /auth/token`; `docs/PROTOCOL.md` (*Users*) has
the details.

Nodes pick a context store per access: `flow.get("count", "file")` in a
Function node, `#:(file)::count` as a flow/global key in Change, Switch and
other typed inputs. `localfilesystem` keeps its files under
`<dataDir>/context/<store>/`.

`http in` nodes listen on their own port, `GORED_HTTP_NODE_PORT` (default
1880). The `exec` node is off unless `GORED_ENABLE_EXEC` is set.

Cross-site browser requests are refused unless their origin is allowed.
`GET /api/health` and `GET /api/version` never need the token. The REST and
WebSocket API is documented in [`docs/PROTOCOL.md`](docs/PROTOCOL.md).

## Development

```bash
make setup             # once: checks Go and Node, installs every dependency
make dev               # API on :8080 and the editor with hot reload on :5173 (Ctrl+C stops both)
make check             # what CI runs: gofmt, vet, race tests, generated types, editor checks and build
make e2e               # Playwright end-to-end tests against the real server
make generate-types    # after changing Go wire types; commit the result
go test ./internal/engine -run '^$' -bench . -benchtime 20000x
```

The repository is a Go module (`cmd/`, `internal/`) with the editor in
`web/` (React 18, TypeScript, Zustand, Vite). [`AGENTS.md`](AGENTS.md)
describes the layout and the rules every change follows; each directory
with its own conventions has an `AGENTS.md` of its own.

| Document | Contents |
|---|---|
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | components, message dispatch, flow lifecycle, events, the editor's stores |
| [`docs/PROTOCOL.md`](docs/PROTOCOL.md) | REST and WebSocket contract, node schemas, auth, configuration, file format, Node-RED mapping |
| [`docs/NODE_DEVELOPMENT.md`](docs/NODE_DEVELOPMENT.md) | writing a node: the node API, schema, helpers, cancellation, tests |
| [`docs/PERFORMANCE.md`](docs/PERFORMANCE.md) | benchmark results and how to read them |
| [`docs/NODE_RED_PARITY_PLAN.md`](docs/NODE_RED_PARITY_PLAN.md) | what is missing for Node-RED parity, in phases |
| [`docs/CLEANUP_REPORT.md`](docs/CLEANUP_REPORT.md) | the phase 0 restructuring: findings and decisions |

Releases are built by tagging `vX.Y.Z`: GoReleaser then publishes binaries
for Linux, macOS and Windows (amd64, arm64) and a multi-arch image on GHCR
(`.goreleaser.yaml`).

## Contributing

Conventional commits, one concern per commit, tests with every change and
`make check` green before a pull request. Bug reports and new nodes are
welcome; start with [`docs/NODE_DEVELOPMENT.md`](docs/NODE_DEVELOPMENT.md).

## License

MIT, see [LICENSE](LICENSE).
