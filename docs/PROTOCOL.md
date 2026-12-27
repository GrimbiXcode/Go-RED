# Go-RED Protocol

This file is the single description of how the editor (or any other client)
talks to the server. Every payload named here is a Go struct in
`internal/dto` (node metadata: `internal/registry`) that `go generate
./internal/dto/...` turns into `web/src/types/generated.ts`. Neither side
hand-writes a wire shape; when this file and the generated types disagree,
the generated types win and this file has a bug.

Two channels:

- **REST under `/api`** creates, edits, deploys and deletes flows. JSON in,
  JSON out.
- **WebSocket at `/ws`** pushes what the server knows and the client cannot
  ask for often enough: flow lifecycle, node status, debug output, counters.
  It never modifies a flow. A browser tab holds exactly one connection.

## REST

All bodies and responses are JSON. Errors are `ErrorResponse {error}` with a
readable message; the status code is `400` for a malformed body or an
unsafe flow id, `404` for an unknown flow, node type or path, `409` when a flow
with that id already exists, a flow that is not running is undeployed or an
update was based on an older revision,
`422` when a definition cannot run (the flow is left in status `error`),
`500` for persistence failures (the message is generic, the details go to
the server log).

| Method and path | Body | Response | Notes |
|---|---|---|---|
| `GET /api/health` | – | `{status, version, flows, deployed, uptimeSeconds}` | liveness; always public |
| `GET /api/ready` | – | `{status, failedFlows?, health?}` | readiness; always public. `200` `ready`, or `503` `not ready` while a flow whose deploy failed is not running or a critical `health` node has a fault. `failedFlows` (IDs) and `health` (`flow`, `node`, `name`, `healthy`, `critical`, `faults` with `topic`, `text`, `since`) only for logins that may read flows. A single node that could not start does not count |
| `GET /api/active` | – | `{active}` | for load balancers; always public. `200` where the flows run, `503` on the reserve of a standby group (see *Standby groups*) |
| `GET /api/version` | – | `{version, goVersion, os, arch, variant, packs}` | always public. `variant` is `industrial` (every node), `core` or `custom`, `packs` what was built in of `bacnet`, `files`, `influx`, `kafka`, `knx`, `logix`, `modbus`, `opcua`, `s7`, `serial`, `sql` (`docs/CONFIGURATION.md`) |
| `GET /metrics` | – | Prometheus text format | see *Operations*; guarded by the token like the API |
| `GET /api/flows` | – | `FlowSummary[]` | every known flow, running or not |
| `POST /api/flows` | `FlowCreateRequest {id?, name, description?, area?}` | `201 Flow` | `id` is optional; it must be a safe file name. `area` puts the flow into an [area](#areas) |
| `POST /api/flows/import` | `Flow` (a Go-RED export) **or** a Node-RED `flows.json` array **or** `{flows: <flows.json array>, credentials?: <flows_cred.json>, credentialSecret?: string}` **or** an OpenAPI 3 document (JSON, YAML, or a JSON string with either) | `201 {status: "imported", format, flowId?, originalId?, name?, flows: [{flowId, originalId, name}], subflows: [{subflowId, originalId, name}], points?: {created, kept}, warnings: string[], message}` | `format` is `go-red`, `node-red` or `openapi` (see [OpenAPI](#openapi)); every imported flow gets a fresh id, `originalId` echoes the file's; a Node-RED array yields one flow per tab (`flows`, first one in `flowId`) and `warnings` lists what could not be mapped (see *Node-RED import and export*). Data points in a Go-RED export are defined if they are missing (`points.created`); one that exists with another definition stays as it is (`points.kept`). Rate limited (`429`, see *Authentication and origins*) |
| `GET /api/flows/{id}` | – | `Flow` | the **draft definition**, including `deployedAt` |
| `PUT /api/flows/{id}` | `FlowUpdateRequest {name?, description?, nodes?, connections?, groups?, config?, order?, baseRevision?}` | `Flow` | saves the draft only; a running instance is untouched until the next deploy. A body with only `order` moves the tab and does not count as an edit (`updatedAt` and `revision` stay). With `baseRevision` (the `revision` of the `Flow` the change was made on) an update of a flow changed since is refused with `409`; without it there is no check |
| `POST /api/flows/{id}/merge` | `FlowMergeRequest {base, ours, resolutions?}` | `FlowMergeResult {merged, current, conflicts}` | merges an overtaken draft with the current one and saves nothing, see *Deploy modes and revisions*; `422` when the versions or resolutions do not fit |
| `DELETE /api/flows/{id}` | – | `{status: "deleted", flowId}` | stops the flow first |
| `POST /api/flows/{id}/deploy[?mode=nodes][&revision=]` | – | `DeployResponse {flowId, status, updatedAt?, deployedAt?, message?}` | runs a snapshot of the draft; `422` with the reason when it cannot run (or for an unknown `mode`); rate limited (`429`). `mode=nodes` restarts only the modified nodes of a running flow, see *Deploy modes*. With `revision` only the draft of that revision is deployed: `409` if somebody changed it since |
| `POST /api/deploy` | `DeployRequest {mode}` | `DeployAllResponse {mode, results: DeployResponse[]}` | across flows that the login may deploy, for the flows meant to run (status `running` or `error`): `full` restarts all of them, `flows` only those changed since their last deploy (and failed ones), `nodes` those with only their modified nodes. One result per flow; a failed one carries `message` and the flow's status; `400` for another mode; rate limited |
| `POST /api/flows/{id}/undeploy` | – | `DeployResponse` | the definition stays, status becomes `draft` |
| `GET /api/flows/{id}/export` | – | `Flow` plus `schemaVersion` `subflows` (every subflow it uses), `sharedNodes` (the shared config nodes it uses, without secrets) and `points` (the definitions of the data points its nodes use) as a download | the import runs the flow-file migrations on it (an export without `schemaVersion` counts as version 1, a newer one is refused with `400`); `?format=node-red` returns the flow as a Node-RED `flows.json` array instead |
| `GET /api/subflows` | – | `Subflow[]` | every subflow definition, sorted by name |
| `POST /api/subflows` | `Subflow` (`id` optional) | `201 Subflow` | a body without nodes, inputs and outputs gets one input and one output; `409` if the id exists, `422` if it is invalid (no name, more than one input, a connection to a missing node or output, a group listing missing members, an instance of itself, directly or through other subflows) |
| `GET /api/subflows/{id}` | – | `Subflow` | |
| `PUT /api/subflows/{id}` | `Subflow` | `Subflow` | replaces the definition (the editor's working copy); validated like `POST`. Flows using the subflow, directly or nested, get a new `updatedAt` (they now differ from what runs); running flows keep the version they were deployed with. With `revision` in the body a subflow changed since is refused with `409` |
| `POST /api/subflows/{id}/merge` | `SubflowMergeRequest` | `SubflowMergeResult` | like the merge of a flow |
| `DELETE /api/subflows/{id}` | – | `{status: "deleted", subflowId}` | `409` while a flow or another subflow places it |
| `GET /api/links` | – | `LinkTarget[]` (`flowId`, `flowName`, `nodeId`, `name?`) | the `link in` nodes at the top level of every flow (deployed or not), sorted by flow and node name; the editor's link pickers offer those of other flows as `flowId:nodeId` |
| `GET /api/search?q=` | – | `SearchResponse` | nodes of every flow and subflow that match, see [Search](#search); at most 200 hits, `more` says that there are others |
| `GET /api/secrets` | – | `string[]` | names of the secrets in `flows.secrets` that credential properties may refer to, never the values; empty if there are none |
| `GET /api/config-nodes` | – | `ConfigNode[]` | the config nodes (category `config`) of every flow and subflow and the shared ones, with the IDs of the nodes that use them (`usedBy`); see [Shared config nodes](#shared-config-nodes) for `usedIn` and `changed`. `status` is what a running node shows, e.g. how long the certificates of a `tls-config` are valid; nodes in subflows have none |
| `POST /api/flows/{id}/nodes/{node}/shared` | – | `MoveConfigNodeResponse {flow, shared}` | makes a config node of the flow a shared one, see [Shared config nodes](#shared-config-nodes); `422` for a node of another kind, `409` if a different shared node has its ID |
| `DELETE /api/flows/{id}/nodes/{node}/shared` | – | `MoveConfigNodeResponse {flow, shared}` | gives a shared config node to this flow alone; `409` while anything else uses it |
| `POST /api/flows/{id}/nodes/{node}/explore` | `ExploreRequest {kind, parent?, config?}` | `ExploreResult` | asks what a config node finds at the other side, see [Finding values](#finding-values); `422` for a node that cannot look or has wrong settings, `502` with the reason if the other side does not answer or is not trusted |
| `GET /api/flows/{id}/deployed` | – | `DeployedFlow` | the definition a running flow was deployed with, to compare it with the draft. Secrets are masked, so `changedSecrets` lists per node the secret properties that differ; `changedSubflows` are subflows edited since. `409` when the flow does not run |
| `GET /api/flows/{id}/deploys` | – | `FlowDeploy[]` | what the deploys of the flow made run, newest first, see *Earlier deploys* |
| `GET /api/flows/{id}/deploys/{deploy}` | – | `FlowDeployState {deploy, flow, dependencies}` | one of them, with secrets masked, and the subflows and shared config nodes that are different now; `404` when it is not kept (any more) |
| `POST /api/flows/{id}/rollback` | `RollbackRequest {deploy, mode?, restore?}` | `DeployResponse` | makes the draft what it was then and deploys it; `422` when that cannot run, and then nothing has changed; rate limited |
| `GET /api/flows/{id}/failed` | – | `FailedMessages {total, messages}` | the [failed messages](#failed-messages) the flow keeps, newest first, without their content. `?limit=` (50, at most 200) and `?before=<id>` page through them |
| `GET /api/flows/{id}/failed/{message}` | – | `FailedMessage` | one of them with its content in `msg` |
| `POST /api/flows/{id}/failed/{message}/resend` | – | `ResendResult {sent, left}`, `202` | hands it to its node again. `404` if the message or its node is gone, `409` if the flow does not run or the message is under way already, `503` if the flow is full |
| `POST /api/flows/{id}/failed/resend` | – | `ResendResult {sent, left}`, `202` | all of them, oldest first; `left` were not sent because their node is gone or the flow is full. Rate limited |
| `DELETE /api/flows/{id}/failed/{message}`, `DELETE /api/flows/{id}/failed` | – | `204` | deletes one, or all |
| `GET /api/nodes/inject/schedule` | – | `ScheduleResponse` | the next five times an inject node fires. The query holds its schedule properties (`repeat`, `at`, `days`, `crontab`, `betweenEvery`, `betweenStart`, `betweenEnd`); times are RFC 3339 in the server's time zone. An invalid schedule answers `200` with `error` |
| `GET /api/project` | – | `ProjectStatus` | branch, unsaved changes, branches, remote repository. See [Project](#project) |
| `GET /api/project/versions?after=&head=&file=` | – | `ProjectVersion[]` | saved versions, newest first, 50 at a time; `after` is the hash to continue behind, `head` the version to start at (another branch), `file` (`flows/<id>.json`) leaves only those that changed it |
| `POST /api/project/versions` | `{message, files?}` | `201` `ProjectVersion` | saves all flows, subflows, dashboards and point definitions, or only `files`; `409` when nothing changed |
| `GET /api/project/versions/{hash}` | – | `ProjectContent` | the flows, subflows, dashboards and points of a version; `current` for the drafts in the same form |
| `POST /api/project/restore` | `{version, kind, id}` | `204` | makes the draft of one `flow` or `subflow` what it was in a version; a `dashboard` is published at once |
| `POST /api/project/branches` | `{name, from?}` | `201` `ProjectStatus` | creates a branch at a version and switches to it; without `from`, unsaved changes come along |
| `DELETE /api/project/branches/{name}` | – | `ProjectStatus` | `409` `unmerged` if versions would get lost, unless `?force=1`; the remote keeps its branch |
| `POST /api/project/switch` | `{name}` | `ProjectStatus` | `409` `unsaved` with changes that are in no version |
| `POST /api/project/merge` | `ProjectMergeRequest` | `ProjectMergeResult` | `merge`, `revert`, `pick` or `reset`; see [Project](#project) |
| `PUT /api/project/remote` | `{url, username?, token?}` | `ProjectStatus` | connects a Git server and fetches; changes nothing if that fails. Without `token` the stored one is kept for the same server |
| `DELETE /api/project/remote` | – | `ProjectStatus` | disconnects it and forgets the token |
| `POST /api/project/fetch` | – | `ProjectStatus` | gets the versions of the remote; changes no draft |
| `POST /api/project/push` | – | `ProjectStatus` | sends the current branch; `409` `rejected` when the remote has newer versions |
| `GET /api/library/{kind}` | – | `LibraryEntry[]` | see [Library](#library) |
| `GET /api/library/{kind}/{path}` | – | `LibraryItem` | |
| `PUT /api/library/{kind}/{path}` | `LibraryItem` | `204` | saves an entry, replacing one with the same path |
| `DELETE /api/library/{kind}/{path}` | – | `204` | |
| `GET /api/points` | – | `PointState[]` | see [Data points and dashboards](#data-points-and-dashboards) |
| `POST /api/points` | `PointDefinition` | `201 PointState` | defines a point; `409` if it is defined already |
| `GET /api/points/{path}` | – | `PointState` | the path contains slashes |
| `PUT /api/points/{path}` | `PointDefinition` | `PointState` | defines a point or replaces its definition |
| `DELETE /api/points/{path}` | – | `204` | removes definition and value |
| `GET /api/dashboards` | – | `DashboardSummary[]` | |
| `GET /api/point-history/{path}?hours=&buckets=` | – | `PointHistory` | see [History](#history) |
| `GET /api/point-usage` | – | `PointUsage[]` | the nodes (drafts of flows and subflows) and dashboards that use each point |
| `POST /api/dashboards` | `DashboardRequest` | `201 Dashboard` | the id comes from the name |
| `GET /api/dashboards/{id}` | – | `Dashboard` | |
| `PUT /api/dashboards/{id}` | `DashboardRequest` | `Dashboard` | publishes name and sections, see [Editing dashboards](#editing-dashboards) |
| `DELETE /api/dashboards/{id}` | – | `204` | `400` for `home` |
| `GET /api/dashboards/{id}/export` | – | `DashboardExport` | with the definitions of its points |
| `POST /api/dashboards/import` | `DashboardExport` | `201 DashboardImport` | always a new dashboard. Rate limited |
| `POST /api/dashboards/{id}/tiles` | `AddTileRequest` | `Dashboard` | a point the dashboard shows already gets no second tile |
| `DELETE /api/dashboards/{id}/tiles/{tile}` | – | `204` | |
| `GET /api/dashboards/{id}/history?point=&hours=&buckets=` | – | `PointHistory` | the same, only for a point the dashboard shows |
| `GET /api/dashboards/{id}/commands?point=` | – | `LoggedCommand[]` | who operated the point, see [Commands](#commands) |
| `GET /api/dashboards/{id}/image?point=` | – | the image | the picture a point holds, only for a point the dashboard shows; `GET /api/point-image/{path}` is the same for the editor. See [Tables and images](#tables-and-images) |
| `POST /api/dashboards/{id}/answers` | `AnswerRequest` | `204` | answers a question of an `ask` node, see [Notices and questions](#notices-and-questions) |
| `POST /api/dashboards/{id}/commands` | `CommandRequest` | `202 PointState` | operates a point the dashboard shows, see [Commands](#commands) |
| `GET /api/dashboards/{id}/live` | – | WebSocket | see [Live values](#live-values) |
| `GET /api/nodes` | – | `NodeMetadata[]` | palette and config schemas |
| `GET /api/nodes/{type}` | – | `NodeMetadata` | |

`Flow.status` is one of `draft`, `running`, `error`. `Flow.config.maxConcurrency` bounds how many node executions
of the flow run at the same time; `0` (the default) means the server-wide
`-max-inflight` value. `Flow.config.overflow` says what happens to messages
from outside while `-max-messages` messages wait in the flow: absent, their
source waits; `drop`, they are lost and counted. `Flow.config.keepFailed` says
which [failed messages](#failed-messages) are stored: absent, none;
`unhandled`, those no Catch node took; `all`. `Flow.config.runOnReserve` keeps the
flow running on the reserve of a standby group (see *Standby groups*). All take effect with the
next deploy. `Flow.order` (also on `FlowSummary`) is the tab position;
`GET /api/flows` is sorted by it (then by `createdAt`), a new flow gets
`max + 1`, and the editor writes new positions with `PUT {order}` when tabs
are dragged. It is omitted while it is `0` (flows persisted before it
existed). A `Node` in a flow is `{id, type, name?, description?,
position, config, disabled, processing?}`: `processing` is the order in which the
node handles its messages: absent (as they come; a node that waits for an
answer lets the next one start), `ordered` (one after the other), `topic` (one
after the other per `msg.topic`) or `parallel`; an unknown value fails the
deploy, and a Node-RED export leaves both settings out. `description` is the user's own note on the
node instance (Markdown); a node with `disabled: true` stays in the
definition but is neither started on deploy nor routed to, and cannot be
injected into. A draft differs from what is running when
`updatedAt > deployedAt`; the editor's Deploy button uses exactly that. Times carry
fractions of a second, so an edit right after a deploy counts.

`Flow.groups` (and `Subflow.groups`) maps group IDs to `Group {id, name?,
nodes, style?, env?, x, y, w, h}`: `nodes` lists member node IDs and nested
group IDs (a member belongs to at most one group), `style` is kept as
Node-RED writes it, `env` is a list of `EnvVar {name, type?, value}` every
member sees. Groups are checked on deploy.

A `Subflow` is `{id, name, description?, category?, color?, icon?, nodes,
connections, groups?, inputs, outputs, env?, createdAt, updatedAt}`.
`inputs` (at most one) and `outputs` are `SubflowPort {x, y, label?}`.
Inside a subflow, a connection from the pseudo node `$in` starts at the
input, one to `$out` with `targetPort: "<k>"` ends at output `k`. A node of
type `subflow:<id>` in a flow (or in another subflow) places an instance;
its output ports are `"0"`, `"1"`, …, and its `config.env` (a list of
`EnvVar`) overrides the subflow's `env` defaults. Deploying a flow runs a
snapshot of every subflow it uses; nodes inside an instance get the IDs
`<instance>/<inner>` in debug messages, node statuses and metrics.

Environment variables a node reads (`env` typed values, `env.get` in a
Function node) are looked up in this order: `GR_INSTANCE_ID`, `GR_INSTANCE_NAME` and
`GR_LABEL_<LABEL>` of the server (`docs/CONFIGURATION.md`, *Several servers*); the
built-ins `NR_NODE_ID`,
`NR_NODE_NAME`, `NR_NODE_PATH`, `NR_GROUP_ID`, `NR_GROUP_NAME`,
`NR_FLOW_ID`, `NR_FLOW_NAME`, `NR_SUBFLOW_ID`, `NR_SUBFLOW_NAME`,
`NR_SUBFLOW_PATH`; the node's groups, innermost first; inside a subflow the
instance's overrides and the subflow's defaults, then everything that
applies to the instance node itself; the [parameters](#parameters-of-a-server) of the server; the flow's
`config.environment`, which so gives them defaults; the process environment, as far as the server releases it to flows (setting
`flows.env`); everything else, and always `GORED_*`, reads as unset. An `EnvVar` of type `env` names a variable that is
looked up one level further out; `${NAME}` as its value does the same.
A property of a node whose whole value is `${NAME}`, or a string with nothing else in a
list or an object of it, takes the value of that variable, see
[Parameters of a server](#parameters-of-a-server).

**Secrets.** Config properties whose schema widget is `credential` (the
passwords of MQTT broker, HTTP proxy and HTTP request, whose `password` is
also the bearer token, and the passphrase and inline private key `keyPem`
of a TLS config) are secrets. User names and certificates are not. A
secret with `multiline: true` in its schema (`keyPem`) is edited in a
masked multi-line field. Every response that
carries a flow (`GET /api/flows/{id}`, the `PUT` response, `flow:get`,
`state:sync`) returns a secret that is set as the placeholder `"__PWRD__"`
and an unset one as missing or `""`. A `PUT` that sends `"__PWRD__"` back
keeps the stored value, any other string replaces it, `""` clears it.
Exports (`/export`, also `?format=node-red`) contain no secrets at all; an
imported placeholder counts as no value. On disk secrets live only in the
encrypted `<dataDir>/credentials.json` (see *Operations*), never in flow
files.

Subflow definitions are treated the same way: `GET /api/subflows`, the
subflow responses and `subflow:list` mask set secrets of the nodes inside,
a `PUT /api/subflows/{id}` that sends the placeholder back keeps the value,
exports carry the subflows without secrets, and on disk the secrets live in
`credentials.json` under the key `subflow:<id>`, never in subflow files.

### Search

A node matches when every word of the query is found, ignoring case, in its
ID, name, type, description or a config value. A hit in the config carries
the `property` and an excerpt (`value`). Three prefixes narrow a word:
`type:mqtt` looks at the type only, `is:disabled` finds disabled nodes and
`uses:<id>` the nodes whose config refers to a node. Secrets are not
searched.

### Library

The library keeps reusable pieces outside of flows, in
`<dataDir>/library/<kind>/<path>.json`. Kinds are `flows` (nodes and the
connections between them), `functions` and `templates` (a `text`). A path
has up to six parts separated by `/`; each starts with a letter or digit
and holds letters, digits, spaces and `. _ - ( )`. Secrets are removed from
nodes when they are saved. This is Go-RED's own format; Node-RED's
`/library` endpoints are not served.

Among the `flows` are the examples that come with the program, under `Examples/`
and marked with `example: true` instead of `updatedAt`: production orders and
confirmations with SAP S/4HANA, sales orders with Business Central, measurements
for [Grafana](../grafana/README.md). An example whose nodes are not in the build is
left out. Examples cannot be deleted (`404`); an entry saved under the same path
hides one until it is deleted.

### Project

`<dataDir>/project` is a Git repository with a worktree: one file per flow
(`flows/<id>.json`), subflow (`subflows/<id>.json`) and dashboard
(`dashboards/<id>.json`), and `points/definitions.json`. The first saved
version creates it. A version holds the drafts, not what runs, without
secrets and without what changes without an edit (status, times,
revision). The author is the logged-in user, else `Go-RED`. Restoring
replaces a draft, or creates the flow again if it was deleted; nodes that
still exist keep their secrets, and the next deploy makes it run. A
restored dashboard is visible at once; points it shows that are gone are
defined again, existing ones do not change.

The server needs no git installation. The git command line works on the
same repository; commits made there show up as versions, and the drafts
count as changed until they match. Other files (a README) are kept and
merged as well; they are never overwritten when they were edited in the
folder (`409` `localfile`).

**Branches.** The drafts are the working copy. Switching, merging, reverting
and resetting change the drafts and need every change to be in a version
first. What runs stays as it is until the next deploy, except that a flow
the target does not have is deleted and so stops. Secrets of nodes that
disappear this way are parked in the credential store and come back with
the node; points keep their history, paired devices their rights. The
context of a deleted flow is gone. A version that cannot be used (a broken file, a subflow
that contains itself) is refused with `422` and changes nothing.

**Merging** (`internal/flowmerge`) compares content, not lines: nodes, single
settings, wires, groups, sections, tiles, points. Only the same setting
changed differently on both sides is a conflict; texts of several lines
merge by lines, and where both changed the same lines, `hunks` has the parts
to choose from; positions never conflict. `POST /api/project/merge` with
open conflicts (or `preview`) changes nothing and lists them, with `before`
and `after`; the same request with `resolutions` by conflict `key`
(`ours`, `theirs`, `custom` with `value`) finishes it. `head` must be the
current head, else `409` `moved`. `merge` moves the branch on without a
merge version when it has nothing of its own; `revert` undoes a version,
`pick` repeats it, `reset` makes a new version that equals an old one.

**Remote.** One repository, `origin`, over `https` (`http` without a token, or to
this machine). The token is in the encrypted credential store, is never
returned and goes only to the server it was entered for. Errors have a
`code` in `ErrorResponse`: `auth`, `notfound`, `unreachable`, `refused`
(all `502`), `url`, `insecure`, `name`, `store` (`400`), `rejected`,
`unsaved`, `moved`, `exists`, `unmerged`, `current`, `noremote`,
`localfile` (`409`), `invalid` (`422`).

### Data points and dashboards

A **data point** is a named value on the server, for example
`livingroom/temperature`. Flows write it with the `point` node; dashboards
show it. Paths have up to six parts and 160 characters.

- The definition (`PointDefinition`: name, kind, unit, decimals, texts for
  true and false, limits, `range` (the scale of a number), `history` in days, `expectedEvery` in seconds, `control`) is in
  `<dataDir>/points.json` and applies at once, without a deploy. A point
  that a node writes without a definition exists too (`defined: false`).
- The **value** is a number, a boolean, a text, a table or an image and lives in memory only.
  After a restart it is `null` until a flow writes one.
- `kind: "auto"` follows the values that arrive; text that is a number
  counts as one. A value that does not fit the kind is an error of the node
  (Catch nodes see it) and leaves the point as it was.
- The server compares numbers with the limits: `level` is `normal`,
  `warning` or `alarm`, `limit` and `limitHigh` say which limit was reached.
- `active` is false when no running node writes the point (or, for a point
  without feedback, takes its commands). `staleAfter` is
  1.5 × `expectedEvery`; an older value is stale. 0 means never.

A **dashboard** is one file `<dataDir>/dashboards/<id>.json`: sections of
tiles, each showing one point as `small`, `wide` or `large`. `view` is `""`
(the control, or else the value), `value` or `bar` (a number on its
`range`); a view that does not fit is shown like `""`. `first` moves a tile
to the top on a small screen. `home` always
exists. The page is `/d/<id>`, a small bundle of its own. A damaged file
goes to `quarantine/`, as with flows.

Who may see or operate which dashboard is in [Rights for
dashboards](#rights-for-dashboards).

#### Tables and images

A point of kind `table` takes an array of objects (at most 500 rows and
128 KB as JSON; `auto` recognises one). `columns` of the definition (at most
30, `key` and `label`) chooses and names what is shown; without it every
property gets a column.

A point of kind `image` takes a Buffer or a data URL with a PNG, JPEG, GIF,
WebP or BMP of at most 8 MB. SVG and addresses of other servers are refused,
so a page never loads something from elsewhere. `value` in `PointState` is
only an ID that changes with the picture; the page then fetches it, one
request at a time, so a fast camera skips pictures instead of piling them up.

Neither has a history.

#### Custom tiles

A tile with `custom` (`name`, `html`, `points`) has no `point` of its own. Its
HTML (at most 200 KB) runs in an iframe with `sandbox="allow-scripts"`, so in
an origin of its own: no session, no storage, no access to the page. Its
policy forbids the network, and `frame-src 'none'` in the header of `/d/...`
keeps it from leading the frame to another address. It can only read, and
only the points it lists (at most 30):

- an element with `data-point="path"` shows the text of that point;
- `gored.onChange(fn)` calls `fn` with all points now and after every change;
  `gored.points[path]` has `path`, `name`, `value`, `text`, `unit`, `level`,
  `condition` (`current`, `stale`, `stopped`, `empty`, `offline`) and
  `updatedAt`;
- the colours of the page are CSS variables (`--fg`, `--fg-muted`,
  `--bg-panel`, `--bg-sunken`, `--line`, `--accent-text`, `--warn-text`,
  `--alarm`).

The frame grows with its content up to 1200 px. A policy does not cover
every side channel of a browser (WebRTC, DNS), and a script can keep the
processor busy: take custom tiles, also in an imported dashboard, only from
people you trust with the values they show.

#### History

A point with `history` > 0 (at most 366 days, off by default) keeps its
numbers or booleans in `<dataDir>/history.db`, a SQLite file; other values are
not kept. Numbers are condensed as they arrive to minimum, maximum and mean of
10 s (kept for two days) and of 5 min (kept for `history` days). Booleans are
kept as changes, at most one a second and 100 000 per point. Rows are written
every 30 s; a crash loses at most the last ones.

`hours` (1 to 8784, default 24) is how far back the answer goes from now,
`buckets` (1 to 2000, default 300) about how many values it has. Up to 48 h
come from the 10 s rows. A value holds until the next one; `null` in `mean`,
`min` and `max` means that nothing is known until the next time: the flow or
the server did not run, or no value came for longer than `staleAfter`.
A boolean has `spans` instead, and `onMs`, how long it was true.

Turning `history` off stops recording, and what is there goes when it is too
old. Deleting the point deletes its history. A damaged file goes to
`quarantine/`.

#### Command log

`history.db` also keeps who operated a point: user or device, time, value and
what became of it, for the last 100 commands of a point and at most 366 days.
`GET /api/dashboards/{id}/commands?point=` answers the last 20, the newest
first. A command that no flow took is not in it; `replaced` means that
another command came before the device reported, and one that was pending when
the server stopped is `unconfirmed`. Without a login `user` is missing.

#### Editing dashboards

A dashboard is edited in the page itself. The draft stays in that browser;
`PUT /api/dashboards/{id}` publishes it as a whole, and every open page gets
a new snapshot. `revision` is the one the draft started from: if somebody
published meanwhile, the answer is `409` and nothing changes. The browser
chooses the ids of sections and tiles (letters, digits, `-`, `_`, at most 64
characters, unique in the dashboard). No flow and no deploy is involved.

#### Commands

A point with a `control` can be operated. The control says how: `switch`
(point kind `boolean`), `slider` (`number`, with `min`, `max`, `step`),
`select` (`text`, with `options`), `button` (any kind; the value is always
`true`) or `form` (`fields`, at most 30: `text`, `number`, `boolean`, `select`,
`date`). The flow gets the content of a form as an object; the command log and
`command` only say `true`. `guard` makes the dashboard ask again (`confirm`) or want a long
press (`hold`); the server cannot check that.

`POST /api/dashboards/{id}/commands` hands the wanted value to every running
`command` node with this path. The point keeps its value until a `point`
node reports the new one: writing a point never causes a command, so there
are no loops. `command` in `PointState` is the last command since the server
started:

| `status` | Meaning |
|---|---|
| `pending` | waits for the report, up to `timeout` seconds after `at` (default 5) |
| `confirmed` | the point reported the wanted value (a slider allows half a step); for a button: the value changed |
| `unconfirmed` | no such report in time; a late one still confirms |
| `sent` | `noFeedback`: a flow took the command, and its value became the value of the point |

Another value replaces a pending command. These are refused and never kept
for later:

| Status | When |
|---|---|
| `400` | the point has no control, or the value does not fit it |
| `403` | the user may only read |
| `404` | the dashboard does not show the point |
| `409` | no running flow takes commands; the same command is still pending (a double tap, a second person); `issuedAt` is more than 10 s ago, so a request a browser held back while offline does not move a device later |

#### Notices and questions

A `notify` node shows a text on dashboards (or sends it to a
[channel](#channels-and-escalation)) and an `ask` node a question. Both
live in memory, end with the node that made them, and may be limited to one
dashboard, one user, or both. A `Notice` has a `level` (`info`, `warning`,
`alarm`), `text`, `title`, `at` and, if it ends by itself, `until`; warnings
and alarms count in the headline of the page. A notice with the same
`msg.topic` replaces the earlier one of its node, an empty text withdraws it.
A node keeps 20 notices, the oldest gives way. Hiding a notice concerns one
browser only and settles nothing.

A notice of an `alarm` node has `acknowledge` while somebody has to
acknowledge it; only somebody who may operate the dashboard gets that field.
Afterwards it has `acknowledged` and, with a login, `acknowledgedBy`. These
notices are counted apart: a node keeps 100 of them.

A question has `question` (`kind` `yesno`, `choice` with `options`, or `form`
with `fields`). Only somebody who may operate the dashboard sees it. The
first answer counts and leaves the node at its first output, with `msg.answer`
(`user`, `time`); without one the message leaves at the second output when the
time is up. A stopped flow withdraws its questions. A node can have 20 open
ones.

`POST /api/dashboards/{id}/answers` with `question` (the ID) and `value`
(`true` to acknowledge a notice) answers `204`, `400` if the value does not fit, `403` without the right to
operate, and `404` when the question is not open any more.

#### Alarms

An `alarm` node judges a value by up to four limits, or by true and false, and
keeps one alarm per `msg.topic` (at most 1000). A limit counts from its value
on; `hysteresis` is how far the value has to come back, `onDelay` and
`offDelay` (seconds) how long it has to stay. The time runs without new
values too.

| Output | `msg.alarm.event` |
|---|---|
| 1 | `raised`: begins, becomes more urgent, changes the side, or is still there when it is no longer shelved |
| 2 | `cleared` |
| 3 | `lowered` (from alarm to warning), `acknowledged`, `shelved`, `unshelved` |

`msg.payload` is a text, `msg.alarm` has `event`, `name`, `topic`, `level`,
`value`, `unit`, `active`, `open` (somebody has to acknowledge it),
`acknowledged`, `time`, `since` and, where they apply, `limit`, `side`
(`high`, `low`), `shelvedUntil` and `user`.

Commands are `msg.acknowledge` = `true` and `msg.shelve` = seconds (at most
7 days, `0` ends it), for the alarm of `msg.topic` or without a topic for all;
`msg.user`, else `msg.auth.subject`, says who. A shelved alarm sends nothing
and has no notice. The state is in the node's context under `alarms`, in the
store named by `store`: it outlives a deploy, and a restart if that store does.

#### Channels and escalation

With `to` = `channel`, a `notify` node sends its text to the `notify-channel`
node in `channel` instead of the dashboards; an empty text sends nothing.
`level` = `msg` takes `msg.level`, else `msg.alarm.level` (`info` once the alarm
is cleared, acknowledged or shelved). The message is done when the service has
taken it.

| `kind` | Body of the `POST` to `url` |
|---|---|
| `teams` | an Adaptive Card, for the webhook of a workflow |
| `slack` | blocks, for an incoming webhook |
| `webhook` | `{title, text, level, topic, time, onCall?, link?}` for each message; the only one with a `login` |

- `url` is a secret and no error quotes it. Redirects are not followed.
- Texts are sent as plain text: nothing in them is a link, a mention or a format.
- Teams and Slack get one request a second at most. What waits is sent
  together, up to 10 messages; if the service refuses the content, one by one.
- No answer, 408, 429 (`Retry-After` up to 30 s) and 5xx are tried three times, so
  a message can arrive twice. Then the message has failed, and for 30 s all
  others of the channel do at once. 400, 413 and 422 are the message's fault, for the
  buffer everything else is worth another attempt. A message sent more than a minute after it came says from when it is.

An `escalate` node passes the message of a topic (at most 1000) to one output
after the other, each `after` seconds after the beginning, until it ends. A
step with `level` = `alarm` is left out for warnings. `repeat` (seconds) sends
the last step again.

| Message | Effect |
|---|---|
| `msg.alarm.event` `raised` | begins, or renews the message; begins anew when a warning becomes an alarm |
| `lowered` | renews the message if the topic is open |
| `cleared`, `acknowledged`, `shelved`; `msg.watchdog.missing` = `false` | ends the topic |
| `msg.acknowledge` = `true`, `msg.reset` | ends the topic, without one all |
| any other | as `raised`, with `msg.level` |

`msg.escalation` has `event` (`step`, `repeat`, `ended`), `step`, `name`, `since`,
`time`, `seconds` and for `ended` the `reason`. With `tellEnd` everybody who had
a message gets the one that ended it. The state is in the node's context under
`escalations`, in the store named by `store`.

A step with `onCall`, the ID of an `on-call` node, adds `msg.onCall` (`name`,
`email`, `phone`) and `msg.to` (the address). If nobody is on call, the next step
is due at once; the last one is sent without a person. An `on-call` node has
`people` and `mode`: `turns` (each a `turn` of a `day` or `week` from `start`,
changing at `change`) or `plan` (rows `{person, days, from, to}`, the first that
fits counts; `to` at or before `from` is on the next day). `exceptions` (`{person,
from, to}`, days or times, a day as `to` is included) win, the last one first. All in
the server's time zone.

#### Work calendar, plans and shifts

A `work-calendar` config node has a time `zone` (IANA name, empty: the server's),
`workdays` and

| List | Rows |
|---|---|
| `holidays` | `{name, day, until}`; `day` is `2027-12-24`, `12-25` (each year) or `easter+1` (days from Easter Sunday); `until` is included, only with a year |
| `shifts` | `{name, days, from, to, holidays}`; `to` at or before `from` is on the next day; `days` and holidays go by the day on which the shift begins; with `holidays` it takes place on them, too. The first row that fits counts |
| `extra` | `{name, from, to}`, single shifts like `2027-01-09 06:00`; they win |

A `scheduler` node sends on the output of a row of its `plan`: `{name, when, on,
payload}` with `when` `time` (`at`, `days`), `cron` (`crontab`), `shiftStart` or
`shiftEnd` (`shift`, empty: every; `offset` in minutes, negative: before), and `on`
`all`, `workdays` or `free`. Shifts and `on` need a `calendar`. `msg.topic` is the
name, `msg.schedule` has `name`, `time` (planned, ms), `next`, `missed`, and
`msg.shift` the shift. What is more than two minutes late, after a stop or
because the clock was set, counts as missed: it is sent once per row if it is not older
than `missed` seconds (default 0: not at all). For that the node keeps the time in the
context store `store`.

A `shift` node sets `msg.shift` (`name`, `start`, `end` in ms, `day` of the start) and
`msg.calendar` (`day`, `workday`, `holiday`) by `msg.timestamp`, else now. Output 2 is
for messages outside of shifts.

#### Machines: states, OEE and units

A `state machine` node keeps one state per `msg.topic` (at most 1000). `states` are
`{name, limit, then}`: the first is the beginning, and after `limit` seconds (0: never)
comes `then`, with the event `timeout`. `transitions` are `{from, on, event, condition,
to}`: `on` is `event` (the text of the typed value `event`, default `msg.payload`) or
`condition` (JSONata); an empty `from` is every state, and the first that fits counts.
Output 1 is for changes (`msg.payload` is the new state), output 2 for the rest. Both
have `msg.state`: `name`, `since` (ms), `seconds`, `totals` (seconds by state since
`from`), `changes`, and after a change `previous` and `event`. `msg.reset: "totals"`
sends the totals on output 2 and counts anew; `msg.reset: true` goes to the first state.

An `oee` node takes what is new about the machine `msg.topic` (at most 200): `running`,
`reason`, `good`, `bad` (pieces since the last message) and `cycle` (ideal seconds for a
piece), by default from `msg.payload`. Output 1 sends the running `per` `shift` or
`day` every `every` seconds, output 2 each one that ended, `late` seconds after. `msg.payload`
is the OEE in per cent; `msg.oee` has `availability`, `performance`, `quality`, `oee`
(per cent, `null` if unknown), `planned`, `running`, `stopped` (seconds), `stops` and
`plannedStops` (seconds by reason), `good`, `bad`, `name`, `day`, `start`, `end` (ms) and
`final`. Only time and pieces in shifts of the `calendar` count; stops with a reason
listed in `planned` are no loss.

Both go by `msg.timestamp`, else now, and keep their state in the context store `store`.

A `unit` node converts the value at `value` from `msg.unit` (else `from`) into the unit in
the list `to` that measures the same and sets `msg.unit`. For an object the units are in
`msg.units` by name; what fits no unit of `to` stays. `Nm³` is no `m³`.

#### Meters and aggregates

Both nodes keep one state per `msg.topic` (at most 1000) in the node's
context, in the store named by `store`, and take `msg.timestamp` (milliseconds
since 1970 or a text) as the time of a value, else now. `msg.reset` forgets
the topic, or without one all.

A `counter` node turns readings into consumption. `msg.counter` has `event`,
`delta`, `total`, `reading`, `previous` and, if time has passed, `seconds` and
`perHour`.

| Output | `msg.counter.event` |
|---|---|
| 1, `msg.payload` = `delta` | empty, `overflow` (started over at `size`), `reset` (the reading follows from the odd one before, not from the last good one) |
| 2, message unchanged | `first`, `lower`, `jump` (more than `perHour` allows); not counted |

Without `perHour`, a lower reading is an overflow if the meter counted at most
a tenth of `size`. With it, the limit decides, and at least one hour's worth
is always possible.

An `aggregate` node sends one `result` (`avg`, `min`, `max`, `sum`, `count`,
`first`, `last`, `range`, `stddev` of a sample, `median`, `percentile`
interpolated, `all`) of a number, or of every number in an object. `window` is

| `window` | Sends |
|---|---|
| `time` | one result per period of `length` seconds, counted from midnight in the server's time zone |
| `count` | one result per `count` values |
| `lastTime`, `lastCount` | with every value the result of the newest `length` seconds or `count` values (at most 10,000) |

A period ends with the first value of a later one, or `late` seconds after its
end and after the last value that came. A value whose period was sent is an
error, and so is one more than a minute in the future. `msg.aggregate` has
`result`, `count`, `start` and `end` (UTC); for periods `msg.timestamp` is the
start. The state is written every ten seconds and when the flow stops.

#### Watching

`watchdog` and `health` keep one state per `msg.topic` (at most 1000) in the
node's context, in the store named by `store`; `msg.reset` forgets the topic,
or without one all. Both go by the time a message arrives, and start it anew
when the flow starts.

A `watchdog` node sends when nothing came for `timeout` seconds (output 1) and
when messages come again (output 2). With `changes` only another payload
counts. `msg.payload` is a text, `msg.watchdog` has `event` (`missing`,
`back`), `missing`, `name`, `topic`, `time`, `seconds` and, if there was one,
`last`. `topics` limits it to these, which are expected from the start;
`fromStart: false` waits for the first message of each. Without `topics` and
before any message came, `topic` is empty.

A `health` node reads true or false (`value`; `meaning` says whether true is
`healthy` or a `fault`), and is healthy if all its topics are. It sends when
that changes: `msg.payload` true or false, `msg.health` with `healthy`, `name`
and `faults`. `timeout` makes silence a fault, `pending` the time before the
first message. `critical: false` leaves `/api/ready` alone.

A `certificate check` node looks ten seconds after the start, every `every`
hours and with every message at the certificates of all running `tls-config`
nodes and of the server (`own`), and at those that `hosts` show.

| Output | Sends |
|---|---|
| 1 | a certificate that ends within `within` days or has ended: once for each, again every `repeat` days |
| 2 | a reported one that is good again |
| 3 | every certificate with every check, `msg.payload` = days left |

`msg.certificate` has `name`, `kind` (`certificate`, `ca`, `server`, `host`),
`state` (`ok`, `expiring`, `expired`), `days`, `ends` and, where they apply,
`flow`, `node` and `host`.

A `fleet status` node on a hub looks at its servers (*Fleet*) every 5 s; `servers`
has words that must be in the name, ID or labels, as in the search of the editor.

| Output | Sends |
|---|---|
| 1 | a problem that begins, once: `offline` for `offline` seconds (120; `shutDown: false` leaves out servers that were shut down), a `fault` (`faults`; each fault of a `health` node, a flow that could not start, two servers with one identity) or `outdated` (older than `version`, or than the hub if that is empty) |
| 2 | a problem that is over, or whose server is not watched any more |
| 3 | for each message that comes in: `msg.payload` is the list of servers, `msg.fleet` has `servers`, `online` and `offline` |

`msg.topic` is the same when a problem begins and ends, `msg.payload` a text.
`msg.fleet` has `event` (`problem`, `solved`, `removed`), `problem`, `reason`,
`problemSince`, `id`, `name`, `labels`, `version`, `online`, `stopped`, `since`, and
while the server is online `ready`, `flows`, `running`, `faults`, `queued` and
`failed`. What was reported is kept in the node's context. While a server is away its faults and version stay as they were;
after a start of the hub the time for `offline` begins anew. A version that is not
a number (`dev`) is never outdated.

#### Live values

`GET /api/dashboards/{id}/live` is a WebSocket of its own (same
authentication as `/ws`) that carries `LiveMessage`s from the server only:

| `type` | Sent | Contents |
|---|---|---|
| `snapshot` | after connecting and when the dashboard changes | `dashboard` and all its `points` |
| `notices` | when what this login sees of them changed | all `notices`; `snapshot` has them too |
| `points` | when points changed, at most five times a second | the changed points, newest value only |
| `alive` | every 10 s | nothing; a browser is not told when its network is gone |

`serverTime` in every message lets the page work out ages without trusting
its own clock. The page takes 25 s of silence for a lost connection and then
shows no value as current.

## Authentication and origins

Without access protection the server listens on this computer only and
answers requests without a login if they name it `localhost` (or a loopback
address) and carry no header of a proxy; others get `403`. Told to listen on
the network (`-host`), it needs a login that does not exist yet:

| Endpoint | Request | Response |
|---|---|---|
| `GET /auth/setup` | – | `SetupInfo`: `state` is `none` (a login exists, or `noAuth`), `open` (this computer only) or `required` (locked) |
| `POST /auth/setup` | `SetupRequest`; `code` from the server's log in the state `required` | creates the first user, who may do everything, and answers like `POST /auth/token`. `403` wrong code, `409` there is a user already, `422` name or password not usable, `429` after a few attempts |

Both are public. From the first user on every request needs a login; open
WebSockets are closed. `docs/CONFIGURATION.md` (*Who can reach the server*)
has the whole table.

The server accepts browser requests from its own origin only: a browser request or WebSocket handshake whose `Origin`
host differs from the request `Host` is refused (`403 origin not allowed`),
which keeps a page on another site from deploying or importing anything
with a cross-site request. `-allowed-origins` (or `GORED_ALLOWED_ORIGINS`,
comma-separated `scheme://host[:port]`, or `*`) allows other origins: they
get CORS headers (`Access-Control-Allow-Origin` echoing the origin,
`Vary: Origin`, allowed methods and the `Authorization`/`Content-Type`
headers) and their `OPTIONS` preflight is answered with `204`. Non-browser
clients send no `Origin` and are never affected.

`-auth-token` (or `GORED_AUTH_TOKEN`; at least 16 characters of
`A-Z a-z 0-9 . _ ~ -`) turns authentication on for everything under
`/api/`, for `/ws` and for `/metrics`; `/api/health`, `/api/ready`, `/api/active`, `/api/version` and
the editor's static files stay public. Clients present the token as

| Where | How |
|---|---|
| REST and `/metrics` | `Authorization: Bearer <token>` |
| WebSocket handshake | the subprotocol list `gored, gored.token.<token>` (browsers cannot set headers there; the server selects `gored`), or `?access_token=<token>` for scripts |

A missing or wrong token is `401` with `WWW-Authenticate: Bearer`. The
editor stores the token in `localStorage` (`go-red.token`) after asking for
it once, and sends it on every request and handshake.

### Users

`adminAuth` in the config file (YAML only) adds users, as Node-RED's
setting of the same name does. It replaces the users created in the editor,
with `POST /auth/setup` or `-set-admin` (`<dataDir>/.users.json`):

```yaml
adminAuth:
  type: credentials          # the only type; for a sign-in provider see below
  sessionExpiryTime: 604800  # seconds a login lasts, default 7 days
  users:
    - username: admin
      password: "$2a$08$..." # bcrypt; `go-red -hash-password` reads a password on stdin and prints one
      permissions: "*"       # everything
    - username: viewer
      password: "$2a$08$..."
      permissions: read      # GET requests and watching over the WebSocket
    - username: engineer
      password: "$2a$08$..."
      permissions: [develop, "deploy:press"]  # edits everything, deploys one area
    - username: family
      password: "$2a$08$..."
      permissions: [dashboard:home:operate, dashboard:garden]
  default:
    permissions: read        # optional: what requests without a login may do
```

Hashes from Node-RED's settings (`node-red admin hash-pw`, `$2a$`/`$2b$`)
work unchanged. Permissions are `"*"`, `read`, [rights for
flows](#rights-for-flows) or [for dashboards](#rights-for-dashboards), or a list of them;
Node-RED's finer scopes such as `flows.read` are refused at startup.

| Endpoint | Request | Response |
|---|---|---|
| `GET /auth/login` | – | `{type: "credentials", prompts: [{id: "username", type: "text", label: "user.username"}, {id: "password", type: "password", label: "user.password"}]}`; `{}` without users |
| `POST /auth/token` | form (`application/x-www-form-urlencoded`) or JSON: `client_id` (`node-red-editor` or `node-red-admin`), `grant_type: "password"`, `scope` (`*` default, or `read`), `username`, `password` | `200 {access_token, expires_in, token_type: "Bearer"}`; `403` for a wrong name or password, `400` for another client, grant or scope, `404` without users. Rate limited like import and deploy |
| `POST /auth/revoke` | form or JSON `token` (default: the request's own bearer token) | `200 {}`; the token stops working |

These three are public. The token is presented like the static one
(header, WebSocket subprotocol, `access_token`). Its permission is the
user's, narrowed to the requested scope. A request that the permission does
not cover is `403 permission denied`; a
request without a token gets the `default` permission if one is set (a
wrong or expired token is still `401`). `-auth-token` keeps working beside
users, with full permission (Node-RED's `tokens` setting). Tokens are
random 256-bit values; `<dataDir>/.sessions.json` (mode 0600) keeps only
their SHA-256 hashes with user, permission and expiry, so a restart keeps
the logins. At startup the sessions of users removed from the config, or
whose permission shrank, end.

The editor asks `GET /auth/login` after a `401`: with users it shows a
user name and password form (and a link to enter the static token
instead), without them the token field. The main menu names the signed-in
user and signs out (`POST /auth/revoke`).

### OpenID Connect

`adminAuth.oidc` lets users sign in through a provider such as Authelia,
Authentik, Keycloak or Entra ID, instead of or beside `users`:

```yaml
adminAuth:
  oidc:
    name: Authelia                 # on the button; default: the issuer's host
    issuer: https://id.example     # https, except on localhost
    clientId: go-red
    clientSecret: ...              # or GORED_OIDC_CLIENT_SECRET; empty for a public client
    redirectUrl: https://red.example/auth/oidc/callback  # register it at the provider
    scopes: [profile, email]       # default, besides openid; some providers need groups or offline_access
    groupsClaim: groups            # default
    logout: provider               # default; local leaves the provider's session alone
    permissions: read              # optional: for everybody the provider signs in
    users:                         # who gets what; all matching entries add up
      - group: admins
        permissions: "*"
      - email: ada@example.com     # or "@example.com" for a domain
        permissions: read
      - subject: 3f1c...           # the sub claim
        permissions: [dashboard:home:operate]
```

Whoever gets no permission is refused. An address only counts if the
provider says `email_verified`. What the ID token lacks is asked from the
userinfo endpoint. The user name is the verified address, else the subject.

| Endpoint | Meaning |
|---|---|
| `GET /auth/oidc/login?next=/path` | sends the browser to the provider (authorization code flow with PKCE, state and nonce); `next` is a path on this server |
| `GET /auth/oidc/callback` | checks the answer, starts a session and goes to `next` with the fragment `#signed-in`; an error is a small HTML page |
| `POST /auth/oidc/token` | `{access_token, expires_in, token_type, user}`, once within a minute after the callback, by an `HttpOnly`, `SameSite=Strict` cookie; else `401` |

All three are public, and `404` without a provider. `GET /auth/login` then has
`oidc: {name, url}`; without `users` its `type` is `strategy` with one
button, as Node-RED answers. The access token is used like every other one.
`POST /auth/revoke` answers `{logoutUrl}` when the browser should go on to
sign out at the provider; `redirectUrl`'s origin with the path `/` has to be
registered there as the place to come back to.

Every 5 min a session in use is confirmed with its refresh token. A
provider that refuses ends it, and groups that changed change the rights. A
provider that does not answer gets an hour. Without a refresh token a session
lasts an hour, else `sessionExpiryTime`. These sessions are only in memory:
after a restart users sign in again.

### Rights for flows

| Permission | Allows |
|---|---|
| `*` | everything (administrator) |
| `read` | seeing everything in the editor except the audit log, users and devices |
| `develop`, `develop:<area>` | changing drafts, of all flows or those of one [area](#areas); includes `read` |
| `deploy`, `deploy:<area>` | deciding what runs: deploy, stop, go back, trigger a message, send failed messages again or delete them, delete context values; includes `read` |

Several add up. `rules` in `cmd/go-red/rights.go` has every route; a new one
is for administrators until it is there. In short:

| What | Needs |
|---|---|
| save a flow, delete one that does not run | `develop` for the flow |
| delete a running flow, find values with a config node (`explore`) | `develop` and `deploy` for the flow |
| create a flow, a data point, a library entry; order the tabs | any `develop` |
| subflows, shared config nodes, imports; push, fetch, delete a branch | `develop` for all flows |
| restart after changed parameters (`/api/parameters/apply`), delete global context | `deploy` for all flows |
| what changes at once, without a deploy: dashboards, existing data points, switching, creating and merging branches, Node-RED's admin API | `develop` and `deploy` for all flows |
| save a version | any `develop` or `deploy` |
| restore a version | `develop` for the flow or, for a subflow, all flows; both rights for all flows for a dashboard |
| parameters, the Git server, users, areas, devices, the fleet and the hub, the audit log | `*` |

`POST /api/flows/{id}/rollback` needs `deploy`; an entry that only fills the
draft needs `develop`, and bringing back what the flow used (`restore`)
`deploy` for all flows. Operating dashboards is a right of its own.

These rights divide work among people who trust each other; they do not
separate tenants. Everybody who gets into the editor sees every flow. Whoever
may edit *and* deploy a flow runs code on the server, with all the server
releases to flows. Deploying a flow also runs the current drafts of the
subflows and shared config nodes it uses.

#### Areas

An area is a name for flows that belong together, such as a line or a team:
1 to 64 letters, digits, `-` and `_`. A flow is in one or none. Flows in none
need the right for all flows. `<dataDir>/.areas.json` (`schemaVersion` 1)
keeps them: they are part of who may do what on this server, so they are
neither in versions nor in exports, and stay when the branch changes. A new
flow of somebody with rights for areas only goes into the `area` of the
request, which has to be one of theirs, or their first.

| Endpoint | Request | Response |
|---|---|---|
| `GET /api/areas` | – | `Areas {flows: {<flowId>: <area>}}`, only flows that are in one |
| `PUT /api/areas/{id}` | `AreaRequest {area}`, empty for none | `Areas`. Needs `*`; `404` for an unknown flow, `400` for a wrong name |

#### Managing users

| Endpoint | Request | Response |
|---|---|---|
| `GET /api/users` | – | `Users {editable, users, minPassword}`. `editable` is `false` when the config file names the users: it is the place to change them then |
| `POST /api/users` | `UserRequest {username, password, rights}` | `201 User` |
| `PUT /api/users/{name}` | `UserRequest` with `rights`, `password` or both | `User`; ends the sessions of that user |
| `DELETE /api/users/{name}` | – | `204`; ends the sessions |
| `POST /api/me/password` | `PasswordRequest {current, password}` | `204`; a new password of one's own. Ends the other sessions of the user, not this one. Rate limited like a login |

All but the last need `*`. Errors have a `code`: `unknown` (`404`), `taken`,
`lastAdmin` (one administrator has to stay) and `fixed` (users of the config
file) (`409`), `oldPassword`, `noRights`, `username` and `password` (`422`).
A user who signs in through a provider has no password here.

### Rights for dashboards

`dashboard:<id>` allows looking at a dashboard, `dashboard:<id>:operate` also
operating it. `read` includes looking at every dashboard but not operating;
`[read, dashboard:home:operate]` adds that for one. Without `read` nothing
else is open: no flows, no editor, no context, no debug, no `/metrics`. A
user without it reaches exactly

- `GET /api/me`, `POST /api/me/password`, and `GET /api/dashboards` with only the own dashboards;
- `GET /api/dashboards/{id}`, `/live`, `/history`, `/image` and `/commands` of these;
- `POST /api/dashboards/{id}/commands` and `/answers` where operating is allowed.

The [audit log](#audit-log) needs `*`, because it names people.

Everything else is `403`, or `401` if the request has no login and the right
comes from `default`. New endpoints are closed until they are added to
`allowed` in `cmd/go-red/auth.go`; `access_test.go` calls every route.
Points in these answers have no `source`, so names of flows and nodes stay
unknown. The rights in the config file name an ID: a new dashboard with the
ID of a deleted one is open to the same users.

`GET /api/me` (`Access`) says who the request comes from (`user`, `device`,
`anonymous`), whether the editor is open (`editor`) and changes are allowed
(`edit`: everything; `develop` and `deploy`: `{all, areas?}`), and lists the
dashboards with `operate`. `minPassword` is there if the login can change its
password. Whoever may open the
editor also gets `instance` (`id`, `name`, `labels`). Pages use it to hide what
would be refused. The editor sends a user without `read` to the first own
dashboard. A live socket checks its login every 10 s and closes when that ended
or its rights changed. The editor's WebSocket closes at once when a user or
device is changed or deleted, else within 30 s.

### Devices

A screen without a keyboard, such as a tablet on the wall, is paired instead
of logged in. It needs a server with logins (`-auth-token` or `adminAuth`);
otherwise these endpoints are `404`.

| Endpoint | Request | Response |
|---|---|---|
| `POST /auth/device` | – | `PairingStart`: `code` to show, `secret` to keep, both good for 10 min. Public; `429` when too many devices wait |
| `POST /auth/device/token` | `PairingRequest` | `PairingResult`, `token` empty until the device is approved; `404` when the code ran out. Public; ask every `interval` seconds |
| `GET /api/devices` | – | `Device[]` |
| `POST /api/devices` | `DeviceRequest` | `201 Device`: approves the device that shows `code`. Needs `*`; `404` for a wrong code |
| `PUT /api/devices/{id}` | `DeviceRequest` without `code` | `Device`: new name or rights, at once |
| `DELETE /api/devices/{id}` | – | `204`: the device is out |

A device only gets rights for dashboards, never `read` or `*`. Its token does
not expire. `<dataDir>/.devices.json` (mode 0600, `schemaVersion` 1) keeps a
SHA-256 hash of it; a damaged file is set aside as `.devices.json.damaged`
and the devices have to be paired again. Commands carry the name of the
device as user, which therefore must not be the name of a user in the config.
Deleting a dashboard takes the rights for it from every device.

### Fleet

Any server with logins can be the hub of others: they connect to it and tell how
they are. The connection goes from the server to the hub, so nothing has to be
opened at the server. The hub sees the log and debug output of a server, and
rolls out flows to it, only if an administrator there allows it.

On the hub:

| Endpoint | Request | Response |
|---|---|---|
| `GET /api/fleet` | – | `Fleet`: the servers with their last `status`, by name. `logins` is `false` on a server without logins, which cannot be a hub |
| `POST /api/fleet/invitations` | – | `201 FleetInvitation`: a code for one server, good for 24 h. Needs `*` |
| `DELETE /api/fleet/servers/{id}` | – | `204`: the server is out, its connection ends at once. Needs `*` |
| `GET /api/fleet/servers/{id}/watch` | `what=log`, or `what=debug` and `flow` | a WebSocket with the log of the server or the debug output of a flow, see below. Needs `*` |
| `GET /api/fleet/rollouts` | – | `Rollouts`, the newest first; `approval` says that each needs a second person |
| `POST /api/fleet/rollouts` | `RolloutRequest` | `201 Rollout`. Needs `*` |
| `POST /api/fleet/rollouts/{id}/{action}` | – | `Rollout`: does one of its `actions`. Needs `*` |
| `GET /api/fleet/standby`, `POST …`, `POST …/{id}/active`, `DELETE …/{id}` | see *Standby groups* | changing needs `*` |
| `POST /api/fleet/join` | `protocol`, `code`, `secret`, `instance` | `204`. Public; for servers, with a code from the hub. At most 60 a minute and address |
| `GET /api/fleet/connect` | – | the WebSocket of a server, which shows its secret as bearer token; `401` for an unknown one. No other login opens it, and the secret opens nothing else but the next |
| `GET /api/fleet/content` | `rollout` | what a server was offered, for the same secret; `404` for everything else |

On the server that has a hub:

| Endpoint | Request | Response |
|---|---|---|
| `GET /api/hub` | – | `HubLink`; `url` is empty without a hub |
| `PUT /api/hub` | `HubRequest` | `HubLink`: joins with the code. Needs `*` |
| `PUT /api/hub/access` | `HubAccess` | `HubLink`: whether the hub may look at the `log` and at `debug` output, bring flows (`rollout`) and decide whether they run here (`standby`). Nothing at first. A server in a standby group only takes back `standby` with `?alone=true`. Needs `*` |
| `DELETE /api/hub` | – | `HubLeft`: leaves. `told` is `false` if the hub could not be told and still lists the server. In a standby group only with `?alone=true`. Needs `*` |

- `url` has to be https; http only works for a hub on the same computer. `ca`
  are certificates (PEM) to trust beside those of the system. Redirects are
  not followed; `HTTPS_PROXY` and `NO_PROXY` count. The rules for flows
  (`flows.network`) do not, since only an administrator sets the address.
- Errors have a `code`: `code` (wrong, used or expired), `known` (the ID is in
  the fleet: remove it first), `self`, `request`, `full` (2000 servers or 500
  open codes), `logins`, `url`, `insecure`, `certificate`, `joined`, `notjoined`,
  `unreachable`, `untrusted`, `nohub`, `held` (the server is in a standby group),
  `member` (likewise, on the hub).
- The server makes its secret itself. The hub keeps a SHA-256 hash of it, and of the open
  codes, in `<dataDir>/.fleet.json`; the server has the address in
  `<dataDir>/.hub.json` and the secret with its credentials (both files mode
  0600, `schemaVersion` 1). A damaged file is set aside as `….damaged`, and
  the servers have to join again. Flows cannot reach the files.
- A server reports when something changed, looking every 5 s: identity,
  version, system, readiness, flows and their status, faults of its `health`
  nodes, messages waiting in queues and failed ones, and the certificate that ends next.
  No messages, settings or values of flows. A report has at most 1 MB, 1000 flows
  and 100 faults. `allow` says what the hub may do, `rollout` how the last one went.
- `online` ends when the connection does, or after 45 s of silence. A server that
  was shut down is `stopped`. The hub keeps the last status in memory only.
- Without its hub a server runs on and tries again, after 1 s at first and
  then up to a minute (plus chance, so that not all come at once); after a refusal
  every few minutes. `problem` is `unreachable`, `untrusted`, `nohub`,
  `rejected` (the hub does not know it any more) or `replaced`.
- Two servers with one identity, as after copying a data directory, take the connection
  from each other. When that happens again within 10 min the hub shows `twice`.

Messages on the socket of a server are JSON: `{"type":"report","protocol":1,"instance":{…},"status":{…}}`
and `{"type":"leave"}` from the server. Unknown types are ignored. The hub closes
with 4001 (another connection took its place) or 4002 (removed).

To look at the log or debug output the hub sends
`{"type":"watch","id":"1","watch":{"what":"debug","flow":"press","user":"ada"}}` and later
`{"type":"unwatch","id":"1"}`. The server checks what it allows, whatever the
hub believes, and answers with `{"type":"feed","id":"1","entries":[…],"missed":0}`
until `{"type":"end","id":"1","reason":"denied"}`. The reasons are `denied`, `busy`
(8 look already) and `gone` (no such flow).

- The browser gets `FleetWatchMessage`s: `entries`, `alive` every 10 s, and
  `end` with a `reason`, also `offline` when the server is not connected (any
  more). The first entries are those before: up to 500 lines of the log, or the
  last 200 debug messages of the flow and of the config nodes of all flows.
- Every server keeps the last 1000 lines of its log in memory for this, in
  the level it logs (`logLevel`), at most 4 KB of text and 4 KB of attributes each. The setup code is
  not in them.
- A flow never waits for who watches. A server sends about 256 KB a second for each
  watch; what does not fit is only counted (`missed`). A debug payload over 16 KB is
  cut and sent as text.
- Taking the permission back ends what is watched at once. It is kept over a restart; a server
  that joins a hub anew starts with none.
- The audit log of the hub gets `fleet.watch` for every connection, that of the server
  `fleet.watched` with the user the hub names, once in 10 min for the same user and subject.

### Rollouts

A rollout brings flows to servers of the fleet, with the subflows and
shared config nodes they use: the drafts of the hub or, with `version`, those of a saved
version. They are packed when it is made, so later edits change nothing. Secrets are left
out; `secrets` names the nodes that had some.

- `stages` are numbers of servers (`count`) or percentages (`percent`), growing;
  all servers follow after the last. The servers get it in the order of the request.
  A server that is offline or does not allow rollouts gets it when that changes.
- `minutes` is how long a server watches itself, `maxErrors` how many errors the nodes
  of the flows may have in that time (`-1`: any number). `pause` waits after each stage,
  `undoAll` undoes it everywhere if one server fails, `overwrite` replaces what
  was changed on a server.
- `state` is `waiting` (for an approval), `running`, `paused`, `stopped` (a server
  failed, or a user stopped it), `done`, `undoing`, `undone` or `ended`. `actions` are what
  can be done now: `approve` (not by who made it), `continue` (without the
  servers that failed), `retry`, `stop`, `undo`, `end`.
- A server can be in one rollout at a time until it is `done`, `undone` or `ended`.
- Errors have a `code`: `targets`, `stages`, `empty` (a flow without nodes), `large` (over 16 MB), `busy` (a server is in
  another rollout), `action`, `same`, `names` (approvals need user names).
- The hub keeps the open rollouts and the last 30 others in `<dataDir>/.rollouts/`.

The hub sends `{"type":"rollout","rollout":{"id":"….1","by":"ada","hash":"…","seconds":600,"maxErrors":10}}`;
the server fetches the content, checks the hash and tells in its reports how it goes:

| State | Meaning |
|---|---|
| `loading`, `trial` | on its way; installed, and the server watches itself |
| `done` | the trial went well and the hub was connected after it |
| `refused` | nothing was changed: `denied`, `content` (could not be loaded), `changed` (somebody changed the flows there), `missing` (node types) |
| `undone` | everything is as before: `failed` (did not start), `trouble` (a flow does not run, a new fault for 30 s, too many errors), `hub` (no connection for 10 min after the trial), `crash`, `asked` (`{"type":"undo","id":"…"}`) |
| `stuck` | it could not be put back; `text` says why, somebody has to look there |

Putting back restores the flows that ran and the drafts, as a rollback does, and
deletes flows and subflows that were new. Shared config nodes that were new stay, unused.
The server keeps this in `<dataDir>/.rollout.json`, without secrets; the
states themselves are among the deploys of the flow (`kind` `rollout`).

Both audit logs have it: `fleet.rollout`, `fleet.rolloutAction` and `fleet.rolloutState` on the
hub, `fleet.receive` on the server.

### Standby groups

Two to five servers of a fleet can have the same flows, of which only one runs
them. Which one, the hub decides. If it is gone, another takes over. Every server has to
allow that (`HubAccess.standby`).

| Endpoint | Request | Response |
|---|---|---|
| `GET /api/fleet/standby` | – | `StandbyGroups`: `holder` is the active server, or the last one if `lost` |
| `POST /api/fleet/standby` | `StandbyRequest` | `201 StandbyGroup`. All servers have to be connected and allow it. Needs `*` |
| `POST /api/fleet/standby/{id}/active` | `StandbySwitch` | `StandbyGroup`: this server takes over (`wanted`) as soon as the other one has stopped its flows. Needs `*` |
| `DELETE /api/fleet/standby/{id}` | – | `204`. The active server goes on by itself, the others stay as they are. Needs `*` |
| `GET /api/standby` | – | on every server: `Standby`, whether its flows run and why not |

Errors have a `code`: `name`, `size`, `seconds` (10 to 3600), `taken` (in a group
already), `notallowed` (not connected, or does not allow it), `notready`, `groups` (500).

- The active server has a lease of `seconds`. It asks for the next one every fifth
  of that time, at most every 10 s. The lease counts from when it was asked for, on a clock that
  runs on while the computer sleeps too. Without an answer in time the server stops its flows.
- The hub gives the lease to another server 15 s after it ran out (`takeover`), so the
  first one has had time to stop. A server that shuts down gives it back, and the next one
  starts at once. One that comes back is a reserve; nothing switches back by itself.
- **Without the hub no server is active after `seconds`.** The server cannot know
  whether only its own line is down, and two active ones are worse than none.
  The hub starting again within that time changes nothing. If it was away longer, the server
  that was active goes on.
- Flows with `Flow.config.runOnReserve` run on all servers of the group, all the time, together
  with the shared config nodes they use. So they have their connections and values
  ready when the server takes over. A `leader gate` node in front of what acts lets
  messages through (output 1) only while the lease of its server counts, and otherwise sends
  them to output 2. With `takeover` `last` it keeps the last message of each `msg.topic` (at
  most 1000) on a reserve, and sends those not older than `maxAge` seconds when the server
  takes over. Links do not reach flows that wait.
- Otherwise a reserve does everything but run flows: they can be edited, deployed and
  rolled out, and wait with their status `running`. Nodes do not start, so there are no
  connections, timers and HTTP endpoints. Sending a message there is a `409`.
- Not shared are context, queues, failed messages and data points: a reserve starts
  with its own. To see whether the servers run the same, `FleetFlow.hash` identifies a flow
  with the subflows and shared config nodes it uses, without secrets.
- `Standby.reason` is `reserve`, `hub` (no answer) or `orphan` (the group is
  gone; the flows wait until somebody starts them). `alone=true` makes a server leave and
  run its flows whatever the others do. In its group nobody takes over then (`alone`) until
  somebody chooses a server.
- What a flow already sent cannot be taken back, and a server that hung as a
  whole (a paused virtual machine) notices only up to a quarter of a second after it goes on that
  its time is over.

The server keeps its group in `<dataDir>/.standby.json`: with it, or if it is
damaged, flows wait for the hub after a start. The hub has them in
`<dataDir>/.standby-groups.json`; if it is damaged, all groups are gone as
after deleting them. On the socket the server sends
`{"type":"duty","duty":{"ref":7,"run":"…","active":true}}`, with `released` to give the lease back,
and the hub answers `{"type":"lease","lease":{"ref":7,"group":"…","name":"…","seconds":30,"active":true,"holder":"…"}}`.
`run` is another one after each start, so a copy of a server never shares its lease. A `lease`
without `ref` asks the server to ask now.

Both audit logs have it: `fleet.createStandby`, `fleet.switchStandby`, `fleet.deleteStandby`
and `fleet.standbyState` on the hub, `fleet.duty` on the server.

### Audit log

`<dataDir>/audit.db` (SQLite, mode 0600) keeps who did what. Entries are only
added; nothing in Go-RED changes or deletes one before its time
(`-audit-days`, default 365, `0` for good). Flows cannot reach the file.
Whoever may write to the data directory can change it: send the entries
elsewhere too (`-audit-log` writes them to the server's log) if it has to be
proof against that.

| Endpoint | Query | Response |
|---|---|---|
| `GET /api/audit` | `user`, `kind`, `target`, `result`, `from`, `to` (RFC 3339), `before` (an entry's `id`) | `AuditPage`: up to 100 entries, the newest first, `more`, and all names in the log |
| `GET /api/audit/export` | the same, `format=csv` (default) or `jsonl` | every matching entry, the oldest first, with the ID of the instance. The export gets an entry itself |

Both need the permission `*`. An `AuditEntry` has `time`, `user` (empty without a
login by name), `via` (`login`, `device`, `token`, `anonymous`, `open` for a
server without logins, `server`), `address`, `action`, `target` and its `name`
at that time, `result` and `details`.

- `action` is `<kind>.<verb>`. Kinds are `flow`, `subflow`, `message`
  (sending one from the editor, failed messages), `point`, `dashboard`, `project`,
  `library`, `parameter`, `fleet`, `context`, `access` (logins, users, devices), `server` and
  `audit`. `auditActions` in `cmd/go-red/audit.go` lists what every route is.
- `result` is `ok`, `failed` (with `details.status` and `details.error`) or
  `denied` for a missing permission. Failed logins and refused requests get at
  most 30 entries per address and minute. The name of a failed login is only
  kept if that user exists.
- A saved flow lists its nodes that were `added`, `removed` or `changed`, with the
  names of the changed fields but not their values. The editor saves while one
  works, so a sitting has many entries; its dialog shows them as one. A save
  that changes nothing and one that lost to a newer revision get none.
- Actions on several flows (import, merging, switching branches, `POST /flows`)
  list the changed ones in `details.flows`.
- Reading gets no entry, and neither do messages that flows send themselves.

An entry is on disk before the request is over. If it cannot be written, the
action still counts and the entry goes to the server's log.

### Rate limit

Import and deploy are rate limited per client address: `-rate-limit N`
requests per minute (default 60, burst of a quarter of that, `0` disables);
over the limit the answer is `429` with `Retry-After: 1`.

## Operations

`GET /metrics` exposes, in the Prometheus text format:

| Series | Labels | Meaning |
|---|---|---|
| `gored_build_info` | `version`, `go`, `variant` | always 1 |
| `gored_instance_info` | `id`, `name`, and the labels of the instance | always 1; tells servers apart. To get a label onto another series: `gored_flows * on (instance) group_left (line) gored_instance_info` |
| `gored_uptime_seconds` | – | seconds since start |
| `gored_flows` | `status` (`running`, `draft`, `error`) | known flows by status |
| `gored_node_messages_total` | `flow`, `node`, `type` | messages a node handled since its flow was deployed |
| `gored_node_errors_total` | `flow`, `node`, `type` | failed executions of that node |
| `gored_node_dropped_total` | `flow`, `node`, `type` | messages lost at that node: the flow was full, or it was replaced |
| `gored_node_duration_seconds` | `flow`, `node`, `type`, `le` | histogram: how long a node took for a message, from getting it until it was done with it, waiting for an answer included; only nodes that had a message. 95 % were faster than `histogram_quantile(0.95, sum by (le, flow, node) (rate(gored_node_duration_seconds_bucket[5m])))` |
| `gored_flow_queued_messages` | `flow` | messages waiting in a running flow |
| `gored_messages_dropped_total` | – | all lost messages since the server started, also those discarded when a flow stopped |
| `gored_queue_messages`, `gored_queue_bytes` | `flow`, `node` | what waits on disk in a running `queue` node or in the buffer of a node |
| `gored_queue_oldest_timestamp_seconds` | `flow`, `node` | when the oldest of these messages came, in seconds since the epoch; absent for an empty queue |
| `gored_failed_messages` | `flow` | failed messages that wait for somebody, for flows that keep them |
| `gored_http_requests_refused_total` | `flow`, `node`, `type`, `reason` | requests refused before they reached a flow |
| `gored_certificate_expiry_timestamp_seconds` | `flow`, `node`, `kind` (`certificate`, `ca`, `server`) | when the certificates of a running `tls-config` and of the editor's own HTTPS (`server`, without a flow) end, in seconds since the epoch; alert on `… - time() < 14 * 86400` |
| `gored_ready` | – | what `/api/ready` answers, 1 or 0 |
| `gored_health_status` | `flow`, `node`, `name`, `critical` | what every running `health` node says, 1 or 0 with a fault |
| `gored_events_dropped_total` | – | runtime events dropped because the event queue was full |
| `gored_fleet_server_online` | `id`, `name` | on a hub: whether a server that joined it is connected, 1 or 0 |
| `gored_active` | – | what `/api/active` answers, 0 on the reserve of a standby group |
| `gored_standby_active` | `group`, `server` | on a hub: 1 for the active server of a standby group, 0 for the others |
| `gored_hub_connected` | – | on a server with a hub: whether it is connected to it, 1 or 0 |
| `gored_trace_spans_total` | `result` (`sent`, `dropped`) | steps of [traces](#traces) the collector took, or that were given up; only with tracing |
| `gored_websocket_clients` | – | connected editor clients |
| `go_goroutines`, `process_start_time_seconds` | – | process health |

### Traces

With `tracing.endpoint` (`docs/CONFIGURATION.md`) the server sends traces of
OpenTelemetry to a collector: OTLP over HTTP, JSON with gzip, `POST
<endpoint>/v1/traces`. A step (span) is one node handling one message, until it is
through with it; a source gives its message a step without length, an `http in`
node one that lasts until the request is answered. A node with a buffer has two:
storing the message, and handling it.

| Attribute | Where |
|---|---|
| `gored.flow.id`, `gored.flow.name`, `gored.node.id`, `gored.node.type` | every step; its name is that of the node, or its type |
| `http.request.method`, `http.route`, `http.response.status_code` | `http in`, whose steps are called `GET /orders/:id` |
| `http.request.method`, `server.address`, `http.response.status_code` | `http request` |
| `messaging.system`, `messaging.destination.name` | `mqtt out`, `kafka out` |
| `service.name`, `service.version`, `service.instance.id`, `gored.instance.name`, `gored.label.*` | the server (resource) |

A failed step has the text of the error. Payloads, headers and full addresses are
not in a trace.

`msg._traceparent` says which step a message comes from, in the
[form of the W3C](https://www.w3.org/TR/trace-context/). It goes along to other
servers, and a trace goes on where it came from:

| Node | Sends and reads |
|---|---|
| `http request`, `http in` | header `traceparent`; one set in the node or its `http-client` counts |
| `mqtt out`, `mqtt in` | user property `traceparent`, with MQTT 5 only |
| `kafka out`, `kafka in` | header `traceparent` |
| `remote link` nodes | in the message |

Whether a trace is recorded is decided where it begins and counts for all of it.
A message a node makes of several, such as `join`, goes on with the trace of one of
them. A message kept on disk goes on with its trace when it is sent later. Without
`tracing.endpoint`, messages have no `_traceparent`, and what other servers send is
ignored.

Server configuration comes from, in rising precedence, the defaults, a YAML
file (`-config go-red.yaml` or `GORED_CONFIG`; keys `port`, `host`, `noAuth`, `tls`, `dataDir`,
`webDir`, `maxInflight`, `maxMessages`, `logLevel`,
`authToken`, `allowedOrigins`, `rateLimit`, `backupKeep`, `backupInterval`,
`credentialSecret`, `contextStorage`, `contextFlushInterval`, `adminAuth`, `extensions` (`docs/EXTENSIONS.md`), `flows`, `tracing` (`docs/CONFIGURATION.md`); unknown keys are an error), `GORED_*` environment variables
(`GORED_PORT`, `GORED_HOST`, `GORED_NO_AUTH`, `GORED_TLS_CERT`,
`GORED_TLS_KEY`, `GORED_TLS_SELF_SIGNED`, `GORED_DATA_DIR`, `GORED_WEB_DIR`, `GORED_MAX_INFLIGHT`,
`GORED_MAX_MESSAGES`, `GORED_LOG_LEVEL`,
`GORED_AUTH_TOKEN`, `GORED_ALLOWED_ORIGINS`, `GORED_RATE_LIMIT`,
`GORED_FLOW_FILES`, `GORED_FLOW_ENV`, `GORED_FLOW_COMMANDS`, `GORED_DENY_NODES`, `GORED_FLOW_SECRETS`,
`GORED_FLOW_NETWORK`, `GORED_DENY_NETWORK`,
`GORED_BACKUP_KEEP`, `GORED_BACKUP_INTERVAL`, `GORED_CREDENTIAL_SECRET`,
`GORED_CONTEXT_STORAGE`,
`GORED_CONTEXT_FLUSH_INTERVAL`) and the flags of the same
names (`go-red -help`).

`GORED_AUTH_TOKEN`, `GORED_CREDENTIAL_SECRET` and `GORED_OIDC_CLIENT_SECRET` may
come from a file instead, named by the variable with `_FILE` at its end.

A credential property whose whole value is `${secret:<name>}` refers to the
file `<name>` in the directory `flows.secrets`. The reference is no secret: the
API returns it, and it is in flow files, exports and the Git repository. The
engine puts the content in when the node starts; a name that does not exist
fails the deploy. In other properties the text has no meaning. `${NAME}` is
likewise a reference and no secret, see *Parameters of a server*.

Node secrets are kept in `<dataDir>/credentials.json` (mode 0600):
`{version: 1, cipher: "aes-256-gcm", data}` where `data` is the base64 of a
random nonce followed by the AES-256-GCM ciphertext of
`{flowId: {nodeId: {property: value}}}`; the key is SHA-256 of
`credentialSecret`. Without `credentialSecret` a random key is generated
once into `<dataDir>/.credential-secret` (0600) and the server warns at
startup. Setting `credentialSecret` later re-encrypts the file with it and
removes the generated key; a `credentialSecret` that cannot decrypt the
file stops the server instead of discarding the secrets. Flow files
written before this store existed may hold secrets in the clear: loading
moves them into `credentials.json` and rewrites the flow file without them
(no backup of the old content is made). Backups and quarantined files are
cleaned once, at the first start of a server that can: their secrets go
into `credentials.json` where it holds none for that node yet, the files
are rewritten in place (migrated to the current schema version first, so
a property a migration made secret is found too), and
`<dataDir>/.secrets-scrubbed` records the run with a number; a build that
knows more secret properties raises it and cleans once more. A quarantined
file that is not JSON, or that is newer than the build, is left as it is,
with a warning.

`contextStorage` maps store names to `{module: memory | localfilesystem,
flushInterval}`; the entry `default` may instead name another store
(`default: file`). Without it there is one memory store. As flag and
variable it is written `default=memory,file=localfilesystem`. Context
(node, flow, global) survives a redeploy; `localfilesystem` keeps it in
`<dataDir>/context/<store>/global.json`, `flow/<flowID>.json` and
`node/<flowID>/<nodeID>.json` (mode 0600; IDs outside `[A-Za-z0-9_-]` are
written as `~` plus hex), written every flush interval, on undeploy and on
shutdown. Every deploy of a flow removes, in every store, the context of
nodes and subflow instances the flow no longer has, also what they left in
files while the server was down (Node-RED's `context.clean`).

`go-red -import-context <userDir>/context` copies the context of a
Node-RED `localfilesystem` store (`global/global.json`,
`<tab>/flow.json`, `<tab>/<node>.json`) into a `localfilesystem` store and
exits. The flows must be imported first: tab IDs change on import, node
IDs stay, so a node's context goes to the flow with that node and a tab's
context to the flow with most of the tab's nodes (from the installation's
`flows.json`). Keys present in both are overwritten; what finds no flow
(also the nodes inside subflow instances) is listed as skipped.

Flows are persisted one file per flow under `<dataDir>/flows/<id>.json`:
the flow's JSON object plus a top-level `schemaVersion` (currently 11; files
without it count as version 1 and are migrated on load). Version 10 replaced
`splitLines` of `tcp in` by `split`; the migration writes `split: "line"`
where it was on. Version 8 let
`websocket out` choose who gets a message; the migration writes `to: "all"`,
what such nodes did before. Version 6 moved
the inline private key of a `tls-config` with `certType: "pem"` from the
plain `key` to the secret `keyPem` (which loading then moves into
`credentials.json`); in the modes `files` and `env`, `key` stays the path
or variable name. Version 5 added
`groups` to flows and the subflow files below; its migration changes
nothing in older files. Version 4 gave
the Function node numbered output ports (`"0"`, `"1"`, …, formerly one
port `"output"`) and made `useMsg` default to `true`; the migration moves
the wires and writes `useMsg: false` where it was missing. Before a file is
overwritten a copy goes to `<dataDir>/backups/<id>.<UTC stamp>.json`, at
most one per `-backup-interval` (default 10 min) and `-backup-keep` (default
5) per flow; a file the server cannot parse at startup is moved to
`<dataDir>/quarantine/` and logged, so one bad file never keeps the others
from loading.

Subflows are persisted the same way, one file per subflow under
`<dataDir>/subflows/<id>.json` (the subflow's JSON object plus
`schemaVersion`), with backups in `<dataDir>/backups/subflows/` and
quarantined files in `<dataDir>/quarantine/subflows/`.

## Node-RED import and export

`internal/nodered` converts between Node-RED's `flows.json` (a flat array of
objects with `type`, `z`, `x`, `y`, `wires`) and Go-RED flows, in both
directions. The import is detected by the body's first byte (`[`), or by
an object whose `flows` is such an array.

That object brings Node-RED's credentials along: `credentials` is the
content of `flows_cred.json`, either in the clear (`credentialSecret:
false` in Node-RED) or encrypted as `{"$": "<32 hex digits IV><base64>"}`
(AES-256-CTR, key the SHA-256 of the secret). `credentialSecret` is the one
from `settings.js`, or `_credentialSecret` from `.config.runtime.json` when
Node-RED generated it. Each node's entry is mapped like the `credentials`
of an export (table below), so secrets end up in the credential store.
Without the secret, or with a wrong one, the flows are imported without
secrets and the first warning says so. The editor's import dialog offers
the file and the secret for a Node-RED export.

| Node-RED | Go-RED |
|---|---|
| `tab` | one `Flow` per tab (`label` → name, `info` → description, `disabled` → every node disabled); nodes without a tab land in a flow called *Imported flow* |
| node `x`, `y` (center) | `position` (top-left, `x - 70`, `y - 15`); the export adds the offset back |
| `wires[i][j]` | a connection from output port `i` to the target's `input`; port `0` is `output`, a switch's and a function's ports are `"0"`, `"1"`, … |
| `d: true` | `disabled: true` |
| a node of a package whose type is also one of Go-RED's own (`counter`, `aggregate`, `alarm`, `deduplicate`, `escalate`, `queue`, `watchdog`, `health`, `retry`, `validate`) | becomes Go-RED's node; with a warning if it has none of its settings |
| config nodes (`mqtt-broker`, `tls-config`, `websocket-listener`, `websocket-client`, `http proxy`, anything without `wires`) | without `z` a [shared config node](#shared-config-nodes); with the `z` of a tab or subflow a node of that flow or subflow, copied into others that reference it (`broker`, `server`, `tls`, `proxy`). The export writes `z` accordingly, and leaves it out for one that several tabs have a copy of. `global-config` (global environment variables) is not imported. `listener`, `auth`, `roles`, `subjectParam` and `schema` of `http in` and `websocket-listener` and the nodes they name are kept in both directions, as are the login profile, repeating and paging of `http request`, which has no login in Node-RED if it used a profile and no address if it used an `http-client`, what only Go-RED's `http response` can answer with, and what only Go-RED's [TCP nodes](#tcp-connections-and-telegrams), `join`, `trigger`, `file` and `file in` can do, including `clientCerts` of `tcp in`. **Node-RED ignores them: an endpoint exported to Node-RED is open there, and a `tcp in` accepts clients without a certificate** |
| `subflow` | a `Subflow` with a fresh id `sf-<uuid>` (`name`, `info` → description, `category`, `color`, `icon`, `env`, `outputLabels` → output labels); its nodes (`z` = the subflow id) become the subflow's nodes; `in[0].wires` become connections from `$in`, `out[k].wires` connections to `$out` port `k` (a wire from the subflow's own id is `$in` → `$out`). A second input and the status output are dropped with a warning |
| `subflow:<id>` | an instance node of type `subflow:<new id>`; `env` → `config.env`; output ports `"0"`, `"1"`, … |
| `group` | a `Group` of its tab or subflow (`nodes`, `style`, `env`, `x`, `y`, `w`, `h`); members on another tab are dropped with a warning |
| `env` entries | `EnvVar {name, type, value}`; types other than `str`, `num`, `bool`, `json`, `env` (e.g. `cred`, `jsonata`) become `str` with a warning |
| known types (inject, debug, function, switch, change, template, delay, trigger, exec, range, rbe, batch, split, join, link in/out/call, catch, status, complete, comment, sort, csv, html, json, xml, yaml, file, file in, watch, http in/request/response, mqtt in/out, tcp in/out/request, udp in/out, websocket in/out, junction) | properties are mapped field by field (`mapping.go`), e.g. `payload`/`payloadType` → typed `payload`; value types `str`, `num`, `bool`, `json`, `bin`, `re`, `date`, `jsonata`, `env`, `msg`, `flow`, `global` carry over; inject `props` → literal values in the `payload` message and the other types (`date`, `jsonata`, `bin`, `env`, `flow`, `global`) in `props` (export writes `props` plus the legacy `payload`/`payloadType`/`topic`), switch `propertyType` `jsonata`/`env` and the `jsonata_exp` operator, `http request` `ret`, `mqtt in` `datatype` and `http in` `skipBodyParsing` (a missing `ret` or `datatype` is text there; `ret: auto` is exported as `txt` with `retAuto`, which brings it back), split `property` → a `msg` property (default `payload`; `msg.parts.property` tells join where the parts are), join `mode: reduce` with `reduceExp`/`reduceInit`/`reduceInitType`/`reduceRight`/`reduceFixup`, and `mode: custom` with all its settings (its time limit sends what is there, as in Node-RED), trigger `extend`/`duration` (negative: repeat; 0: until a reset)/`units`/`reset`/`bytopic` (always by `msg.topic`; `overrideDelay` and a second output are not supported, with a warning), rbe `func` with its variants `…i` and `…Eq`, `gap` with `%` and `inout` (no `start` value, with a warning), catch `uncaught`, tcp in `datamode`/`newline`/`trim`, tcp out `beserver`/`end` (with a warning that a `tcp in` has to listen for `server`), tcp request `out`/`splitc`/`ret`/`newline`/`trim`, sort `seqKey`/`seqKeyType` (`msg` or `jsonata`; sorting an array inside a message is not supported, with a warning), inject `repeat`/`crontab`/`once`/`onceDelay` → `repeat` (`interval`, `time` for the *at a specific time* crontab `MM HH * * days`, `between` for `*/N H1-H2 * * days`, `cron` for anything else) with `interval`/`at`/`days`/`betweenEvery`/`betweenStart`/`betweenEnd`/`crontab`/`injectOnce`/`onceDelay` (export writes the same crontab shapes, weekday ranges expanded to lists), function `func`/`outputs`/`initialize`/`finalize`/`timeout` → `code`/`outputs`/`initialize`/`finalize`/`timeout` (`libs` is dropped with a warning), switch `rules[].t/v/vt` → `operator/value{type,value}`; an unsupported switch operator stays in place so the ports keep lining up, with a warning |
| link targets (`link out` `links`, `link call` `links[0]`) | a target on the same tab stays a node ID; a target on another tab becomes `flowId:nodeId` with the new flow ID of that tab (Node-RED IDs are global, Go-RED's per flow); a target missing from the export is kept with a warning. `link out` `mode` (`link`/`return`), `link call` `linkType` (`static`/`dynamic`) and `timeout` (seconds, default 30) carry over; the export drops the flow part again |
| `credentials` on a node (an export made with credentials) | `mqtt-broker` `user`/`password` and `http proxy` `username`/`password` → `username`/`password`, `http request` `user`/`password` → `user`/`password`, `tls-config` `passphrase` → `passphrase` (secrets go to the credential store); the files uploaded to a TLS config (`certdata`, `keydata`, `cadata`) become `certType: "pem"` with `cert`, the secret `keyPem` and `ca` (paths set beside them are dropped with a warning), and the export gives `certdata`/`cadata` back, never the key; `certType` `pfx` with a path becomes `p12` and `env` stays, in both directions (an uploaded PKCS#12 file is not imported, with a warning); other credentials are dropped with a warning. `http request` `authType` (`basic`, `digest`, `bearer`; also `profile`, which only Go-RED knows) carries over; without one a user means `basic`, as in older Node-RED. The export writes the user name back as `credentials.user` (`username` for `http proxy`), never a password |
| unknown types | kept with their raw properties (minus `id`, `type`, `z`, `x`, `y`, `wires`, `credentials`) and reported in `warnings`. All outputs are kept (ports `output`, `"1"`, `"2"`, …), and so are the config nodes that any of their text properties names; one without `wires` carries `_configNode: true` in its config and is exported as a config node again. A type that an extension provides is not unknown: its credentials are taken over too, under the names its schema has. The flow deploys: a node of an unknown type is a placeholder with the status `unknown type: <type>` that drops its messages (one warning in the debug log; Complete nodes do not fire) |

Warnings are de-duplicated with a count and returned by the import; the
editor shows a preview (format, tabs, unsupported types) before importing
and the warnings as a toast afterwards.

The export (`?format=node-red`) starts with the definition, groups and
nodes of every subflow the flow uses (also through other subflows), then
the tab, its groups and nodes; members carry `g`. The Go-RED export carries
the same subflows as `subflows: Subflow[]`. Either import creates every
subflow of the file under a fresh id (importing the same file twice makes
two copies) and answers with `subflows: [{subflowId, originalId, name}]`
next to `flows`; a Node-RED file with only subflows or config nodes is a
valid import. Both formats carry the shared config nodes the flow uses. The
import keeps their IDs and answers with `shared: {created, kept}`: one that is
here already (ID and type) stays as it is, with a warning if it differs, so a
flow from the test server uses the production broker in production. If another
type has the ID here, the imported node and what refers to it get a new one.

## Node-RED admin API

Next to `/api`, the server answers Node-RED's admin API at the root, so
tools written for Node-RED (`node-red-admin`, deploy scripts, CI jobs) work
against Go-RED. It sits behind the same middleware: origin policy, token or
user login (`/flows`, `/flow/…`, `/nodes`, `/settings`, `/context/…` are
protected; a `read` user may only `GET`), and `POST`/`PUT` of flows are
rate limited like deploys. Errors are Node-RED's `{code, message}`.

Flows travel as `flows.json` (converted by `internal/nodered`, see *Node-RED
import and export*): Go-RED's flows are the tabs, in tab order; a flow that
is not running is a tab with `disabled: true`, and a disabled tab that is
posted is saved without running (its nodes keep their own `d`). Config
nodes without `z` are the shared ones. A
stored secret is never sent: the node shows `credentials.has_<field>:
true` (`has_password`, `has_keydata`, …), and a node posted without that
credential keeps the stored value (send `""` to clear it). Tab and subflow
IDs become flow IDs: today's 16-hex-digit IDs and Go-RED's own unchanged,
older ones with a dot have it replaced by `-` (`1a2b3c4d.5e6f7` →
`1a2b3c4d-5e6f7`), the same way every time, so posting the same file again
updates the same flows; two IDs that collide that way are `400`.

| Endpoint | Request | Response |
|---|---|---|
| `GET /flows` | header `Node-RED-API-Version: v1` (default) or `v2` | v1: the `flows.json` array; v2: `{flows, rev}`, `rev` a hash of the flows |
| `POST /flows` | v1: a `flows.json` array; v2: `{flows, rev}` (an array is taken too). Header `Node-RED-Deployment-Type`: `full` (default) deploys every flow, `flows` only the flows that changed or do not run, `nodes` only the changed nodes of those (Go-RED's *modified nodes* deploy), `reload` restarts the running flows and ignores the body | v1 `204`, v2 `200 {rev}`. The body replaces the whole configuration: flows and subflows it does not hold are deleted. A `rev` other than the current one is `409 {code: "version_mismatch"}`. A flow that fails to deploy is saved anyway and answered with `400 {code: "deploy_failed"}` |
| `GET /flow/{id}` | – | `{id, label, disabled, info, nodes, configs, subflows}`: the tab's nodes, its config nodes and the subflows it places; `global` gives `{id: "global", configs, subflows}` with the shared config nodes and all subflows. A browser navigation (`Accept` with `text/html` and without `application/json`) gets the editor, whose route `/flow/{id}` this is too |
| `POST /flow` | `{label, disabled?, info?, nodes, configs?, subflows?}` | `200 {id}`: a new flow (16 hex digits; an `id` in the body is ignored, as in Node-RED), deployed unless disabled |
| `PUT /flow/{id}` | as `POST /flow` | `200 {id}`: the flow is replaced and redeployed (stopped if disabled); `404` for an unknown flow |
| `DELETE /flow/{id}` | – | `204` |
| `GET /nodes`, `GET /nodes/{module}`, `GET /nodes/{module}/{set}` | – | Node-RED's node sets, one per node type, in the module `go-red` (`{id: "go-red/inject", name, types: ["inject"], enabled: true, module, version, local: false, user: false}`), always as JSON |
| `POST /nodes`, `PUT`/`DELETE /nodes/{module}…` | – | `400 {code: "not_supported"}`: the nodes are built in |
| `GET /settings` | – | `{httpNodeRoot: "/", version, context: {default, stores}, flowEncryptionType: "user", user?: {username, permissions}}` |
| `GET /context/global`, `GET /context/flow/{id}`, `GET /context/node/{id}` | `?store=` (optional) | every key of every store (or of `store`): `{<store>: {<key>: {msg, format}}}`; a `default` that only names another store is left out |
| `GET /context/global/{key}`, `GET /context/flow/{id}/{key}`, `GET /context/node/{id}/{key}` | `?store=` (default: the default store) | `{msg, format}`, plus `store` when it is not the default; a missing key is `{msg: "(undefined)", format: "undefined"}` |
| `DELETE /context/global/{key}`, `DELETE /context/flow/{id}/{key}`, `DELETE /context/node/{id}/{key}` | `?store=` | `204`; the key is gone for the running nodes too |

Context values are shown as Node-RED's debug sidebar shows them: `msg` is
always a string, `format` its type: `string[<length>]` (cut at 1000
characters with `...`), `number`, `boolean`, `null`, `array[<length>]` and
`Object` (as JSON, buffers as in [Binary data](#binary-data)), `buffer[<length>]` (hex). `{id}` of a flow is its ID
(old-style IDs as above), of a node the ID of a node on a flow's top level;
an unknown flow or node is `404`, an unknown store `400`. Only top-level
keys are read or deleted (`a.b` is the key `a.b`).

Writes through this API reach open editors like any other change. The
flow's own settings (environment, concurrency) are Go-RED's and are kept
when a flow is replaced. Not supported: Node-RED's editor HTML at `GET
/nodes` (`Accept: text/html`), installing modules, `PUT /flow/global`, and
a different `httpAdminRoot` (the API is always at the root).

## WebSocket

Every frame is one JSON document:

```json
{ "type": "debug:message", "data": { "...": "..." }, "timestamp": "2026-09-19T10:00:00Z", "requestId": "optional" }
```

`type` is one of the constants in `cmd/go-red/websocket/hub.go`; `data` is
the payload named below. Unknown types are answered with an `error`
message, never silently dropped.

### Client to server

| `type` | `data` | Answer |
|---|---|---|
| `subscribe` | `SubscribeRequest {flowId}` | `flow:snapshot` to this client, then the flow's runtime events until `unsubscribe`. Subscribing again is harmless and sends a fresh snapshot. Unknown flow: `error`. |
| `unsubscribe` | `SubscribeRequest {flowId}` | none |
| `flow:list` | – | `flow:list` |
| `flow:get` | `{flowId}` | `flow:get` with a `Flow`, or `error` |
| `state:sync` | – | `state:sync {flows: Flow[], subflows: Subflow[], nodeTypes: NodeMetadata[]}` |
| `subflow:list` | – | `subflow:list {subflows: Subflow[]}` |
| `message:send` | `{flowId, nodeId, payload}` | hands `payload` (a message object) to the input of the node of a running flow, like a wire would; an inject node answers by sending its message. Needs the right to deploy the flow, otherwise the answer is `error` with `permission denied`. Answers `message:send {status: "sent", flowId, nodeId}` or `error` |
| `ping` | – | `pong {message: "pong"}` |

The editor subscribes to the flow it has open, unsubscribes from the previous
one when the user switches, and subscribes again after every reconnect: the
snapshot is the catch-up mechanism, so nothing is queued for a client that
was away.

### Server to every client

| `type` | `data` | When |
|---|---|---|
| `flow:status` | `FlowStatusEvent {flowId, status, updatedAt?, deployedAt?, revision?, error?}` | after every REST mutation of the flow and every runtime change: deploy, undeploy, a deploy that failed (`status: "error"` with the reason in `error`), a flow that failed to restore at start-up |
| `flow:list` | `{flows: FlowSummary[]}` | together with every `flow:status`, after create, import and delete |
| `flow:delete` | `{flowId}` | after `DELETE /api/flows/{id}` |
| `subflow:list` | `{subflows: Subflow[]}` | after every create, update and delete of a subflow, followed by `flow:list` |
| `standby` | `Standby` | when the flows of this server start or stop for its standby group, or another server becomes active |

### Server to subscribed clients

| `type` | `data` | When |
|---|---|---|
| `flow:snapshot` | `FlowSnapshot {flowId, status, nodeStatus, metrics, debug, failed}` | answer to `subscribe`: the latest `NodeStatus` per node, the counters per node, the debug history the server still has and the number of failed messages |
| `node:status` | `NodeStatusEvent {flowId, nodeId, status: NodeStatus}` | whenever a node reports its status (see below) |
| `debug:message` | `DebugMessage {id, flowId, nodeId, nodeName?, nodeType?, level, topic?, payload, timestamp}` | every message a Debug node receives (`level: "debug"`) and every node execution error (`level: "error"`, `payload` is the error text). The server keeps the last 200 entries per flow and sends them in the snapshot; the browser keeps 500. |
| `flow:metrics` | `FlowMetricsEvent {flowId, nodes: {nodeId: {messages, errors, dropped}}, timestamp}` | once per second while the flow runs, whenever a counter changed. Counters start at zero on every deploy. |
| `flow:failed` | `FlowFailedEvent {flowId, total}` | when the [failed messages](#failed-messages) of the flow changed, twice a second at most; also when the number is the same as before |

When `flow:status` says a flow is no longer `running`, the client drops the
flow's node status and counters; the debug history stays until the user
clears it or the flow is deleted. Undeploy therefore sends no per-node
"status cleared" events.

### Server to one client

| `type` | `data` | When |
|---|---|---|
| `error` | `{error, message, ...context}` | `error` is a short stable code (`invalid payload`, `unknown message type`, `flow not found`, `failed to inject message`), `message` is readable, the context names what failed (`type`, `flowId`, `nodeId`) |
| `pong`, `flow:get`, `flow:list`, `subflow:list`, `state:sync`, `message:send`, `flow:snapshot` | see above | answers to the client's own requests |

`info` is reserved and not sent today.

## Node status

`NodeStatus {fill?, shape?, text?, timestamp?}` follows Node-RED: `fill` is
`red`, `green`, `yellow`, `blue` or `grey`; `shape` is `dot` or `ring`; an
empty status hides the indicator. Nodes set all three themselves through
`NodeRuntime.Status(registry.Status{Fill, Shape, Text})`; the engine passes
them through unchanged. A Status node in the same flow emits
`msg.status = {fill, shape, text, source: {id, type}}` as Node-RED does. Reporting nodes today: `mqtt in`
(`connecting`, then `connected <topic>`; red when the broker refuses the subscription or a
connection will not come about, because of TLS, the login or `flows.network`), `http in` (`listening <METHOD>
<path> on <addr>, <method of the profile>`; red when the endpoint is closed,
taken or cannot listen), `websocket-listener` and `websocket in` (how many are connected), `tcp in` (`listening <addr>`, `listening (TLS) <addr>`; as a client `connected to <addr>`, red when there is no connection), `trigger` (`waiting`, `repeating`),
`tls-config` (until when its certificates are valid: yellow for the last 30 days, red
once they have ended or cannot be read).

## Endpoints of flows

`http in` and `websocket-listener` take `listener` (ID of an `http-listener`
node; empty: `GORED_HTTP_NODE_PORT`), `auth` (ID of an `http-auth` node) and
`roles`. A request passes these checks in this order, and the first that
fails answers it; the flow never sees it:

| Check | Answer | `reason` in `/metrics` |
|---|---|---|
| no endpoint has this method and path | `404` | – |
| the endpoint has no profile and `httpNodes.allowAnonymous` does not cover it | `403` | `closed` |
| a page of another website sends it, and the listener does not name that site (see below) | `403` | `origin` |
| caller's address is in the profile's list | `403` | `address` |
| credentials; too many wrong passwords, or, with a rate limit, wrong credentials; the login service cannot be reached | `401`, `429`, `503` | `credentials`, `rate`, `unavailable` |
| `roles`, and `subjectParam`: the path parameter that must hold the caller's name | `403` | `role` |
| the profile's requests per second, per caller | `429` | `rate` |
| size and time of the body; a WebSocket message over the limit ends the connection (`1009`) | `413`, `408` | `body` |
| content type, form or JSON, `schema` | `415`, `400`, `422` | `body` |

Pages of other websites are recognized by `Origin` and `Sec-Fetch-Site`; other
clients send neither. They are refused for WebSockets and for every method but
`GET`, `HEAD` and `OPTIONS`. These are refused only if the profile uses
passwords or client certificates, which browsers add by themselves, and the
request is not a link somebody followed.

`422` lists the problems: `{"error", "problems": [{"path", "message"}]}`.
Every other refusal gives no reason away; the server's log has it.

The flow gets `msg.auth = {method, subject, scopes, claims?}` when the profile
asked who is calling, `msg.req.ip`, and with `upload` the files as
`msg.req.files` (`{fieldname, originalname, mimetype, size, buffer}`).
`msg.req.cookies` has the cookies by name.
`Authorization`, `Proxy-Authorization` and the profile's key header are taken
out of `msg.req.headers`.

### Answers

`http response` answers with what `send` says:

| `send` | Answer |
|---|---|
| `payload` (default) | `msg.payload`: text as `text/plain`, a buffer as it is, everything else as JSON |
| `file` | the file named by `file` (a typed value, `msg.filename` by default), with ranges and `If-Modified-Since` when the status is 200. With `folder`, the name is a path below it: `..`, hidden names and `\` are answered with 404, a path that ends with `/` is its `index.html` |
| `stream` | the payload of each message that carries the request, in the order they arrive; objects as one line of JSON each. The last one has `msg.complete`, or is the last of `msg.parts.count` |
| `events` | server-sent events. A message with a request connects its client, and is an event itself only with `sendFirst`; a later one with the same request goes to that client alone; one without a request goes to all clients. `msg.event` is the name, `msg.eventId` the ID |

- A file that does not exist is answered with 404 and no error (`msg.statusCode`
  is then 404 in the message that goes on); one that `flows.files` does not
  release with 500 and an error.
- The status is `statusCode`, else `msg.statusCode`, else 200; anything but 200 to
  599 is an error. `headers` win over `msg.headers`, these over what the node sets
  itself. A list is a header that comes several times. `Content-Length`,
  `Connection`, `Transfer-Encoding` and the like are left out: the server sets them.
- `protection` is `standard` (`X-Content-Type-Options: nosniff`), `data` (also
  `Cache-Control: no-store`, `Referrer-Policy: no-referrer` and a
  `Content-Security-Policy` under which nothing runs), `page` (not in frames of
  other sites, `Referrer-Policy: same-origin`) or `off`.
- `cookies` is a list of `{name, value, days, scripts}`, `msg.cookies` maps names to
  a value, `null` (delete) or `{value, maxAge, expires, path, domain, httpOnly,
  secure, sameSite}` with `maxAge` in ms, as in Node-RED. Without other settings a
  cookie is `HttpOnly`, `SameSite=Lax`, and `Secure` if the request came over TLS.
- `saveAs` offers the answer as a download with that name.
- The response timeout of `http in` is for the beginning of the answer and for each
  pause in a `stream`. A stream that is too late, or whose flow stops, is broken
  off, so that the client does not take it for complete. Event streams have no
  such limit; they carry a comment every 20 s, and the credentials of the client
  are checked every minute and when they expire, as for WebSockets.
- A client gets 30 s for every 64 KB. With `events`, one that is more than 1 MiB
  behind is disconnected.

### OpenAPI

An `openapi` node puts an OpenAPI 3.1 document in `msg.payload` that describes the
`http in` nodes running on its `listener` (empty: the default port), with `thisFlow`
only those of its flow, with `prefix` only those at or below that path. Closed and
`hidden` endpoints and WebSockets are left out. `summary`, `details`, `schema` and
`answerSchema` of `http in` describe the operation; the access profile gives
`securitySchemes` and `security` (with `roles`), never a secret. `:id` is written as
`{id}`, a `*` at the end as `{path}`. `title`, `version`, `description` and `server` fill
`info` and `servers`.

Importing a document makes a flow with `http in`, `change` and `http response` for each
operation (at most 500). The path of the first server goes in front. JSON bodies are
checked with a schema of their own, made from the document: `nullable` and boolean
`exclusiveMinimum` of 3.0 are converted, `readOnly` properties are not required, and a
`pattern` that Go cannot read is dropped with a warning. The endpoint answers with the
example of the first `2XX` response, or else with 501. Parameters outside of the path
are listed in `details` but not checked. Credentials are not set up: a warning counts
the endpoints that need an access profile. Swagger 2.0, references to other files,
`TRACE` and parameters that are only a part of a path segment are not possible.

### WebSocket endpoints

`websocket in` on a `websocket-listener` sends `payload`, `isText`, `auth`
(as above), `req: {url, query, params, ip}` and
`_session: {type: "websocket", id, server}`. With `output: "connections"` it
sends no messages but `payload: "connected"` or `"disconnected"`, `clients`
(how many are connected) and `reason` (`closed by the client`,
`connection lost`, `no answer`, `too slow or gone`, `message too large`,
`access has ended`); clients that are there when the flow starts are reported
as connected.

`websocket out` sends to whom `to` says:

| `to` | Recipients |
|---|---|
| `auto` (default) | the client in `msg._session`; everyone if the message does not come from a client of this listener |
| `sender` | the client in `msg._session`, otherwise an error |
| `subject` | every connection of the caller named by `subject` (a typed value, `msg.auth.subject` by default) |
| `all` | everyone |

A recipient that is not connected is an error; a message never goes to
everyone instead. A client gets 10 s to accept a message, then its connection
ends; the others do not wait for it.

Open connections are looked at again every minute: the login service may have
taken back the key of a token (its keys are fetched once an hour). A
connection ends with close code `1008` when its token (a minute later) or
client certificate expires, and counts as a refusal in `/metrics`. Clients are
pinged every 25 s and dropped after 60 s without an answer. A message larger
than the listener's body limit ends the connection with `1009`, a stopped flow
with `1001`.

### Paths

Paths are literal, `:param` or end in `*` (`msg.req.params["0"]`); the most
specific endpoint answers. A `GET` endpoint also answers `HEAD`. A second
endpoint with the same method and path on the same port is an error at its
node, and the first keeps answering. Listeners of several flows share a port
if their TLS settings are the same.

## TLS of flows

`tls` holds the ID of a `tls-config` node in `http request`, `http-login`,
`http-listener`, `mqtt-broker`, `websocket-client`, `tcp in`, `tcp out` and
`tcp request`. For the TCP nodes and the listener, empty means not encrypted.

- `tls-config` takes its material by `certType` from `files`, `p12` (a PKCS#12
  file in `p12`, opened with `passphrase`; certificates beside the own one are
  sent as its chain and are the CAs to trust), `pem` or `env`. It is read for
  every connection, by ports every minute, so a renewed certificate needs no
  deploy.
- `mqtt-broker` encrypts when `useTLS` is on, also for `tcp://`, `mqtt://` and
  `ws://` addresses, or when the address says so (`mqtts://`, `wss://`, ...).
  With `tls` the node decides on the check of the certificate, not
  `insecureSkipVerify`.
- `mqtt out` publishes only over an open connection. It waits up to 10 seconds
  for one, counted from its loss, and then fails; a message that failed this
  way was not sent and is not sent later, unless the node has a buffer.
- With `cleanSession` off and a `clientId` the broker keeps the session: a stop
  ends no subscription, and a message is acknowledged only when a flow has it
  or is through with it (`confirm` of `mqtt in`: `taken`, `next`, `nodes` with
  `nodes` and `timeoutMs`). The connection starts when the nodes have
  subscribed, 5 seconds after the start at the latest. While it stays open, up
  to 500 messages per filter wait 30 seconds for a node that is deployed anew;
  then they are lost, counted at the broker node, and the subscription ends.
  Without a `clientId` the session is not kept, with an error at the node.
  After a crash or a lost connection a message can come twice.
- `birthTopic`, `closeTopic` and `willTopic` (each with `Payload`, `Qos`,
  `Retain`) are messages after connecting, before an orderly end, and the one
  the broker sends when the connection is lost.
- `protocolVersion` is `3.1.1` (default) or `5`. Only with 5 do messages have
  `contentType`, `responseTopic`, `correlationData` (buffer),
  `messageExpiryInterval` (seconds) and `userProperties` (texts; lists for
  names that occur more than once), and `sessionExpirySec` says how long the
  broker keeps the session (7 days). A broker that does not know MQTT 5 is an
  error at the nodes; there is no way back to 3.1.1 by itself.
- At most 10 messages with QoS 2 per `mqtt-broker` wait for the broker's
  confirmation; the others wait for their turn. Brokers limit how many are
  open (Mosquitto to 20) and stop answering beyond that.
- `tcp in` as a server takes `clientCerts` (`off`, `optional`, `required`) like
  `http-listener`: checked against the CA of the `tls-config`. TLS 1.2 or
  `httpNodes.minTLS` is the minimum. A client that has not finished the
  handshake after 10 seconds is dropped.
- `tcp out` waits up to half a second for the other end to refuse the
  certificate if it asked for one: with TLS 1.3 the refusal comes after the data.
- `tcp request` fails if the connection breaks off without the end TLS
  prescribes, because a part of the reply may be missing.

## TCP connections and telegrams

TCP is a stream: it does not say where one message ends. `tcp in` (`split`)
and `tcp request` (`until`) cut it:

| Value | A message is |
|---|---|
| `none` (`tcp in`, default) | what arrives together |
| `line` | a line; the break (`\n` or `\r\n`) is removed unless `keepDelimiter` |
| `delimiter` | what comes before `delimiter`, in which `\n`, `\r`, `\t`, `\0`, `\\` and `\xNN` stand for one byte |
| `length` | `length` bytes |
| `whole` (`tcp in`), `close` (`tcp request`, default) | everything until the other side ends the connection |
| `time` (`tcp request`) | what comes within `waitMs` after the first byte |

A telegram has at most 10 MiB; a longer one is an error and ends the
connection. At the end of a connection `tcp in` sends what came after the last
line break or delimiter; fewer bytes than `length` are an error, and for
`tcp request` so is every reply that is not complete.

- Messages of `tcp in` have `msg._session` (`{type: "tcp", id}`) and `msg.ip`.
  `tcp out` with `mode: "reply"` writes to that connection, from any flow the
  message gets to; without `_session`, or once the connection is closed, it is
  an error. `mode: "all"` writes to all connections of the `tcp in` nodes of
  its flow, also those that they opened, and is no error if there is none.
  `closeAfter` closes them afterwards.
- A client that ends its side after the request keeps its connection for 10
  seconds, counted anew with each reply, if the flow has a `tcp out` that
  answers.
- `tcp in` as a client connects again 5 seconds after its connection ended
  or failed. The same error is reported once, not with every attempt.
- `tcp out` to a host and `tcp request` open a connection for every message,
  or with `keepOpen` one that the messages share, `tcp request` one after the
  other. The next message opens it again if it is closed. After an error or a
  timeout the connection is closed, so that a late reply is not taken for
  that of the next request.
- `msg.reset: true` at `tcp out` sends nothing and closes the connection.
- That `tcp out` succeeded means that the system took the bytes, not that the
  receiver handled them.

## Requests of flows

`http request` logs in with what it holds itself (`authType` `basic`, `digest`,
`bearer` with `user` and `password`) or, with `authType: "profile"`, with the
`http-login` node whose ID is in `login`: API key (header or query), OAuth 2.0
client credentials, Basic, Digest or a fixed token. A token is asked for once
and used by all nodes until shortly before it ends; after a `401` one new token
is tried. A redirect to another name, port or protocol (other than from `http`
to `https`) never gets the login, and `hosts` of the profile limits it further.

With `client`, the ID of an `http-client` node, `url` is a path below its `url`,
and its `login`, `tls` and `proxy` count instead of those of the node; its
`headers` are sent too, those of the node win. An address that leads out of the
base address is an error of the message. All nodes with the same client share its
connections and send at most `parallel` requests at a time (10; 0: any number).
After `failures` failed requests in a row (5; 0: off), requests fail without being
sent for `pauseMs` (30 s); then a single one tries, and its answer ends the pause or
begins a new one. Failed is what got no answer in time or 502, 503 or 504; each try
of `retries` counts. A request that was not sent is not repeated by `retries`, but
by the buffer. With `csrf` (for SAP servers) requests other than GET and HEAD carry
a token and its cookies, fetched with `X-CSRF-Token: Fetch` from `csrfPath` (a path
below `url`; empty: `url` itself) and used by all nodes until the server refuses it
with `403` and `X-CSRF-Token: Required`; then the request is sent once more with a
new one.

A `msg.payload` that is an object or array is sent as JSON with `Content-Type:
application/json`, unless a header of the node or its client says otherwise. Text
and buffers get no `Content-Type`.

`retries` (0 to 10) repeats a request that did not get through or was answered
with 408, 429, 502, 503 or 504. `retryDelayMs` is the first wait; it doubles up
to a minute, and `Retry-After` can make it longer, but not above that. POST and
PATCH are repeated only if they never left or got a 429, unless `retryAll`.
`timeoutMs` is for each try. After the last one the flow gets the answer, or
the error if there was none. With `senderr` an answer other than 2xx is an
error, too, as in Node-RED.

`paging` fetches further pages: `link` (header `Link`, `rel="next"`), `url`
(address at `pageNext` in the answer; also a property of exactly this name, such as
`@odata.nextLink`), `token` (value at `pageNext`, sent as the
query parameter `pageParameter`) or `number` (`pageParameter` counts from
`pageStart` until a page is empty). `pageItems` is where the list is.

| `pageOutput` | Messages |
|---|---|
| `all` | one: `payload` is the list of all pages, `pages` their number; at most 64 MiB |
| `each` | one per page with `parts`; `parts.count` is only in the last one, since it is not known before |

`statusCode` and `headers` are those of the last page, or of the message's own.
A first answer that is an error goes on as without paging. If a later page
fails, is on another server or there are more than `maxPages` (100), the
message ends as an error; with `each`, the pages before it are out already.

## Binary data

Bytes that are not text are a buffer in a message (`[]byte` in Go, `Buffer` in
a function node), never a string: a string is always valid UTF-8. What a node
makes of the bytes it receives:

| Node | Property | Values |
|---|---|---|
| `mqtt in` | `datatype` | `auto` (default): text, or a buffer if it is not UTF-8; `auto-detect`: the same, with JSON parsed; `utf8`: always text, other bytes become U+FFFD; `buffer`; `json`: parsed, anything else is an error for `catch` and is acknowledged; `base64` |
| `http request` | `ret` | `auto` (default): JSON parsed if the server calls it that, else text, else a buffer; `txt`; `bin`; `obj`: parsed JSON, or as `auto` with a warning. A `charset` the server names is decoded. With paging always `auto` |
| `http in` | `skipBodyParsing` | `false` (default): as `auto` above; `true`: a buffer with the body as it came |
| `websocket in` | – | text frame: text; binary frame: a buffer |
| `tcp in`, `tcp request`, `udp in` | `datatype` | `buffer` (default), `utf8` |
| `file in` | `format` | empty: a buffer; `utf8`; `lines`: text; `stream`: buffers |
| `exec` | – | output as `auto` |

Nodes that send take a string or a buffer and send its bytes; `websocket out`
sends a buffer as a binary frame. `json`, `yaml`, `csv`, `xml` and `html` parse
a buffer as text. `split` cuts a buffer at its separator and `join` puts it
together again (`msg.parts.type` `buffer`).

JSON has no such type. Where the API shows a value (debug entries, objects and
arrays in the context, failed messages) a buffer in it is
`{type: "Buffer", length, base64}`. In debug entries and the context, `base64`
holds the first 1024 or 1000 bytes at most, `length` is the real size.

### Telegrams: `buffer parser` and `buffer builder`

`buffer parser` makes an object with named values of a buffer, `buffer builder`
the reverse. Both have the same description of the bytes:

| Property | Default | Meaning |
|---|---|---|
| `property` | `msg.payload` | where the buffer (parser) or the values (builder) are, and where the result goes |
| `order` | `ABCD` | byte order of numbers, unless the field has its own: `ABCD` big endian, `DCBA` little endian, `CDAB` pairs swapped, `BADC` bytes in pairs swapped |
| `fields[]` | – | in the order of the bytes |
| `checksum` | `none` | after all fields: `crc16-modbus`, `crc16-ccitt`, `crc16-xmodem`, `crc32`, `crc8`, `sum8`, `lrc`, `xor8` |
| `checksumOrder` | as usual | `high` or `low` byte first; usual is `low` for `crc16-modbus` and `high` for the others |
| `checksumFrom` | 0 | first byte that counts |

| Property of a field | Meaning |
|---|---|
| `name` | unique; not needed for `fixed` and `unused` |
| `type` | `uint8` to `uint64`, `int8` to `int64` (also 24 bits), `float32`, `float64`, `bits`, `bcd`, `string`, `hex`, `buffer`, `fixed`, `unused` |
| `at` | first byte from 0; empty: after the field before |
| `length` | bytes, or the name of a number before it that holds them; empty: 1 for `bits` and `bcd`, else up to the end |
| `bit`, `count` | the lowest bit (0) and how many; one is a boolean. Fields of bits next to each other share their bytes until a bit is taken twice |
| `scale`, `offset` | value = number in the bytes × `scale` + `offset` |
| `order` | byte order of this field |
| `value` | the bytes of a `fixed`, hexadecimal |

- Parser: `output` is `object` (default) or `each` (a message per value, name in
  `msg.topic`, value in `msg.payload`). `records` `many` reads the fields again
  and again up to the end and gives an array; positions count from the start of
  each repetition. `exact` makes bytes after the last field an error. NaN and
  infinity become `null`; whole numbers beyond 2^53 keep all digits if there is
  no factor. A string is taken as its bytes.
- Builder: an array of objects gives the fields once for each. Values that are
  missing or do not fit are an error. A field that holds the length of another
  is worked out.
- Neither finds out where a telegram begins and ends in a stream.

## Debug node

Configuration `output`: `payload` (default) sends `msg.payload` when the
message has one, otherwise the whole message; `full` always sends the whole
message. `console: true` additionally prints the entry to the server's
stderr. `topic` is copied from `msg.topic`. Buffers in the payload are shown as
above, numbers JSON does not have as text (`"NaN"`, `"+Inf"`).

## Node schemas (the editor contract)

`GET /api/nodes` describes every node type with a `NodeMetadata`; its
`configSchema` tells the edit tray how to render and validate the node's
`config`. The value rules are `type`, `default`, `enum`, `min`, `max`,
`pattern` and the schema's `required` list. The remaining fields are editor
hints ("schema v2"); a property without `widget` is rendered by type (enum
→ select, boolean → checkbox, number → number, object/array → JSON editor,
string → text), so older schemas keep working.

| Property field | Meaning |
|---|---|
| `label`, `description`, `placeholder` | caption, help text under the field, input placeholder |
| `group`, `order` | section heading and sort position |
| `widget` | `text`, `textarea`, `number`, `boolean`, `select`, `typedInput`, `code`, `list`, `keyValue`, `credential`, `duration`, `json`, `stringList`, `nodeSelect`, `time` (`HH:MM`), `weekdays` (checkboxes, stored as a cron list), `dashboard` (ID of a dashboard, empty for all), `point` (path of a data point, suggests the existing ones) |
| `options` | labelled choices for `select` (`enum` is the unlabelled form) |
| `language` | syntax of a `code` field: `javascript`, `json`, `mustache`, `text` |
| `unit` | unit a `duration` value is stored in: `ms`, `s` or `min` (the widget converts) |
| `typedInput` | `{types, default?}`; types are `msg`, `flow`, `global` (stored as `{type, path}`) and `str`, `num`, `bool`, `json`, `bin`, `re`, `date`, `jsonata`, `env` (stored as `{type, value}`); the type `""` offers "nothing"; see *Typed values* below |
| `items` | schema of one element of a `list` array |
| `nodeTypes`, `multiple` | `nodeSelect` offers nodes of these types from the same flow; with `multiple` the value is an array of IDs |
| `crossFlow` | `nodeSelect` also offers the `link in` nodes of other flows (`GET /api/links`), stored as `flowId:nodeId` |
| `visibleWhen` | `{property, values}`: shown only while the other property is shown and its value, as a string, is one of `values` |
| `explore` | `{kind, via?, id?}`: the editor offers to fill the property in with what a config node finds, see *Finding values* |

### Finding values

Some config nodes can look at the other side while somebody edits, so that
nobody has to copy names from a manual (`registry.Explorer`; at present
`opcua-endpoint`). A property with `explore` gets a button for it. `via` is the
property that names the config node, or missing if it is the node itself.

`POST /api/flows/{id}/nodes/{node}/explore` asks it. `{id}` may also be the
shared config nodes. `config` are the settings as the form has them, saved or
not, with secrets as placeholders; without it the draft counts. Nothing is
saved and no running flow is touched: the server makes the config node once
more, only for these questions, and closes it a minute after the last one.
There are up to 8 of them. A question takes 30 s at most.

| `kind` | Answer |
|---|---|
| `items` | `items[] {id, name, kind, type?, writable?}` directly below `parent` (missing: the top); `more` if there are others that are left out. The property's `explore.kind` is the `kind` that fits it. A text gets the `id`, a `stringList` several, a `list` an entry for each with `name` and the ID in the property `explore.id` |
| `peer` | who the other side is: `offers[]` (ways to connect, in words), `peer` and `own`, the certificates of both `{subject, issuer, notBefore, notAfter, sha256, sha1}`, `own` with `pem`. A `stringList` with `explore.kind` `peer` gets the `sha256` that somebody accepts |

It needs the right to change flows, keeps to `flows.network`, and each new
connection is in the audit log (`flow.explore`).

### Typed values

A typed value is `{type, value}` (a location is `{type, path}`; a value of
type `msg`, `flow` or `global` may have `path` instead of `value`). What
each type resolves to when the node runs:

| Type | `value` | Result |
|---|---|---|
| `str` | text | the text |
| `num` | a number | float |
| `bool` | `true` / `false` | boolean |
| `json` | JSON text | the decoded value |
| `bin` | a JSON array of byte values or a JSON string | bytes |
| `re` | a regular expression (Go RE2 syntax) | a compiled expression |
| `date` | `""`, `iso` or `object` | the current time as milliseconds since 1970, an ISO 8601 string (UTC), or a date |
| `jsonata` | a JSONata expression | the expression's result against the message, with `$flowContext(key[, store])`, `$globalContext(key[, store])`, `$env(name)` and `$clone(value)` bound |
| `env` | a variable name | the variable (flow, group, subflow environment, then the process environment as far as it is released) |
| `msg` | a property expression | the message property |
| `flow`, `global` | a context key, optionally `#:(store)::key` | the context value |

Property expressions follow Node-RED: dots separate keys, brackets hold an
array index or a quoted key (`payload.items[0]["a b"]`). Writing creates
missing objects and arrays on the way; a nested context key
(`list[1]`) replaces the stored value with a changed copy. JSONata runs
the reference implementation (`internal/jsonata`); a syntax error, an
unparsable literal or a malformed property expression fails the deploy.

`icon` is the kebab-case name of a Lucide icon (`"timer"`); the editor
renders it from its own curated set and shows the category icon for
unknown names. Inline `<svg>` markup is accepted for third-party nodes and
sanitized.

Metadata-level fields: `outputsFrom {property, label?, min?}` makes the
number of output ports follow a config property: one port per element of
an array (one per Switch rule, at least `min`) or as many as a number says
(the Function node's `outputs`; `min` while it is missing). Port IDs are
the indexes `"0"`, `"1"`, …; `label` is a template such as
`{{operator}} {{value.value}}` in which a select property renders its
option label (a number property's ports are labelled 1, 2, …), `color` overrides the category color on the canvas, `help`
is the node's documentation in Markdown and `defaultName` the canvas label
of an unnamed node. `blocked: true` marks a type this server does not run
(setting `flows.denyNodes`): the editor offers no new ones, and nodes in a
flow are placeholders with the status `blocked on the server` that drop their
messages, like nodes of an unknown type. The Node-RED admin API lists the
type with `enabled: false`.

The editor validates on every keystroke and only enables *Done* while the
config passes; the server keeps its own checks in each node's `SetConfig`
and, for the shared rules, `registry.Schema.Validate`. A schema is checked
for well-formedness by `registry.NodeMetadata.Check` in the node tests.

## Shared config nodes

A config node (category `config`: a broker, a listener, an access profile)
belongs to one flow, or to all of them. The shared ones are the nodes of a
flow with the reserved ID `_shared`, which always exists and always runs.
They are read, saved, merged, deployed, compared and versioned with the
endpoints of a flow (`/api/flows/_shared…`), secrets are masked the same way,
and events about them carry this `flowId`. It is in no list of flows, cannot
be deleted or undeployed, and takes only config nodes, without connections
and groups (`422`).

A reference is the node's ID, as within a flow. A node looks in its subflow,
in its flow and then among the shared ones, so a flow's own node of the same
ID wins. Every flow that refers to a shared node uses the same instance: one
connection to the broker, one port. A shared node does not see the environment
variables of a flow, only those of the server.

Editing one changes nothing that runs. It takes effect with a deploy of
`_shared`, or with the deploy of any flow that refers to it, directly or
through another config node; `POST /api/deploy` takes `_shared` first. In
every running flow the nodes that use a changed one restart with it, as they
were deployed: drafts of those flows stay drafts. If a node cannot be created,
nothing changes (`422`). When the server starts, a shared node that cannot be
created is left out and reported in the debug log of `_shared`.

In `GET /api/config-nodes` they have `container.kind` `shared`. `usedBy` then
lists nodes of all flows, `usedIn` how many there are in which flow or
subflow, and `changed` says that the draft does not run yet.

Moving a config node (`POST`/`DELETE …/nodes/{node}/shared`) keeps its ID and
its secrets. Config nodes of the flow that it refers to become shared with it.
Both drafts change; the next deploy of the flow takes both over.

## Parameters of a server

A parameter is a named value that belongs to the server and not to a flow: the
address of the machine next to it, a limit, a password. The same flow then runs on
every server. They are kept in `<dataDir>/parameters.json` (mode 0600), the values
of secrets in `credentials.json`; neither versions of the project nor exports of flows have them.

| Endpoint | Body | Response |
|---|---|---|
| `GET /api/parameters` | – | `ParametersResponse {revision, parameters, uses, missing, outdated}` |
| `PUT /api/parameters` | `ParametersRequest {revision, parameters}` | `ParametersResponse`. Replaces all of them; `409` if `revision` is not the current one, `422` for an invalid one |
| `POST /api/parameters/apply` | – | `DeployAllResponse` with the mode `parameters`: restarts what is in `outdated`. Rate limited |

A `Parameter` has a `name` (letters, digits and `_`, not starting with a digit, nor with `GR_` or
`NR_`), a `kind` (`text`, `number`, `boolean`, `secret`), a `value` and a
`description`. A secret reads as `"__PWRD__"`; sent back under the same name it keeps its
value. It may itself be a reference to a file, `${secret:<name>}`.
`uses` says which flows and subflows refer to a parameter, `missing` lists names that are
referred to and set nowhere. A name put together by code is not found.

**Using one.** `${NAME}` as the whole value of a property stands for the variable of that name
(the order is that of `env`, see above), so also for a variable of a group, subflow or flow. The value is
converted to the type of the property and checked like one that was typed in.
It is put in when the node starts; the draft, exports and versions keep `${NAME}`. The deploy
fails, and says why, if the name is unknown or the value does not fit. Text around
it (`http://${HOST}/`) is not replaced. Not possible are references to nodes, code,
the number of outputs, and the buffer of an output node. A property that was
literally `${NAME}` before is a reference now.

A `secret` only goes into credential properties. Anywhere else, `env` values and `env.get`
included, it is refused or reads as unset.

**Changing one** touches nothing that runs. A flow keeps the values it started
with, all its nodes the same ones, and is `outdated` until it starts again: with `apply`, which runs it as it
was deployed, without edits made since, or with the next deploy (one with `mode=nodes` then
restarts every node). A flow that cannot start with the new values keeps running with
the old ones. A rollback and a restart of the server use the values of now.

## Stored messages: `queue`

A `queue` node writes every message to `<dataDir>/queues.db` (SQLite, mode
0600, not encrypted) and is through with it when the disk has it. It sends the
oldest one on output `output` and deletes it once it is confirmed.

| Property | Default | Meaning |
|---|---|---|
| `confirm` | `next` | `next`: every node wired to the output has completed the message without an error. `nodes`: one of `nodes` has; they find the entry by `msg._queue`, which the nodes in between must keep |
| `parallel` | 1 | messages under way at a time (up to 100); only 1 keeps the order |
| `timeoutMs` | 60000 | without a confirmation until then the attempt has failed |
| `retryMs` | 1000 | pause after a failure, for the whole queue; doubles up to a minute. After a failure one message goes alone until one succeeds |
| `attempts` | 0 | failures until a message is given up, 0: never |
| `maxMessages`, `maxMB` | 100000, 100 | size of the queue |
| `full` | `reject` | `reject`: the node fails for new messages. `oldest`: gives up the oldest |
| `maxAgeMs` | 0 | age at which a message is given up, 0: never |

Sent messages have `msg.queue` with `at` (ms since the epoch) and `attempts`.
Given up messages go to output `refused`, with `reason` (`attempts`, `age`,
`full`, `damaged`) and `error` in `msg.queue`; without a wire there they count
as lost. `msg.reset = true` empties the queue.

- Delivery is *at least once*. Deletions are written within a second, so after a
  crash the messages confirmed last are sent again. A message is safe from the
  moment the node has completed it; before that it waits in memory like in any
  node.
- Stored are values JSON knows, buffers, times and integers of 64 bits. Any
  other property, such as the open request of `http in`, is left out with a
  warning. Other numbers come back as floating-point numbers.
- A queue belongs to its flow and node ID. After a deploy without the node its
  messages stay for seven days. Undeploying a flow keeps them.
- A damaged file is moved to `quarantine/`, and the queues start empty.

### Buffer of an output node

`mqtt out`, `remote link out`, `http request`, `sql query`, `sql insert`, `influxdb write`, `sftp` and `s3` (writing) and `notify` (to a channel) can keep their messages
the same way, without a `queue` node, in the same file:

| Property | Default | Meaning |
|---|---|---|
| `buffer` | `false` | store every message first, and delete it when the node has completed it. `mqtt out` and `remote link out` need QoS 1 or 2 for it |
| `bufferParallel` | 1 | `http request` only: messages under way at a time (up to 100); only 1 keeps the order |
| `bufferAttempts` | 0 | failures until a message is given up, 0: never |
| `bufferMaxAgeMs` | 0 | age at which a message is given up, 0: never |
| `bufferMessages`, `bufferMB` | 100000, 100 | size of the buffer |
| `bufferFull` | `reject` | as `full` of `queue` |

- The buffer is part of its node: status, metrics, errors and failed messages
  have the ID of the node. `complete` nodes hear of a message when it was sent.
  A `queue`, `retry` or `mqtt in` that waits for this node is through with a
  message as soon as the buffer has stored it.
- After a failure the message is repeated with a growing pause and those behind
  it wait, so none overtakes it. Each failed attempt reaches `catch` nodes.
- A message at fault itself is given up at once: no topic or one with a
  wildcard, a value the node cannot send, an address from the message that is
  none, with `senderr` an HTTP status that no repetition changes (4xx except 401,
  403, 407, 408, 421, 423, 425 and 429), a row the database will not take (a
  duplicate key, a missing or unfit value), with MQTT 5 a message the broker
  finds malformed or too large. A mistake in the settings of the node is not the
  message's fault: the messages wait until it is repaired.
- MQTT 3.1.1 has no refusals. A broker that ends the connection because of a
  message gets it again and again; `bufferAttempts` limits that.
- `http request` without `senderr` hands answers such as 404 on as before. With
  the buffer, 401, 403, 407, 408, 421, 423, 425, 429 and 5xx are failures, too.
- What is given up counts as failed at the node, for `catch` and the failed
  messages of the flow.
- Without `buffer`, or without the node, what is left stays for seven days.

## Failed messages

With `Flow.config.keepFailed` the server stores the messages on which nodes of
the flow fail, as they arrived there, in `<dataDir>/queues.db` (readable, not
encrypted, like those of a `queue`). They stay until somebody sends them again
or deletes them: also when the flow is changed, stopped or no longer keeps
new ones. After the flow is deleted they are there for seven more days, in
case it comes back.

- A failure is an error a node returned or reported together with a message.
  Messages that were lost (a full flow, waiting when it stopped) are not
  failures; they are only counted. What a node was working on when the flow
  stopped has failed, if the node gave up because of that.
- What a `queue`, a buffer or a `retry` node sends again is not stored, only what
  it gives up: by `queue` if its second output is not wired and a node failed on the
  last attempt, by `retry` as its own failure.
- Sent again, a message goes to the node that failed, whose current settings
  count. It is deleted when that node is through with it. If the node fails
  again, the message stays with the new error, and `resent` counts it.
- `leftOut` names properties that cannot be stored, such as the open request
  of `http in`. An answer to that request is not possible any more.
- In `msg` of a single message buffers are `{type: "Buffer", length, base64}`,
  and numbers JSON does not have are text (`"NaN"`, `"+Inf"`).
- A flow keeps about 1000 messages and 32 MB; beyond that the oldest are
  deleted. A message over 8 MB is not kept. Both are logged.

## Checking messages: `validate`

A `validate` node checks a value of every message (`property`, default
`msg.payload`) against the JSON schema in `schema` (draft 2020-12 unless it has
`$schema`; `$ref` only within itself; `format` is checked).

- What fits leaves on `output` as it came. With `parseText` a text or buffer is
  read as JSON first and replaced by its value.
- Everything else, also a message without the property, leaves on `invalid` as it
  came, with `msg.validation`: `error` (text) and `problems`, a list of up to ten
  `{path, message}`. `path` is a JSON pointer, `/` for the whole value. Without a
  wire there the node fails, so that Catch nodes and the failed messages get it.
- Times count as RFC 3339 texts. Buffers, `NaN` and infinite numbers are no values
  of JSON and never fit.

`http in` checks bodies the same way and answers with the same `problems`.

## Repeating: `retry`

A `retry` node hands a message on and, if that fails, sends a copy of the
original again. Every message is on its own: the others do not wait.

| Property | Default | Meaning |
|---|---|---|
| `attempts` | 5 | in all, 1 to 100 |
| `pauseMs`, `maxPauseMs` | 1000, 60000 | first pause; doubles after each failure up to the longest, 20 % more or less at random |
| `confirm`, `nodes` | `next` | when an attempt has worked, as for `queue`; the message is found by `msg._retry` |
| `timeoutMs` | 60000 | without a result until then the attempt has failed |

`msg.retry` has `attempt` and `attempts`. After the last attempt the message
goes to output `failed` with `msg.retry.error`; without a wire there the node
itself fails, so that Catch nodes and the failed messages get it. Catch nodes
are not told of the attempts before; they count as errors of their node, in the
debug sidebar and in `/metrics`.

The node completes a message when it got through or was given up. A `queue`
before it waits for that, and with `processing` `ordered` the next message
does, too. The messages are in memory, 10000 at most; those that wait when the
flow stops fail. `msg.reset = true` forgets them.

## Sparing a target: `circuit breaker`

A `circuit breaker` hands messages on and learns what became of them, as `retry`
does (`confirm`, `nodes`, `timeoutMs`; the message is found by `msg._breaker`).
After `failures` (5) in a row it is open for `pauseMs` (30000): messages do not
get through. Then one is a trial; if it works the breaker closes, otherwise the
pause starts again. Results of messages from before a change do not count.

What failed and what was held back leaves at output `refused` with
`msg.breaker.error`; without a wire there the node itself fails, so that a
`queue` before it keeps the message. Output `state` sends `open` or `closed` as
the payload when that changes, `msg.breaker.error` with the last failure.
`msg.reset = true` closes it; so does a deploy.

## Dropping repetitions: `deduplicate`

| Property | Default | Meaning |
|---|---|---|
| `key` | `msg.payload` | `msg` or `jsonata`; messages with an equal key are the same. None is an error |
| `windowMs`, `extend` | 60000, off | how long a key is known, from its first message or, with `extend`, from its last |
| `limit` | 10000 | keys at most, the oldest goes first |
| `store` | default | context store for the keys (as fingerprints); a crash loses what a store on disk has not written yet (`-context-flush-interval`) |

Repetitions leave at output `repeated` with `msg.duplicate` (`first` in ms,
`count`). If the next node fails on a message, its key is forgotten. A message
that a `queue` or `retry` before sends again passes. `msg.reset = true` forgets
all keys.

## Repeated HTTP requests: `idempotency`

Stands between `http in` and the work. The first request with a key in the
header `header` (`Idempotency-Key`) goes on; the answer that `http response`
gives is kept for `windowMs` (a day), also if the client did not wait for it.
A key counts for one method, path and caller (`msg.auth`).

| Request | Answer |
|---|---|
| with the key and content of an earlier one | the same as then, with `Idempotent-Replayed: true` |
| while the earlier one is under way (up to `workMs`, 60000) | waits for its answer |
| with the key, but another query, body or files | 422 |
| repeated, whose answer was over 256 KB, a file or a stream | 409: carried out already |
| without a key | goes on each time; 400 with `required` |

After an answer from 500 on the key is forgotten. At most `limit` (1000)
answers with 64 MB together are kept in the context store `store`. A crash loses
what a store on disk has not written yet (`-context-flush-interval`), and what
was under way passes again.
Repetitions leave at output `repeated` for information. A message with
`msg.reset = true` that is no request forgets all answers.

## Modbus

A `modbus-device` config node is one unit with its named values; `modbus read`
and `modbus write` use it. Connections (`connection`): `tcp`, `rtu` (serial
port) and `rtu-tcp` (RTU frames over TCP). Devices with equal connection
settings share one connection, also across flows, and take turns on it; with
`tls` each has its own. A connection is made for the first request and again
after it was lost.

| Property of a value (`tags[]`) | Meaning |
|---|---|
| `name` | unique in the device |
| `area` | `holding`, `input` (registers), `coil`, `discrete` (bits) |
| `address` | counted from `numbering` (0 or 1) of the device |
| `type` | `uint16`, `int16`, `uint32`, `int32`, `uint64`, `int64`, `float32`, `float64`, `bit` (`bit` 0 to 15), `string` (`length` registers) |
| `scale`, `offset` | value = number in the device × `scale` + `offset` |
| `unit` | passed on as `msg.unit` or in `msg.units` |

`order` (`ABCD`, `CDAB`, `BADC`, `DCBA`) is the byte order of numbers with 32
and 64 bits. Whole numbers of 64 bits beyond 2^53 arrive as integers if they
have no factor; a floating-point value that is not a number is `null`.

- `modbus read` answers messages, reads every `intervalMs`, or both. Neighbouring
  values are read with one request (up to `maxRegisters`, across gaps of up to
  `gap` addresses), and a value never in two parts. If one request fails there
  is no message. At an interval, an error is reported once until it changes.
  `msg.timestamp` is when the values were read (ms since the epoch).
- `modbus write` writes only what `writes` of the device allows (`off`, `tags`,
  `all`). It checks all values first, writes them one after the other and sends
  the message on when the device has confirmed. Every write is logged with its
  values (`modbus write`).
- Reads without an answer are repeated `retries` times. A write is repeated only
  if the device said that it is busy; without an answer the error says that it
  may have been carried out.
- An answer that comes after `timeoutMs` is never taken for that of another
  request with Modbus TCP and `rtu-tcp`. A serial line has nothing to tell them
  apart: there the node waits for 100 ms of silence, so `timeoutMs` must be
  longer than the slowest answer.

## OPC UA

An `opcua-endpoint` config node is a server with its named values; `opcua read`,
`opcua write`, `opcua subscribe`, `opcua method` and `opcua browse` use it, all
over one connection with one session. It is made for the first request and again
whenever it is lost, with pauses of 1 to 30 s. Meanwhile requests fail at once.

| Property | Values |
|---|---|
| `security`, `policy` | `encrypt` (default), `sign` or `none`; `policy` `best` takes the strongest the server offers of `Basic256Sha256` and newer, older ones only by name |
| `login` | `none` (default), `user` (`user`, `password`) or `certificate` (`userCertificate`, a `tls-config`) |
| `trust` | whose certificate is accepted: `listed` (`fingerprints[]`, SHA-256), `ca` (from the authority in the `tls-config` `ca`, and for the host in `url`) or `any` |
| `certificate` | a `tls-config` with the certificate of this side; empty: that of this server, made when it is first needed and kept in `<dataDir>/certificate/` |
| `writes`, `methods` | what flows may do: `off` (default), `values` or `all`; methods `false` by default |
| `values[]` | `{name, nodeId, unit}` |

A node ID is written as OPC UA does: `ns=2;s=Line1.Speed`, `i=2258`, or with the
URI of the namespace, `nsu=http://example.com/line;s=Speed` (`;` and `%` in the
URI as `%3B` and `%25`). The index of a namespace can change with the program of
a controller, its URI does not.

| Type at the server | In messages |
|---|---|
| numbers, enumerations | numbers; whole ones beyond 2^53 keep every digit; NaN and infinity are `null` |
| `DateTime` | dates |
| `ByteString`, `Byte[]` | buffers |
| `LocalizedText`, `QualifiedName` | the text |
| `NodeId`, `Guid`, `StatusCode` | texts |
| arrays, also with several dimensions | arrays |
| structures the library knows | objects; others `{type, body}` with the bytes |

- Every value has `msg.quality` (`good`, `uncertain`, `bad`) and `msg.timestamp`,
  the time of the server for it. With `bad` `error` a bad value is an error, with
  `null` a message with `null` and the reason in `msg.status`.
- `opcua write` asks for the type of a value and checks everything before it
  writes. All values go in one request; the server decides about each.
- A write or a call that may have arrived is never repeated by the client, and the
  error says that. For a call it is permanent, so no `queue` repeats it either.
- `opcua subscribe` gets the changes from the server. After a short interruption
  the client continues the same subscription, and a server that kept the changes
  sends them. Otherwise it subscribes again, and each value arrives once as it
  is. If values change faster than the server may keep, the node warns.
- `opcua browse` gives `[{nodeId, name, path, class, type?, writable?}]`.

## Siemens S7

An `s7-plc` config node is a controller with its named values; `s7 read` and
`s7 write` use it. The protocol is that of the S7-300 and S7-400 (ISO on TCP,
port 102), which the S7-1200, S7-1500 and LOGO! still answer. It has no login and no
encryption; an S7-1200 or S7-1500 has to permit PUT/GET, and data blocks must not
have optimized access. Prefer OPC UA where the controller has it. Tested against
Snap7 and a controller in Go, not against a real one.

`cpu` is `rack` (`rack`, `slot`, `connectAs` `basic`, `op` or `pg`) or `tsap`
(`localTSAP`, `remoteTSAP`, such as `02.00`). Nodes with equal connection settings
share one connection, also across flows, and take turns on it. It is made for
the first request and again after it was lost.

| Property of a value (`tags[]`) | Meaning |
|---|---|
| `name` | unique in the controller |
| `address` | `DB1.DBD4`, `DB1.DBX0.3`, `DB1.4` (offset only), `M10.1`, `IW2`, `QB0`, with German letters too, or `DB1,REAL4` |
| `type` | `auto` (from the address: `bool`, `byte`, `word`, `dword`), `bool`, `byte`, `word`, `dword`, `sint`, `usint`, `int`, `uint`, `dint`, `udint`, `lint`, `ulint`, `real`, `lreal`, `string`, `wstring`, `char` (`length` characters as declared), `dt` (DATE_AND_TIME), `dtl` |
| `scale`, `offset`, `unit` | as with Modbus |

Times are text without a time zone (`2026-01-31T12:00:00.5`), as the clock of
the controller shows them. A REAL that is no number and a date that is none are
`null`. `STRING` and `CHAR` are Latin-1.

- `s7 read` answers messages, reads every `intervalMs`, or both. Neighbouring values
  are read as one item and up to 20 items with one request, as many as the
  controller's PDU holds; each request can meet another cycle of the controller.
  If one value cannot be read there is no message, and the error names it. With
  `what` `range`, `msg.payload` is a buffer of `count` bytes from `address`;
  `msg.s7` replaces both.
- `s7 write` writes only what `writes` of the controller allows (`off`, `tags`,
  `all`). It checks all values first. Before it writes a text it reads the head of
  the STRING, and refuses if the controller has none of that length there.
  Every write is logged with its values (`s7 write`).
- A read is repeated once if the controller had closed the connection. A write is
  never repeated; without an answer the error says that it may have been carried
  out. A connection with an open answer is given up, so a late one never counts
  for another request.

## Allen-Bradley Logix

A `logix-plc` config node is a controller with its named values; `logix read` and
`logix write` use it. The protocol is EtherNet/IP (port 44818) with the tag services
of ControlLogix, CompactLogix and Micro800. It has no login and no encryption.
Tested against cpppo, gologix and a controller in Go, not against a real one.

`cpu` is `slot` (`slot`, 0 for a CompactLogix), `micro` (Micro800) or `route`
(`route`, pairs of a port and what is there: `1,3,2,10.0.0.5,1,0`). Nodes with equal
connection settings share one connection, also across flows, and take turns on it. It
is made for the first request, again after it was lost, and after 20 s without a
request, because the controller gives up unused ones without a word.

| Property of a value (`tags[]`) | Meaning |
|---|---|
| `name` | unique in the controller; empty for that of the tag |
| `address` | the tag: `Speed`, `Program:Main.Speed`, `Oven[2].Temperature`, `Matrix[1,2]`, `Local:1:I.Data`, `Word.5` for a bit |
| `type` | `auto` (the controller says it), `string` (a string type of the project), `raw` (a buffer, for structures) |
| `count` | elements of an array, a list if more than 1 |
| `scale`, `offset`, `unit` | as with Modbus |

- A `REAL` that is no number is `null`. Texts are Latin-1. An array of `BOOL` can be
  read and written by its elements.
- `logix read` answers messages, reads every `intervalMs`, or both. Tags go into as few
  requests as fit (4000 bytes, or 500 with controllers that do not have more); the
  program runs on meanwhile, so values can be from different scans, and those of a long
  array too. If one value cannot be read there is no message, and the error names it.
- `logix write` writes only if `writes` of the controller is `tags`. It asks the
  controller for the types, then checks all values, then writes. A bit is changed with
  a request of its own that leaves the others alone (Read Modify Write). A value larger
  than a request is written in parts. Every write is logged with its values.
- Reads are repeated once if the controller had closed the connection, writes never,
  as with [S7](#siemens-s7).

## BACnet/IP

A `bacnet-device` config node is a device with its named values; `bacnet read`,
`bacnet write` and `bacnet subscribe` use it. `bacnet discover` lists the devices of a
network and the objects of a device. The protocol is that of
[go-bacnet](https://github.com/otfabric/go-bacnet); it has no login and no encryption.
Tested against BACpypes3 and go-bacnet's own server, not against real devices.

A `bacnet-network` config node says how the server takes part: UDP `port` (47808; 0 for
any free one), `interface` for broadcasts, a `bbmd` to register with as a foreign device,
`timeoutMs` and `retries` of reads. Without one, these are the defaults. Nodes with equal
settings share the port, also across flows, because only one can have it.

`by` of a device is `id` (`deviceId`, found with Who-Is), `address` (`host`, `port`) or
`router` (the address of the router with `networkNumber` and `mac`, a number for MS/TP or
host:port). The place is looked up again after a request without an answer. A device gets
one request at a time.

| Property of a value (`values[]`) | Meaning |
|---|---|
| `name` | unique in the device; empty for the object |
| `object` | `AI 3`, `analog-input,3` or `0:3` |
| `property` | name or number, with an index if wanted: `present-value` (default), `priority-array[8]` |
| `unit` | for `msg.unit` and `msg.units` |

- Numbers are numbers, the present value of a binary object is a boolean, that of a
  multi-state object the number of its state. `status-flags` are
  `{inAlarm, fault, overridden, outOfService}`, other bit strings and arrays lists, dates
  `2026-12-31` and times `13:45:00` with `*` for what is not specified, objects texts as
  in `object`. Properties with a structure of their own cannot be read.
- `bacnet read` asks for many values at once, and one by one if the device cannot do
  that. If one value cannot be read there is no message, and the error names it.
- `bacnet write` writes only if `writes` of the device is `values`, with a `priority` of
  3 to 16 but not 6. `null` takes back what was written with the same priority. It asks
  the device for the types, then checks all values, then writes one after the other. A
  write is never repeated. Every write is logged with its values.
- `bacnet subscribe` subscribes to changes (COV) of each object, renews at half of
  `lifetimeMs` and tries again every 10 s after a failure. Each message has `topic`,
  `payload`, `unit`, `timestamp` and the status `flags`. Devices send the value at the
  start and with every renewal, too.
- Every packet is checked against `flows.network`, also those to devices that announced
  themselves. Broadcasts need `255.255.255.255` with the port.

## KNX

A `knx-gateway` config node is the way to a KNX installation with the names of its group
addresses; `knx in`, `knx out` and `knx read` use it. The client is Go-RED's own
(`internal/knx`), tested against knxd and xknx, not against real devices. KNX IP Secure is
not supported: the connection has no login and no encryption.

`way` is `udp` or `tcp` (tunnelling to `host` and `port`; `nat` has the gateway answer to
where a packet came from) or `routing` (`multicast`, `interface`, and `source`, the
individual address of this server). Config nodes with equal settings share the connection,
also across flows, because a gateway has only a few. It is kept up with a heartbeat every
minute and made again after 1 to 30 s.

`values[]` have a `name` (empty for the address), an `address` (`1/2/3`, `1/515` or
`2563`), a datapoint `type` (`9.001`) and a `unit` (that of the type if empty). `ets` takes
the XML export of the group addresses from the ETS; `values` count more, and a name that
exists more than once gets its address behind it.

| Datapoint type | Value |
|---|---|
| 1 | boolean |
| 2, 3, 18 | `{control, value}`, `{control, step}`, `{scene, learn}` |
| 5.001, 5.003 | 0 to 100 %, 0 to 360° |
| 5 to 9, 12 to 14, 20, 29 | number; 7.003, 7.004, 8.003, 8.004 in ms, 8.010 in %; `null` for "no value" of 9 and 14 |
| 4, 16 | text; 4.001 and 16.000 only ASCII |
| 10, 11, 19 | `13:45:00`, `2026-12-31`, `2026-12-31T13:45:00`; to write also ms since 1970 or RFC 3339, in the time of the server |
| 17 | scene, 1 to 64 |
| 232 | `#rrggbb` |
| none | a number for up to 6 bits, otherwise a buffer |

- `knx in` sends a message with `topic`, `payload`, `unit`, `address`, `source`, `event`
  and `timestamp` for every write and response of the chosen values, and asks for them
  after each connection (`ask`). `what: "all"` sends all telegrams, also reads. What this
  server writes over the same connection does not come back.
- `knx out` writes only if `writes` of the gateway is `values`. It checks all values, then
  writes one after the other and waits until each is on the bus. An object is values by
  name, except for the types 2, 3 and 18, where it can also be the value itself. A write is
  never repeated and is logged with its values.
- `knx read` asks for one value after the other and waits `timeoutMs` for each answer.
- A gateway is asked to confirm each telegram; with routing, 50 per second go out at most,
  fewer if a router asks for it. A telegram waits up to 5 s for the connection.

## SQL databases

A `sql-connection` config node is a database (`kind`: `postgres`, `mysql`,
`sqlserver`); `sql query` and `sql insert` use it, or a `sqlitedb` node. The
nodes that name it share up to `connections` connections, which are made when
they are needed. With `tls` the connection is always encrypted and the
server's certificate is checked.

- `sql query` runs the statement in `sql`; none is ever taken from a message.
  SQL Server accepts several at once: the first result counts, an error in any
  of them fails the message. Parameters are written `:name` for every database and looked up in
  `parameters[]` (`{name, value, as}`), then `msg.params`, then `msg.payload`.
  `msg.payload` is an array of objects. A statement that changes rows gives an
  empty array and `msg.changed`. More than `maxRows` rows are an error.
- `sql insert` adds rows to `table`: one for an object in `msg.payload`, one for
  each element of an array. `columns[]` (`{name, value, as}`) are resolved with
  the element as `msg.payload`; with `others`, further properties go into the
  columns with their names. Names are taken as they are written, with upper and
  lower case. A property that does not exist leaves the column out of the
  statement. The rows of a message are stored all or not at all.
- `conflict` is what happens to a row whose `keys` exist: `error`, `ignore`,
  `update`. MySQL uses all unique keys of the table, whatever `keys` says.
- With `batch` > 1 messages are collected for up to `waitMs` and stored
  together; each completes when the database has its rows. If the database
  refuses the batch, each message is stored on its own. A stopping flow stores
  what waits, for up to two seconds.

`as` is `""` (objects and arrays become JSON), `time` (milliseconds since 1970
or a text, UTC without a zone) or `json`.

| Column | Message value |
|---|---|
| whole numbers | number; beyond 2^53 an integer that keeps all digits inside the flow |
| decimal, money | number, `null` for NaN; money of PostgreSQL is a text |
| date and time with a zone, `TIMESTAMP` of MySQL | `2026-01-31T11:00:00Z` |
| date and time without a zone | `2026-01-31T12:00:00.5` |
| JSON | the value |
| binary | buffer |
| arrays, intervals and others of PostgreSQL | text as the database writes it |

Statements are not repeated. An error after `timeoutMs` says that the database
may have carried the statement out.

## InfluxDB

An `influxdb-connection` config node is a database of InfluxDB (`version`: `1`,
`2` or `3`; `url`, `database`, and `org` and `token`, or `user`, `password` and
`retention`). A redirect is an error: the address must be the right one.

- `influxdb write` stores one point for `msg.payload`, or one for each element of
  an array. A number, text or boolean becomes the field `value`; with `others`
  the properties of an object become fields with their names. `tags[]`
  (`{name, value}`) and `fields[]` (`{name, value, as}`) are resolved with the
  element as `msg.payload` and replace properties with the same name. `null`
  is left out, as is a tag without a value; objects and arrays become JSON.
- `as` is `auto` (numbers are floats), `number`, `integer` or `text`. InfluxDB
  keeps the type a field got first and refuses others.
- The time of a point (`timeFrom`: `auto`) is `msg.payload.time`, then
  `msg.timestamp` (milliseconds since 1970 or a text), then when the message
  came. A message that a buffer, or a `queue` wired to the node, sends again
  gets the same time as before, so there is still one point.
- Two elements that would store the same field at the same time with the same
  tags are an error, because InfluxDB would keep only the last one.
- `batch`, `waitMs` and `timeoutMs` work as in `sql insert`. If the database refuses a batch,
  it is parted until only the bad messages fail. Versions 1 and 2 may store the good points
  of a refused message with several.
- `influxdb query` runs `query` in `language` (`influxql`; `flux` for version 2;
  `sql` for version 3); none is ever taken from a message. Parameters, written
  `$name` or in Flux `params.name`, come from `parameters[]` (`{name, value, as}`
  with `as`: `auto`, `time`, `integer`) and `msg.params`.
- `msg.payload` is an array of objects, for `GROUP BY` with the tags in each row
  and for InfluxQL with the measurement as `_measurement`. Times are texts
  in UTC. With SQL only the column `time` gets its `Z`; InfluxDB does not say
  which others are times. More than `maxRows` rows or 64 MB are an error.

## Kafka

A `kafka-cluster` config node has the `brokers[]` (`host:port`), `tls`, a `login`
(`none`, `plain`, `scram-sha-256`, `scram-sha-512`) with `user` and `password`,
`clientId`, `timeoutMs` for writing and `createTopics`. The cluster names the
addresses of its brokers itself; the limits for the network of flows apply to
each of them.

- `kafka out` writes `msg.payload` to `topic` or `msg.topic`: text and buffers as
  they are, `null` as a message without content, everything else as JSON. `key`
  is a typed value (`msg.key`). `msg.headers` is an object; an array has several
  values of one name. The message goes on when all in-sync copies have it. All
  nodes share one client, which keeps the order of what is under way. If one
  message fails because of the time limit, those behind it for the same partition
  do, too.
- `kafka in` reads `topics[]` as a member of `group`. `start` is `new` or `all`
  for a group Kafka does not know. A message has `payload` (`datatype`), `topic`,
  `partition`, `offset`, `timestamp` (ms) and, if there are any, `key` and
  `headers`. `confirm` is as with `mqtt in`, with `next` as the default and
  `msg._kafka` for `nodes`. Kafka stores one place for a partition, so only what
  has nothing unfinished before it is stored as done, about every second. When a
  partition goes to another member, the messages under way get five seconds.
  Messages of transactions that were given up are left out.

## Files on other computers

An `sftp-server` config node is a server (`host`, `port`, `user`, `password`,
`privateKey` with `passphrase`), an `s3-bucket` a bucket of Amazon S3 or a server
with its protocol (`url`, `region`, `bucket`, `accessKey`, `secretKey`,
`bucketInHost`, `tls`, `proxy`). With a `folder` all paths begin there and none
leaves it; `..` is always refused. `hostKeys[]` of an `sftp-server` are the keys
the server may have (`SHA256:…` or a line of `known_hosts`). Without the right
one nothing is sent, and the error names the key the server has.

- `sftp` and `s3` do one `operation` with `filename` (`msg.filename`): `write`,
  `read`, `list`, `move` (`to`), `remove`, and `link` (only `s3`: a signed address
  for `validMs`, at most seven days). `format` is `buffer`, `text` (UTF-8, a byte
  order mark is removed) or `windows-1252`. Missing folders are made. `sftp`
  writes to `.<name>.<random>.part` and renames the file (`complete`).
- `list` gives `{filename, file, size, modified, folder}` for each entry, `modified`
  in milliseconds. `pattern` has several names with `*` and `?`, separated by
  commas; hidden files must be asked for.
- `sftp in` and `s3 in` look into `folder` every `everyMs` and send each file that
  fits as a message with `payload`, `filename`, `file`, `size`, `modified` and
  `attempt`, one after the other, the oldest first. With `settle` a file must
  have the same size and time in two looks.
- A file is done when the nodes wired to the output have completed the message
  (`confirm`: `next`), or when the first of `nodes[]` has (`nodes`, within
  `timeoutMs`). Then it is moved to `doneFolder`, removed, or left there and
  remembered (`then`: `move`, `remove`, `keep`). If another file has come under
  its name meanwhile, that one stays and is sent, too.
- After a failure the file comes again with growing pauses, at most
  `attempts` times (0: no limit), then it goes to `failedFolder`, or stays until it
  changes. If only moving or removing fails, just that is repeated. The node
  remembers this in `store`; a crash can still make a file come twice.

## Deploy modes and revisions

A deploy in mode `full` (the default) stops a running flow and starts every
node anew. In mode `nodes` the flow keeps running and only nodes that
changed since the last deploy are replaced: new and removed nodes, nodes
whose type, name or config changed, and nodes whose config refers to such a
node (a broker config node, for example), transitively. Moving a node or
changing wires restarts nothing; wires are swapped in place. A replaced
node stops taking messages (those waiting for it go to the new node, those
for a removed node are lost and counted), its context ends, its event subscriptions are removed and it
is closed; its node context stays, a removed node's is deleted. If a new
node cannot be created nothing changes and the flow keeps running the
previous version (`422`). A change that every node sees (the flow's name,
environment or concurrency, its groups) and flows with subflow instances
always deploy in full.

Every `Flow` and `Subflow` carries `revision`, which changes with every
edit. The editor sends the revision its working copy is based on
(`baseRevision` for a flow, `revision` for a subflow); a `409` means it was
changed in another window or by another client.

It then posts the version it started from (`base`) and its own (`ours`) to
`/merge`. The server merges them with the current one by content, like the
project does: nodes, single settings, wires, groups, texts of several lines
line by line. `conflicts` (`ProjectConflict[]`) has what both changed
differently; `resolutions`, by their `key`, settle it. `merged` has *ours*
where a conflict is open. The client saves it with the usual `PUT` on the
revision of `current`; another `409` starts over. Two new values for the
same secret are not noticed, because secrets are masked: the later save wins.

A client without unsaved edits loads a flow again when `flow:status` has
another `revision` than it knows, a subflow when `subflow:list` has.

### Earlier deploys

Each deploy that makes something else run is kept in `<dataDir>/deploys.db`
(SQLite, mode 0600): the flow, the subflows it places and the shared config
nodes it uses, without the values of their secrets. There are 50 per flow; they
go with the flow. Dashboards and data points are not part of it.

`FlowDeploy` has `id`, `time`, `by` (who, if logins have names), `running` (at most
one) and `version`: the newest saved version of the project (of the last 500) in
which the flow and its subflows are the same. `kind` is one of

- `deploy`;
- `rollback`, with the `id` it went back to in `from` (it may be gone by now);
- `start`: what ran when the server began to keep this;
- `draft`: edits that never ran and that a rollback replaced.

`POST …/rollback` replaces the draft and deploys it (`mode` as for a deploy). If
the draft has edits that never ran, they are kept as a `draft` first. Going back to a
`draft` only makes it the draft again and deploys nothing. If the deploy fails, the
draft, the subflows, the shared nodes and what runs are as before.

Subflows and shared config nodes may be used by other flows, so `dependencies`
lists those that are different now, with the names of these flows in `usedBy`. One
that is `missing` is always created again. The others stay as they are
now, unless their `key` is in `restore`.

Secrets come from now, not from then: a node keeps the password it has, because the
old one may be long invalid. If the node or its password is gone, it gets the last
one that ran. These are in the encrypted `credentials.json` for as long as a kept
deploy needs them. A reference to a secret of the server is a setting like any other
and comes from then.

**After a restart** the server runs what was deployed last. Edits that were not
deployed stay edits. The draft itself runs if nothing is kept (the first start with this
version, or `deploys.db` was damaged and moved to `quarantine/`), if the last deploy
failed, or if it has no edits: a flow file replaced by hand
while the server was off runs.

## Links across flows

A `link out` (mode `link`) or `link call` target is a node ID of the same
flow or scope, or `flowId:nodeId` for a `link in` node at the top level of
another running flow (flow IDs contain no `:`). A target in a flow that is
not deployed drops the message (a `link call` fails at once). `link call`
puts `{id, flow, event}` on the stack in `msg._linkSource`; a `link out` in
mode `return` pops the last entry and the waiting `link call` sends the
message on its output. Without a return within `timeout` seconds (default
30, `0` waits forever) the call fails with an error a `catch` node handles;
a later return is dropped. A dynamic `link call` takes `msg.target`, a
`link in` ID or name, searched in its own scope first and then among the
top-level `link in` nodes of every running flow; a name that matches
several nodes is an error.

## Links between servers

`remote link in`, `remote link out` and `remote link call` are links over an
MQTT broker (`broker`, a `mqtt-broker` node). A link has a name (`link`); the
topics begin with `prefix` (default `gored/link`):

| Topic | For |
|---|---|
| `<prefix>/to/<server>/<link>` | the server with this ID or name |
| `<prefix>/all/<link>` | every other server; the sender itself ignores it |
| `<prefix>/answer/<server ID>/<flow>/<node>` | the answers to a `remote link call` node |

In a level `%`, `/`, `+` and `#` are written as `%25`, `%2F`, `%2B` and `%23`. To
let a server only do its part, allow it to read `<prefix>/to/<its ID or name>/#`,
`<prefix>/all/#` and `<prefix>/answer/<its ID>/#`, and to write what it sends. The
sender in a message is what the sender says, not what the broker has checked.

The payload is JSON:

```json
{"v": 1, "id": "<uuid>", "from": {"id": "<server ID>", "name": "Press line 1"},
 "run": "<uuid of the process>", "at": 1767312000000,
 "call": {"flow": "f1", "node": "n1", "timeoutMs": 30000},
 "msg": {"payload": {"$bytes": "AP8="}, "topic": "x"}}
```

- `msg` has buffers, times and large integers as a `queue` stores them. `msg.req`,
  `msg.res`, `msg.remote`, what a queue noted in `msg.queue`, and properties that begin
  with `_` (except `_msgid` and `_traceparent`) are neither sent nor accepted.
- `at` is when the message came to the sending node, or into its buffer. The receiver
  gets `msg.remote = {id, name, link, at}`.
- `id` is the same when a buffer sends a message again. A `remote link in` passes an ID on
  once, as long as it runs and among the last 5000 messages.
- `call` asks for an answer. The receiver keeps where it goes in `msg._remoteCall`; a
  `remote link out` in mode `return` sends it with `answer`, the `id` of the call. The answer gets the
  properties back that were not sent. A call older than `timeoutMs` (and a second) by the
  clock of the receiver is an error there and does not run; with MQTT 5 it also expires at the
  broker.
- Something else on the topic is an error at the `remote link in` node and is acknowledged.

`confirm`, `nodes` and `timeoutMs` of `remote link in` are those of `mqtt in`.

## Delivery guarantees

Runtime events leave the engine through a bounded queue (4096 entries) and a
single dispatcher goroutine; publishing never blocks a node. Under overload
events are dropped and counted (`slog` warns), which is why the snapshot on
(re)subscribe, not the event stream, is the source of truth for node status
and counters. Debug entries carry ids; the client ignores a repeat of the
last id.

## Changing the protocol

- Add a field: extend the Go struct in `internal/dto`, run `go generate
  ./internal/dto/...`, commit the regenerated `generated.ts`, update this
  file.
- Add a message type: add the constant to `hub.go` (the hub test lists every
  type), handle it in `integration.go` and `store/bindServerEvents.ts`,
  document it here.
- Renaming or removing a field or a type is a breaking change and needs a
  migration note in `docs/`.
