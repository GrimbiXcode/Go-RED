# Go-RED Project Guidelines

Go-RED is a Node-RED-style flow editor and runtime written in Go, with a React
editor that is built into the binary. This file applies to the whole
repository; the `AGENTS.md` in a directory adds what is specific to it.
Everything here describes code that exists. When a statement here and the
code disagree, the code wins, and the file gets fixed.

## Layout

```
cmd/go-red/            server: main.go (wiring), config.go (flags/env/YAML),
                       auth.go (token, origin policy, rate limit), setup.go (first user),
                       listen.go (address, TLS), ops.go
                       (/api/version, /metrics), rights.go (what each route needs), websocket/ (hub, handlers)
cmd/genlicenses/       licenses of all third-party code, for a release
cmd/gentypes/          go generate: Go DTOs -> web/src/types/generated.ts
internal/engine/       flows, per-flow dispatch, runtime events, benchmarks
internal/registry/     node types, schema v2, NodeRuntime, context stores
internal/nodes/*/      135 built-in nodes, one package each; base/ = shared helpers,
                       remotelink/ = links between servers over MQTT,
                       httpserver/ = ports and access of HTTP endpoints
internal/packs/        which nodes are in the build: everything, or with the build tag `core` without SQL, InfluxDB, Kafka, SFTP and S3, Modbus, OPC UA, S7, Logix, BACnet, KNX, serial
internal/extension/    node types from other processes (JSON lines over stdin/stdout)
extensions/            example extension and the host for Node-RED contrib nodes (JS)
internal/hostguard/    what flows may use: files, variables, commands and secret files of the host, network targets (setting `flows`)
internal/nodered/      Node-RED flows.json import and export
internal/examples/     flows that come with the program, shown in the library (SAP, Business Central, Grafana)
internal/state/        data directory layout, flow store (schemaVersion, backups, quarantine)
internal/points/       data points: named values flows write and dashboards show
internal/timeline/     history of the data points and log of commands (SQLite)
internal/adminauth/    permissions, users, sessions, paired devices, areas of flows
internal/audit/        log of who did what (SQLite), what a save changed
internal/deploys/      what each deploy made run (SQLite), for rollback and restart
internal/instance/     ID, name and labels of this server
internal/fleet/        servers that report to a hub: the hub, the connection to it, codes to join, looking at log and debug output, rolling out flows, standby groups (one server runs the flows, the others wait)
internal/logtail/      last lines of the server's log in memory
internal/parameters/   values of this server that settings refer to as ${NAME}
internal/queue/        messages of queue nodes and failed messages on disk (SQLite)
internal/msgcodec/     messages as JSON and back, with buffers, times and large integers
internal/tracing/      traces of OpenTelemetry (OTLP over HTTP); tracetest/ = a collector for tests
internal/openapi/      OpenAPI documents: describing endpoints, reading operations
internal/msgschema/    checking messages and JSON bodies against a JSON schema
internal/frame/        named values from the bytes of a telegram and back, checksums; numbers of Modbus
internal/modbus/       Modbus client (TCP, RTU) and the types of values; modbustest/ = a device for tests
internal/opcua/        OPC UA client: connection, trust, values, browsing, methods, subscriptions; opcuatest/ = a server for tests
internal/s7/           Siemens S7 client: addresses, types, one connection per controller; s7test/ = a controller for tests
internal/logix/        client for Allen-Bradley Logix controllers (EtherNet/IP): tags by name, packets of requests; logixtest/ = a controller for tests
internal/bacnet/       BACnet/IP on go-bacnet: a UDP port that nodes share, finding devices, plain values, change notifications; bacnettest/ = a device for tests
internal/knx/          KNXnet/IP client: gateway (UDP, TCP) or routers (multicast), datapoint types, export of the ETS; knxtest/ = a gateway for tests
internal/appcert/      certificate this server shows to machines (data directory)
internal/sqldb/        SQL of PostgreSQL, MySQL, SQL Server and SQLite: parameters, values, inserting rows
internal/filestore/    files on SFTP servers and in S3 buckets; storetest/ = servers for tests
internal/influx/       InfluxDB 1, 2 and 3 over HTTP: lines to write, queries and their rows
internal/notices/      notices and questions of flows, shown by the dashboards (memory only)
internal/dashboard/    dashboards (sections of tiles), one JSON file each
internal/history/      versions, branches and remote of the project in a Git repository (go-git)
internal/flowmerge/    three-way merge of flows, dashboards and points by content
internal/dto/          wire types for REST and WebSocket (source of generated.ts)
internal/typedvalue/   msg/flow/global/str/num/json typed values and property refs
internal/jsonata/      JSONata in Go (port of the reference; official test suite)
internal/webui/        embed of the built editor (Vite writes to webui/dist)
web/                   React 18 + TypeScript editor (own Go module so `./...` skips it)
grafana/               dashboards and alert rules for Grafana and Prometheus
docs/                  PROTOCOL, ARCHITECTURE, NODE_DEVELOPMENT, PERFORMANCE, plans
```

## Commands

| Task | Command |
|---|---|
| Everything CI checks | `make check` (gofmt, vet, race tests, generated types, web typecheck/lint/tests/build) |
| Go tests | `go test -race ./...`; the variant without packs: `go test -tags core ./cmd/... ./internal/packs ./internal/nodes ./internal/nodered` |
| SQL nodes on real databases | `GORED_TEST_POSTGRES=host:port GORED_TEST_MYSQL=host:port go test ./internal/nodes/sql...` (user, database `gored`, password `secret`; tables `gored_*` are dropped; CI does it. `GORED_TEST_SQLSERVER` does the same for SQL Server, not in CI) |
| InfluxDB nodes on real databases | `GORED_TEST_INFLUX1=host:port GORED_TEST_INFLUX2=host:port GORED_TEST_INFLUX2_TOKEN=… go test ./internal/nodes/influxquery` (organization, database and user `gored`, password `secret`; CI does it. `GORED_TEST_INFLUX3` and its token do the same for InfluxDB 3, not in CI) |
| SFTP and S3 on real servers | `GORED_TEST_SFTP=host:port GORED_TEST_SFTP_USER=… GORED_TEST_SFTP_KEY=file GORED_TEST_S3=http://host:port go test ./internal/filestore` (a user with a key; bucket `plant`, access key `gored`, secret `secret-secret`; not in CI) |
| Kafka nodes on a real cluster | `GORED_TEST_KAFKA=host:port go test ./internal/nodes/kafka` (no login; brokers that create topics when somebody writes to them; leaves topics `gored-test-*`; not in CI) |
| Benchmarks | `go test ./internal/engine -run '^$' -bench . -benchtime 20000x` (numbers in `docs/PERFORMANCE.md`) |
| Editor checks | `cd web && npm run typecheck && npm run lint && npx vitest run` |
| End-to-end | `cd web && npm run build && npx playwright test` (real server on port 8081) |
| Regenerate types | `make generate-types` after changing `internal/dto`, `internal/registry` metadata or WebSocket message types; commit the result |
| Try a release | `make release-check` (GoReleaser, syft and Docker; publishes nothing). A pushed tag `v1.2.3` publishes, after all checks of CI, with the section of the version in `CHANGELOG.md` as notes |
| Run it | `make start` (checks Go and Node, installs, builds, runs on :8080; `PORT=` and `DATA_DIR=` override) |
| Run for development | `make dev` (both servers, Ctrl+C stops them), which is `go run ./cmd/go-red` plus `cd web && npm run dev` (Vite proxies /api and /ws to :8080), or `go run ./cmd/go-red -web-dir internal/webui/dist` after `npm run build` |
| One binary with the editor | `make build-all` (Node 22 builds the editor, Go 1.26 embeds it) |

## Rules that hold everywhere

- **One write path.** The editor changes flows only through REST
  (`PUT /api/flows/{id}` autosaves the draft; deploy runs a snapshot). The
  WebSocket carries server events and read-only queries. `docs/PROTOCOL.md`
  is the contract; change it together with the code and the generated types.
- **Definition vs. instance.** The engine keeps the editable definition and a
  deploy-time snapshot apart; editing never touches what runs until the next
  deploy. Mutate definitions only through engine methods (under its lock).
- **Dispatch.** Every deployed flow has its own queue and dispatcher; node
  executions are bounded per flow and tracked so undeploy waits for them. No
  engine-wide lock or log per message. Nodes honor context cancellation
  (dial with context, deadlines, `ctx.Done()` in waits) and prove it in a
  `ctx_test.go`.
- **Errors.** Engine sentinel errors (`ErrFlowNotFound`, `ErrInvalidFlow`,
  ...) map to status codes in `cmd/go-red`; anything else is logged in full
  and answered generically. Never echo internal details to clients.
- **Input.** Flow IDs match `^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`, bodies are
  size-capped, user strings are sanitized, HTML rendered in the editor goes
  through DOMPurify.
- **Security defaults.** Without a token or users the server listens on
  loopback only, or is locked until the first user is created (`setup.go`).
  Flows reach only the files, variables, commands and network targets the server releases
  (`internal/hostguard`). Cross-site browser requests are refused unless the
  origin is allowed; an optional bearer token guards the API, the WebSocket
  and `/metrics`; import and deploy are rate limited. Keep new endpoints
  behind the same middleware (`newRouter`).
- **Node schemas.** A node's `ConfigSchema` (schema v2: label, widget, order,
  group, items, visibleWhen, outputsFrom) is what the edit tray renders;
  `internal/nodes/schema_test.go` checks every registered node.
- **Persistence.** Flow files carry `schemaVersion`; a shape change needs a
  migration step in `internal/state/migrate.go` and a test.
- **Claims.** Throughput numbers come from the benchmarks, not from prose.

## Conventions

- Go: `gofmt`, `go vet`, godoc on exported identifiers, tests with
  `testify`, mocks and isolated registries in engine tests.
- TypeScript: ESLint (`--max-warnings 0`), Prettier, Vitest with Testing
  Library, Playwright for the real server; UI strings in `web/src/i18n/`
  (English default, German), colors only through the design tokens.
- Commits: conventional commits, one concern per commit, tests with every
  change, docs (`docs/*.md`, the relevant `AGENTS.md`) in the same change.
- What people who run Go-RED notice (a new node, changed behaviour, what to do
  after an update) goes into `CHANGELOG.md`, under the version to come.
- Never commit binaries, `web/node_modules`, `internal/webui/dist` contents
  (only its `.gitkeep`) or `data/`.

## Where to read more

- `docs/CONFIGURATION.md` - flags, environment, YAML file, users
- `docs/PROTOCOL.md` - REST, WebSocket, schemas, auth, config, persistence format
- `docs/ARCHITECTURE.md` - components, dispatch, lifecycle, events, editor
- `docs/NODE_DEVELOPMENT.md` - writing a node, `internal/nodes/base`, cancellation
- `docs/EXTENSIONS.md` - extension protocol, Node-RED contrib nodes
- `docs/PERFORMANCE.md` - benchmark results and how to read them
- `docs/NEXT_LEVEL_PLAN.md` - the phased plan and what each phase changed
- `docs/INDUSTRY_NODE_CATALOG.md` - catalogue of planned nodes and packages for industrial use; what exists is marked there
- `docs/NODE_RED_PARITY_PLAN.md` - what is missing for Node-RED parity, phased
- `docs/DASHBOARD_PLAN.md` - concept and phases of the dashboard (D1 to D6 built: data points, view, controls, editor, history, rights and devices, notices, questions and custom tiles)

Go 1.26+, Node 22 for building the editor (18+ runs the tests).
