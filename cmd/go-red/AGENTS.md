# cmd/go-red

The HTTP server: flow engine, node registry, flow store, REST API,
WebSocket hub and the built editor in one binary. The wire contract (every
route, payload and WebSocket message) is in `docs/PROTOCOL.md`.

## Files

| File | Holds |
|---|---|
| `main.go` | `main` (config → logging → registry → flow store (`openFlowStore`: flow files plus the encrypted credential store) → context stores → engine → hub → `http.Server`; SIGINT/SIGTERM shutdown with a 30 s deadline), `newRouter`, the REST handlers, `webHandler`/`spaHandler`/`editorNotBuiltHandler`, `sanitizeString`, `writeJSON`/`writeError`/`writeEngineError`/`statusForError`, `decodeJSON` |
| `config.go` | `Config`, `defaultConfig`, `loadConfig`, `applyEnv`, `loadConfigFile`, `validate` |
| `contextimport.go` | `importNodeREDContext` (`-import-context`: a Node-RED context directory into a `localfilesystem` store, flows matched by node IDs, then exit), `fileStoreName` |
| `contextstorage.go` | `ContextStoreConfig` (YAML object or alias string), `parseContextStorage`/`formatContextStorage` (flag and env form), `validateContextStorage`, `openContextStores` (builds the engine's `ContextStores`) |
| `auth.go` | `validateToken`, `tokenFromRequest`, `isPublicPath`/`isProtectedPath`, `authenticator` (static token, user sessions, anonymous permission; `allowed` decides what a permission opens, `middleware` answers 401/403 and puts an `identity` into the request context, `identityOf`), `originAllowed`, `corsMiddleware`, `rateLimiter` |
| `contextapi.go` | Node-RED's `/context` routes: `encodeContextValue` (`{msg, format}` as Node-RED's `util.encodeObject`), reads and deletes through `engine.OpenContext`; without a key every store of `DistinctContextStores` |
| `adminapi.go` | Node-RED's admin API: `GET`/`POST /flows` (v1 array or v2 `{flows, rev}`, `Node-RED-Deployment-Type`), `GET`/`POST`/`PUT`/`DELETE /flow/{id}`, `GET /nodes…`, `GET /settings`; `nodeREDConfig` (all flows as `flows.json`, `has_<field>` markers), `adminImport` (IDs via `nodered.AdminID`), `applyResult` (replace or add, stored secrets kept by `keepSecrets`), `adminDeploy`; `wantsEditorPage` sends browser navigations to `/flow/{id}` to the editor; `adminMu` serializes the writes |
| `login.go` | `GET /auth/login`, `POST /auth/token`, `POST /auth/revoke` (Node-RED's login endpoints), `openAdminAuth` (users and `.sessions.json` from `adminAuth`), `hashPasswordFromStdin` (`-hash-password`) |
| `setup.go` | `openLogins` (users, and where to listen without protection), `setup` (`/auth/setup`, the first user, `.users.json`), `localOnly` (no DNS rebinding, no proxy, while the server is open), `logExposure`, `setAdmin` (`-set-admin`) |
| `listen.go` | `TLSConfig`, `listen` (both loopback addresses for `localhost`), `serverTLS` (files read again every minute, or `selfSigned`) |
| `oidc.go` | sign-in through an OpenID Connect provider: `OIDCConfig` (rules for permissions), `/auth/oidc/login`, `callback` and `token`, sessions in memory that `lookup` has the provider confirm every 5 min |
| `rights.go` | `rules`: what a login needs for every route that is not a GET (a test wants a line for each; without one it is for administrators), `mayDevelop`/`mayDeploy`/`mayPublish`, `deny`, `/api/areas`. Handlers check themselves what depends on the body or the state (deleting a running flow, rollback, restore) |
| `users.go` | `/api/users`, `/api/me/password`: changes `.users.json` under `usersMu`, on disk first; users of the config file are only shown. Whoever changes a login calls `checkLogins` (ends its WebSocket) |
| `devices.go` | `GET /api/me`, `/api/devices`, pairing (`/auth/device…`), `permissionOf`, `sameLogin` (a live socket ends with its login) |
| `fleet.go` | the servers this one is the hub of (`/api/fleet…`) and its own hub (`/api/hub`); `fleetStatus` is what it reports. `fleet.JoinPath`, `fleet.ConnectPath` and `fleet.ContentPath` are public and check a code or secret themselves |
| `rollouts.go` | `/api/fleet/rollouts…` on the hub |
| `standby.go` | standby groups: `/api/fleet/standby…` on the hub, `/api/standby` and `/api/active` on every server, `dutyChanged` |
| `rolloutcontent.go` | what a rollout has: flows with all they use, each rendered the same way on every server (`rolloutItems.file`), so hashes tell what somebody changed |
| `rolloutedge.go` | `installer`: what a rollout does on this server, and undoing it. Its record has no secrets; `keepSecrets` puts in those of this server before anything is installed or put back |
| `fleetwatch.go` | looking at another server: `handleFleetWatch` (the hub's socket to the browser) and `fleetSource` (what the hub of this server gets, only if `/api/hub/access` allows it). What a server sends is parsed before it goes on |
| `audit.go` | `AuditConfig`, `auditActions` (what every writing route is called in the audit log; a test wants a line for each), `audited` (makes the entry), `noteOf(r)` (how a handler adds to it), `inject` (messages from the editor), `GET /api/audit` and `/export` |
| `deploys.go` | earlier deploys of a flow and the rollback; `versionsOf` finds the saved version that is the same |
| `parameters.go` | the parameters of this server and restarting what runs with old ones; notes names in the audit log, never values |
| `explore.go` | `POST /api/flows/{id}/nodes/{node}/explore`: what a config node finds at the other side; only new connections are audited |
| `access_test.go` | calls every route (`buildRouter` returns them) as a dashboard user; a new route is closed unless `allowed` in `auth.go` opens it |
| `pointhistory.go` | history of a point, for any point or only what a dashboard shows |
| `project.go`, `projectgit.go`, `projectmerge.go`, `projectapply.go` | versions; branches, remote and error codes; merge, revert, pick, reset and what conflicts are about; writing a version into the drafts (all or nothing, secrets parked) |
| `flowmerge.go` | `/merge` of flows and subflows: a draft whose save was overtaken, merged with the current one; saves nothing |
| `dashboardedit.go` | create, publish, delete, export and import dashboards; `GET /api/point-usage`; points in flow exports |
| `dashboards.go` | REST for data points and dashboards, `handleCommand` (operates a point), `handleLive` (`GET /api/dashboards/{id}/live`): one writer goroutine per socket that takes the newest values at most five times a second |
| `ops.go` | `handleVersion` (`GET /api/version`), `handleMetrics` (`GET /metrics`, Prometheus text format written by hand) |
| `failed.go` | failed messages of a flow: list, read, resend, delete (`/api/flows/{id}/failed…`) |
| `websocket/hub.go` | `Hub`, `Client`, `WebSocketMessage`, the `MessageType` constants and `AllMessageTypes`, read/write pumps, per-client subscriptions |
| `websocket/integration.go` | `WebSocketHandler`: forwards engine events to clients, answers client queries, `FlowChanged`/`FlowDeleted` |
| `credentials_test.go` | secrets masked in responses, absent from exports and from every file, kept across a restart |
| `main_test.go`, `config_test.go`, `security_test.go`, `ops_test.go`, `websocket/hub_test.go` | tests, see below |

Node packages are registered by `internal/packs`; `main.go` tells the registry
which types this build lacks (`SetAbsent`). Hot-path
rules (no per-message logging, no engine-wide locks) are in the root
`AGENTS.md`.

## Routes (`newRouter`)

Go 1.22 pattern routing on a plain `http.ServeMux`:

```
GET    /api/health                public, no auth
GET    /api/ready                 public; details only with a login (ops.go)
GET    /api/version               public, no auth
GET    /metrics                   Prometheus text format
GET    /api/flows                 []dto.FlowSummary
POST   /api/flows                 dto.FlowCreateRequest → 201 dto.Flow
POST   /api/flows/import          rate limited; Go-RED JSON or Node-RED flows.json
GET    /api/flows/{id}            dto.Flow
PUT    /api/flows/{id}            dto.FlowUpdateRequest (partial) → dto.Flow
POST   /api/flows/{id}/merge      dto.FlowMergeRequest → dto.FlowMergeResult (flowmerge.go)
DELETE /api/flows/{id}
POST   /api/flows/{id}/deploy     rate limited → dto.DeployResponse
POST   /api/flows/{id}/undeploy   → dto.DeployResponse
GET    /api/flows/{id}/deploys    []dto.FlowDeploy             (deploys.go)
GET    /api/flows/{id}/deploys/{deploy}  dto.FlowDeployState
POST   /api/flows/{id}/rollback   rate limited; dto.RollbackRequest → dto.DeployResponse
GET    /api/parameters            dto.ParametersResponse       (parameters.go)
PUT    /api/parameters            dto.ParametersRequest → dto.ParametersResponse; 409, 422
POST   /api/parameters/apply      rate limited; dto.DeployAllResponse
GET    /api/flows/{id}/export     ?format=node-red for a Node-RED export
GET    /api/subflows              []dto.Subflow                (subflows.go)
POST   /api/subflows              dto.Subflow → 201 dto.Subflow
GET    /api/subflows/{id}         dto.Subflow
PUT    /api/subflows/{id}         dto.Subflow (full replace) → dto.Subflow
POST   /api/subflows/{id}/merge   dto.SubflowMergeRequest → dto.SubflowMergeResult
DELETE /api/subflows/{id}         409 while placed anywhere
GET    /api/nodes                 []registry.NodeMetadata
GET    /api/nodes/{type}
GET    /api/users                 dto.Users; only with `*`          (users.go)
POST   /api/users                 dto.UserRequest → 201 dto.User
PUT    /api/users/{name}          DELETE too; 409, 422 with a code
POST   /api/me/password           dto.PasswordRequest → 204; rate limited
GET    /api/areas                 dto.Areas                         (rights.go)
PUT    /api/areas/{id}            dto.AreaRequest → dto.Areas; only with `*`
GET    /api/fleet                 dto.Fleet; POST /invitations, DELETE /servers/{id} only with `*` (fleet.go)
GET    /api/fleet/servers/{id}/watch  WebSocket, dto.FleetWatchMessage; only with `*` (fleetwatch.go)
GET    /api/fleet/rollouts        dto.Rollouts; POST and POST /{id}/{action} only with `*` (rollouts.go)
GET    /api/fleet/standby         dto.StandbyGroups; POST, POST /{id}/active and DELETE /{id} only with `*` (standby.go)
GET    /api/standby, /api/active  whether the flows run here; the second is public (standby.go)
GET    /api/hub                   dto.HubLink; PUT, DELETE and PUT /access only with `*` (fleet.go)
GET    /api/audit                 dto.AuditPage; only with `*`      (audit.go)
GET    /api/audit/export          CSV or JSON lines
GET    /flows                     Node-RED admin API (adminapi.go): flows.json, v1/v2
POST   /flows                     rate limited; replaces everything, deploys
GET    /flow/{id}                 one flow; browser navigation → the editor
POST   /flow                      rate limited; adds a flow
PUT    /flow/{id}                 rate limited; replaces a flow
DELETE /flow/{id}
GET    /nodes[/{module}[/{set}]]  node sets; POST/PUT/DELETE → 400 not_supported
GET    /settings
GET    /context/global[/{key}]    Node-RED context (contextapi.go), ?store=
GET    /context/{flow|node}/{id}[/{key}]
DELETE /context/global/{key}, /context/{flow|node}/{id}/{key}  → 204
GET    /auth/login                public; login prompts or {}
POST   /auth/token                public, rate limited; user name + password → access token
POST   /auth/revoke               public; ends a token
GET    /auth/setup                public; none, open or required
POST   /auth/setup                public, own rate limit; creates the first user, with the code from the log
GET    /auth/oidc/login           public; to the sign-in provider
GET    /auth/oidc/callback        public; back from it
POST   /auth/oidc/token           public; the access token, by cookie
GET    /ws                        only when a WebSocketHandler was passed
/                                 the editor (SPA fallback)
```

The REST API is the only write path. After a successful create, update,
delete or import the handler calls `Notifier.FlowChanged`/`FlowDeleted`
(subflow changes: `Notifier.SubflowsChanged`, which broadcasts
`subflow:list` and `flow:list`)
(the `WebSocketHandler`, or `noopNotifier` when the router is built without
one). Deploy and undeploy do not notify; their result reaches clients as the
engine's `flow:status` event.

Wire types live in `internal/dto` (`ToWire`, `ToWireSummary`,
`FlowUpdateRequest.ApplyTo`, `PopulateFromWire`, `SubflowToWire`,
`SubflowFromWire`, `GroupsToWire`/`GroupsFromWire`); handlers never expose
`engine.Flow` directly. `go generate ./internal/dto/...` turns those types
plus `AllMessageTypes` into `web/src/types/generated.ts`.

## Middleware order

`corsMiddleware(allowedOrigins, requireAuth(token, mux))`: a request passes
the origin policy first, then the token check, then the mux. Inside the mux,
`POST /api/flows/import` and `POST /api/flows/{id}/deploy` are wrapped by
`rateLimiter.limit` (429 with `Retry-After: 1`).

- `corsMiddleware`: same-origin requests and static files pass untouched. A
  cross-origin request (Origin host != request Host) to `/api/*`, `/ws` or
  `/metrics` is refused with 403 unless its origin is allowed (or the list
  is `*`); allowed ones get CORS headers and a 204 preflight.
- `localOnly` (outermost, only without protection on loopback): refuses other
  host names and proxied requests until the first user exists.
- `authenticator.middleware`: lets everything pass while `guarded()` is false
  (open server); that can change once at run time, when the first user is
  created, so ask `guarded()`, never whether the authenticator is nil. Otherwise
  `isProtectedPath` (`/api/*` except health, ready and version, `/ws`, `/metrics`)
  requires the token, compared in constant time, else 401 with
  `WWW-Authenticate`. `tokenFromRequest` reads `Authorization: Bearer`; on
  `/ws` only it also accepts the `gored.token.<token>` subprotocol and the
  `access_token` query parameter.
- `rateLimiter`: token bucket per client IP (`clientKey`), burst
  `perMinute/4` (at least 3), buckets pruned after 10 minutes of silence.
  `newRateLimiter(0)` returns nil and `limit` becomes a no-op.

## Configuration (`loadConfig`)

Precedence, lowest to highest: `defaultConfig()` → YAML file (`-config`,
else `GORED_CONFIG`; unknown keys are an error) → `GORED_*` environment →
flags. Flags are registered with the values so far as their defaults, which
is how an unset flag keeps what file and environment said. `validate`
rejects bad ports, non-positive queue sizes, negative limits, unknown log
levels, malformed tokens (`^[A-Za-z0-9._~-]{16,}$`) and origins that are not
`scheme://host[:port]`. `-version` prints `main.version` (set with
`-ldflags "-X main.version=..."`) and exits.

Keys: port, host, noAuth, tls, dataDir, webDir, maxInflight, maxMessages, logLevel,
authToken, allowedOrigins, rateLimit, backupKeep, backupInterval,
credentialSecret, contextStorage, contextFlushInterval, adminAuth, extensions, flows (what flows may use, `releaseToFlows`; `flows.secrets`), `GORED_*_FILE` for `secretVars`, httpNodes (table in
the root README; `adminAuth` is file only, checked by
`AdminAuthConfig.users`). `-import-context`, `-import-context-flows` and
`-import-context-store` are flags only (`yaml:"-"`): they turn the run
into a one-off context import that exits; so do `-hash-password` and
`-set-admin`. Secrets are never logged, and
secret flags are registered with `secretFlag`, so `-help` and the usage text after a mistyped flag never show
them (`TestSecretsStayOutOfUsageText`). A new setting touches `Config`, `defaultConfig`,
`applyEnv`, the flag list, `validate`, `config_test.go` and that table.

## The editor

`npm run build` in `web/` writes to `internal/webui/dist`, which
`internal/webui` embeds (`go:embed all:dist`). `webHandler` serves that
build; `-web-dir`/`GORED_WEB_DIR` is an optional development override that
serves a directory instead. A binary built without a frontend build answers
extension-less paths with a 503 hint page (`editorNotBuiltHandler`); the API
works regardless. `spaHandler` serves existing files as-is, falls back to
`index.html` for extension-less paths (client-side routes survive a reload,
`Cache-Control: no-cache`) and answers a missing file with an extension with
a plain 404.

## Errors

`statusForError` maps the engine's sentinel errors: `ErrFlowNotFound` → 404,
`ErrFlowExists` and `ErrFlowNotDeployed` → 409, `ErrInvalidFlowID` → 400,
`ErrInvalidFlow` and `ErrNodeInit` → 422, anything else → 500.
`writeEngineError` sends the error text for the classified ones and a
generic `"internal error"` (after logging the real one) for 500s, so file
system or internal details never reach a client. Every error body is
`dto.ErrorResponse{Error: ...}`. Malformed JSON is a 400
`"invalid request body"`; bodies are capped at `maxBodyBytes` (10 MiB) with
`http.MaxBytesReader`.

On the WebSocket `publicError` does the same job: engine errors are
user-facing except `engine.ErrPersist`, which becomes `"failed to save flow"`.

## Sanitization

`sanitizeString` strips NUL bytes and truncates to 10000 characters. It is
applied to flow name and description on create, update and import (the name
is also trimmed and required) and, through `sanitizeNodes` and the update
handler, to every node's `Type`, `Name` and `Description`. Node `config`
maps are passed through as sent. Imported flows always get a fresh UUID
(the original id is echoed back as `originalId`); flow ids are validated by
the engine (`ErrInvalidFlowID`).

## WebSocket

One `WebSocketMessage{type, data, timestamp, requestId?}` per frame; inbound
frames capped at 512 KiB; 256 buffered outbound messages per client; pings
every 30 s with a 60 s pong deadline. A full send buffer drops the message
(logged) rather than blocking the hub; the hub's broadcast channel holds 1024.
`Hub.CheckOrigin` is set by `main` from the allowed-origins list (default
`sameOrigin`); the upgrader selects the `gored` subprotocol.

Message types (`MessageType` in `hub.go`; `AllMessageTypes` must list every
constant because `cmd/gentypes` enumerates it by reflection):

- Client queries answered on the same type: `flow:list`, `flow:get`,
  `state:sync` (all flows plus node types), `ping` → `pong`.
- `subscribe`/`unsubscribe` (`dto.SubscribeRequest`): a client receives
  runtime events only for flows it subscribed to. Subscribing answers with
  `flow:snapshot` (`dto.FlowSnapshot`: status, node statuses, metrics, debug
  log), the catch-up source of truth because events can be dropped under load.
- Runtime events to subscribers (`Hub.BroadcastToFlow`): `node:status`,
  `debug:message`, `flow:metrics`, `flow:failed`, translated from `engine.Event` values in
  `onEngineEvent`.
- Events to every client (`Hub.Broadcast`): `flow:status` (also after every
  REST change), `flow:list` (after any change), `flow:delete`.
- `message:send` injects a payload at a node (`engine.InjectMessage`).
- `error` carries `{error: <short code>, message, ...fields}`; unknown types
  get one too. A panic in a handler is recovered in `Client.dispatch`.

## Tests

- `newTestServer(t)` / `newTestServerWith(t, routerOptions{...})`
  (`main_test.go`): a started engine with an in-memory `FlowStore` and
  the real `newRouter` without a WebSocket handler, so tests hit exactly the
  routes `main` wires. An empty `WebDir` becomes a temp dir. Use
  `newTestServerWith` for auth, origin and rate-limit cases.
- `do(t, h, method, target, body)` marshals `body` as JSON and returns the
  `httptest.ResponseRecorder`; `decodeBody(t, w, &v)` unmarshals it.
  `security_test.go` adds `request(method, target, headers)` and
  `serve(h, req)` for header-level tests.
- `config_test.go` drives `loadConfig(args, envOf(map))` directly;
  `websocket/hub_test.go` covers the hub without a network (`TestMessageType`
  lists every constant, so extend it when adding one). CI runs
  `go test -race ./...`.

## Changing things here

- New route: add it to `newRouter`, use `dto` types for the body, return
  errors through `writeEngineError`, add a `main_test.go` case, document it
  in `docs/PROTOCOL.md`.
- New WebSocket message: constant plus `AllMessageTypes` in `hub.go`, a case
  in `HandleMessage` or `onEngineEvent`, `go generate ./internal/dto/...`, a
  handler in `web/src/store/bindServerEvents.ts` if the editor consumes it,
  `docs/PROTOCOL.md`.
