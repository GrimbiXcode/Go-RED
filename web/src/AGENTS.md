# web/src

Module map for the editor source. `../AGENTS.md` covers stack, scripts and
build; `components/`, `hooks/`, `types/` and `test/` have their own files.
Everything here was read from the code; if the code and this file disagree,
the code wins and this file needs a fix.

## Entry points

- `index.tsx`: `initTheme()`, imports `./i18n` and `./styles/tailwind.css`,
  renders `App` inside `BrowserRouter` and `React.StrictMode`.
- `App.tsx`: `useEffect(() => bindServerEvents(), [])`; routes `/` and
  `/flow/:flowId` to `FlowEditor`, `/styleguide` to `StyleGuide`, anything
  else redirects to `/`. `ToastHost` and `TokenPrompt` are mounted once here.

- `dashboard/index.tsx`: the dashboard page, the second Vite entry
  (`dashboard.html`). It must stay small: no editor stores, no `utils/api`,
  its own strings (`i18n/dashboard.ts`, `i18n/auth.ts`). `live.ts` holds the
  connection and the points, `condition.ts` decides what a tile may claim
  about its value, `DashboardApp.tsx` renders. Both entries share `lib/auth`,
  `lib/points`, `lib/theme` and `TokenPrompt`.
- `dashboard/Pairing.tsx` shows the code of a device that waits for approval,
  `dashboard/CommandLog.tsx` who operated a point. `lib/access.ts` asks
  `GET /api/me` and `/api/areas`; it only hides what the server would refuse:
  `mayDevelop(state, flowId?)`, `mayDeploy`, `mayPublish` (acts at once),
  `isAdministrator`. `flowStore.useEditable()` is whether the open flow or
  subflow can be changed; the store ignores edits when it is not.
- `dashboard/controls.tsx`: switch, button, slider and select of a tile. They
  show a new state only when the server says the device confirmed it; a
  command is sent once and never retried or queued.

## Stores (`store/`)

State that outlives a component lives in Zustand stores; components
subscribe with selectors and call store actions. There is no barrel file:
import each store from its module.

### `flowStore.ts` (`useFlowStore`)

The flow list, the open document and deploy; the only write path.

- State: `flows: FlowSummary[]`, `flowsLoading`, `flowsError`,
  `selectedFlowId`, `flow: Flow | null` (the working copy), `flowLoading`,
  `flowError`, `history` (`past`/`future`, `HISTORY_LIMIT` 100, in
  `history.ts`), `saveState` (`idle | pending | saving | error`),
  `saveError`, and three counters: `editVersion` (bumped per edit),
  `savedVersion`, `deployedVersion`. `base` is the version the working copy
  started from, `conflict` what waits for a decision.
- Loading: `loadFlows`, `selectFlow(id)`, `selectSubflow(id)`.
- Subflows: while one is open, `subflow` holds its definition and `flow`
  its flow-shaped working copy (`lib/subflows.ts`: input pseudo node `$in`,
  outputs `$out:<k>`); every document edit works on it unchanged, saves go
  to `PUT /api/subflows/{id}` (`flowToSubflow`), and `deploy` refuses.
  `updateSubflowMeta` (name, description, category, color, icon, env; not
  undoable), `setSubflowPorts(hasInput, outputs)` (undoable),
  `createSubflowFromSelection(ids, name)` (creates the subflow, then puts an
  instance in place of the nodes in one undo step). `removeNodes` keeps the
  pseudo nodes.
- Groups (part of the undoable document): `groupSelection`, `ungroup`,
  `moveGroup`, `updateGroup` (name, env, style).
- Flow lifecycle: `createFlow`, `deleteFlow`, `importFlow(file)` (imports
  through `api.importFlow`, then reloads the list), `renameFlow`,
  `renameFlowById`, `duplicateFlow` (name from `tabs.copyName`),
  `reorderFlows` (writes `Flow.order`), `deploy`, `deployAll` (the open flow
  when it can be deployed plus every other modified running flow; returns
  the count), `undeploy`, `flushSave({ keepalive })`.
- Document edits, each one undo step: `addNode`, `addNodes`, `removeNodes`,
  `moveNodes`, `nudgeNodes`, `updateNode(id, patch, { removeConnections })`,
  `insertNodeOnEdge`, `spliceNodeIntoEdge`, `addConnection`,
  `removeConnections`, `undo`, `redo`. Each is a thin wrapper: an internal
  `commit` runs the matching pure function from `lib/flowDocument.ts`,
  records the previous document in `history` and schedules an autosave; a
  `null` result (nothing changed) records nothing.
- Server events: `applyFlowStatus(event: FlowStatusEvent)` (the generated
  type), `applyFlowList`, `applyFlowDeleted`.
- Selectors: `selectCanUndo`, `selectCanRedo`, `selectCanDeploy`,
  `selectCanUndeploy`, `hasUndeployedChanges` (the open flow),
  `isSummaryModified(summary)` (a listed flow is running and its draft is
  newer than its deploy: the tab's dirty dot) and
  `selectModifiedOtherFlows` (those flows except the open one: the
  "deploy all" candidates; it returns a new array, so wrap it in `useMemo`).

Autosave: every document edit schedules a debounced (`AUTOSAVE_DELAY_MS` =
600) `PUT /api/flows/{id}` of the whole flow through `api.updateFlow`. The
server stores that as the draft; the running instance changes only on
`deploy`, which flushes a pending save first. "Modified" therefore means
"draft differs from what runs", never "unsaved".

Others edit too. `syncDocument(revision?)` takes over what they saved while
nothing here is unsaved (called for `flow:status`, `subflow:list`, after a
reconnect and when an edit tray closes). A save answered with `409` is merged
through `api.mergeFlow`/`mergeSubflow` and saved again; open conflicts stop
saving until `resolveConflict(resolutions)`. Both wait while an edit tray is
open, which holds its node as it was. What is taken over goes into every
document of `history` as well (`lib/rebase.ts`), so undo does not take
others' changes back. Opening another flow waits for the decision.
`__resetFlowStoreForTests()` clears the autosave and the state.

### `autosave.ts`

`createAutosave(onFire, delayMs = AUTOSAVE_DELAY_MS)` returns the debouncer
and in-flight bookkeeping the flow store uses: `schedule()` (restart the
timer), `cancel()`, `isScheduled()`, `run(task)` (the save in flight),
`idle()` (wait until no save is in flight, whatever its outcome) and
`reset()` (tests). What a save does stays in `flowStore.flushSave`.

### `history.ts`

Undo/redo stacks of `FlowDocument` snapshots: `emptyHistory`,
`pushHistory` (drops the oldest beyond `HISTORY_LIMIT`), `undoHistory`,
`redoHistory`, `canUndo`, `canRedo`.

### `nodeTypesStore.ts` (`useNodeTypesStore`)

The node type catalogue: `serverTypes` from `GET /api/nodes` and
`nodeTypes`, which `lib/subflows.mergeNodeTypes` builds from them, the
subflow pseudo types (`subflow-in`, `subflow-out`, never in the palette)
and one `subflow:<id>` type per subflow in `subflowStore` (recomputed when
it changes). `loading`, `error`, `loadNodeTypes()`. Read by the palette,
canvas, edit tray, sidebar, import preview and auto-layout.

### `subflowStore.ts` (`useSubflowStore`)

The subflow definitions, sorted by name: `subflows`, `loading`, `error`,
`loadSubflows`, `createSubflow(body)`, `deleteSubflow(id)` (a 409 while a
flow places it surfaces as the thrown error), `applySubflows` (the
`subflow:list` broadcast), `applySubflow` (after a save).

### `editorStore.ts` (`useEditorStore`)

UI-only, never persisted: `selectedNodeIds`, `configNodeId` (open node
tray), `configGroupId` (open group tray), `showSubflowProperties` (only one
tray is open at a time),
`sidebarTab` (`'info' | 'debug' | 'context' | 'config' | null`), `showExport`, `showImport`,
`showShortcuts`, `showChanges`, `showLibrary`, `showVersions`,
`searchQuery` (null = closed), `pendingSelection` (applied by the canvas
after a paste), `pendingAdd` (a node type clicked in the palette, added in the
middle of the visible canvas), `pendingReveal` (a node to select and centre, survives
opening its flow).
`resetForFlow()` forgets per-flow UI state when another flow opens.

### `runtimeStore.ts` (`useRuntimeStore`)

Server-owned runtime data keyed by flow id: `nodeStatus`, `metrics`, `debug`
(at most `DEBUG_LIMIT` = 500 entries, a repeat of the last id is ignored),
`subscribed`. Written only by `bindServerEvents`; a flow that stops loses
its node status and metrics. Selectors: `selectNodeStatus`,
`selectNodeMetrics`, `selectDebug`.

### `contextStore.ts`, `libraryStore.ts`, `projectStore.ts`

Context values, library entries and saved versions, loaded when their panel
or dialog opens. `projectStore.restore` saves pending edits and
then a version of the current state first (without one it restores nothing),
and afterwards reloads the open flow (`flowStore.reloadDocument`).
`projectStore` also holds the project's status, branches and Git server.
`merge` and `sync` show what is open through a `Decide` callback and change
nothing when it answers null; `sync` saves a version, fetches, merges and
pushes, once more when the push is rejected. An operation that replaced the
drafts reloads the flows and bumps `drafts`; `FlowEditor` then leaves a flow
that is gone.

### `failedStore.ts`

`useFailedStore`: `list`, `read`, `resend` and `remove` of the open flow's
failed messages. Keeps no copy; `runtimeStore.failed` has their number.

### `pointStore.ts`

Reads and writes data points and tiles over REST. It keeps nothing: values
change all the time.

### `notificationStore.ts`

Toasts. `notify(type, message, duration?, ...links)` works outside React (a link has
an `href` or an `onClick`; `deployLink()` in `editorActions` is the Deploy button) so stores and
the event binding can raise one; `ToastHost` renders them.

### `bindServerEvents.ts`

Subscribes `wsClient` to `flow:status`, `flow:list`, `subflow:list`, `flow:delete`,
`flow:snapshot`, `node:status`, `debug:message`, `flow:metrics`, `flow:failed` and `error`,
sends `subscribe`/`unsubscribe` as `selectedFlowId` changes, re-subscribes
after a reconnect and calls `wsClient.connect()`. Returns a teardown
function. A new server event is handled here and nowhere else.

### `editorActions.ts`

Commands shared by shortcuts, context menus and the header, reading the
stores directly: `copySelection`, `pasteClipboard(at?)`,
`duplicateSelection`, `deleteSelection`, `toggleSelectionDisabled`,
`alignSelection(mode)`, `distributeSelection(axis)`,
`autoLayoutFlow(nodeTypes)`, `groupSelectedNodes()` (opens the new
group's tray), `createSubflowFromSelected()` (asks for a name). The
selection they act on never includes a subflow's pseudo nodes. Pasted and duplicated nodes get fresh ids
from `utils/id.generateId`.

## `lib/`

- `wsClient.ts`: `WebSocketClient` (`connect`, `send(type, data, { timeout })`,
  `sendRaw`, `subscribe(type, cb)` returning the unsubscribe function,
  `unsubscribe`, `reconnect`, `close`, `getState`, `onStateChange`) and the
  singleton `wsClient`. `ConnectionState` is
  `{ connected, connecting, error, attempts }`.
- `auth.ts`: `getToken`/`setToken`/`clearToken` (`localStorage`
  `go-red.token`), `checkToken()`, `goToProvider()`/`finishSignIn()`, `signOut()`, `authHeaders()`, `wsProtocols()`, `useAuthStore`
  (`required`), `authRequired()`.
- `theme.ts`: `useThemeStore`, `initTheme()`, `applyTheme`; preference
  `system | light | dark` in `localStorage` `go-red.theme`, written as
  `data-theme` on `<html>`.
- `clipboard.ts`: `clipFromSelection`, `writeClipboard`/`readClipboard`
  (in memory plus `localStorage`), `materializeClip` (fresh ids, offset).
- `keyboard.ts`: `isEditableTarget`, `inDialog` (focus inside a
  `role="dialog"` or an `aria-modal` dialog open), `editorKeysBlocked`
  (either); the guard of every window-wide editor key handler.
- `layout.ts`: `NODE_WIDTH` 140, `NODE_HEIGHT` 36, `GRID` 20, `snap`,
  `alignNodes`, `distributeNodes`, `autoLayout` (dagre, left to right).
- `flowDocument.ts`: `FlowDocument` (`nodes`, `connections`), `NodeMove`,
  `NodePatch`, `UpdateNodeOptions` and the pure edit operations the flow
  store wraps: `createNode`, `isSameConnection`, `addNode`, `addNodes`,
  `removeNodes`, `moveNodes`, `nudgeNodes`, `updateNode`, `addConnection`,
  `removeConnections`, `insertNodeOnEdge`, `spliceNodeIntoEdge`. Each takes
  a document and returns the next one or `null` for "no change", never
  mutates its input, and takes an optional id generator for new
  connections. Tested in `test/flowDocument.test.ts` without a store.
  Groups: `groupItems`, `ungroup`, `moveGroup` (with contents),
  `updateGroup`, `nodesInGroup`, `groupOwners`, `fitGroups` (frames grow
  to their members plus `GROUP_PADDING`); `removeNodes` drops members and
  empty groups, `moveNodes` refits.
- `subflows.ts`: subflows in the editor: `subflowToFlow`/`flowToSubflow`
  (working copy with pseudo nodes and back), `subflowNodeType` (the
  instance type: input, numbered outputs, an `env` list schema for
  overrides), `mergeNodeTypes`, `isHiddenType`, `planSubflowFromSelection`
  and `replaceWithInstance`, `envFromConfig`. Tested in
  `test/subflows.test.tsx`.

## `schema/` (the node config contract)

Node types describe their configuration in `NodeMetadata.configSchema`
(`Schema`/`Property` in `types/generated.ts`, produced by
`internal/registry`). The editor never hard-codes a node's fields.

- `properties.ts`: `Widget` (`text`, `textarea`, `number`, `boolean`,
  `select`, `typedInput`, `code`, `list`, `keyValue`, `credential`,
  `duration`, `json`, `stringList`, `nodeSelect`; mirrors the `Widget*`
  constants in `internal/registry/schema.go`), `resolveProperties` (widget, label,
  group, order), `groupProperties`, `withDefaults`, `isVisible`
  (`visibleWhen`), `optionsOf`, `isRefType`.
- `validate.ts`: `validateConfig(schema, config, t)` returning
  `{ key: message }`; `isEmptyValue`.
- `ports.ts`: `outputPortsFor`/`outputPortIds` (dynamic outputs from
  `outputsFrom`, an array or a number property, labels via `renderPortLabel`), `connectionsOnMissingPorts`
  (wires to prune after a config change).

`components/NodeEditTray.tsx` and `components/config/` render from this;
`FlowCanvas` uses `ports.ts` for the handles.

## `i18n/`

`index.ts` initializes i18next with `en` and `de` (`detectLanguage`: stored
`go-red.language`, else the browser language, else English; `setLanguage`).
Keys are grouped by surface: `app`, `language`, `header`, `context`,
`quickAdd`, `shortcuts`, `keys` (names on the keyboard), `theme`, `empty`, `tabs`, `palette`, `canvas`,
`sidebar`, `debug`, `config`, `validation`, `widgets`, `export`, `import`,
`status`, `toast`, `flowStatus`, `auth`, `common`. Add every key to both
files; `de.ts` is typed as `TranslationResource` (the shape of `en.ts`), so
a key missing in German fails `npm run typecheck`. Remove a key from both
files when its last `t('...')` goes. Text built in stores (the
`tabs.copyName` of a duplicated flow, toasts in `editorActions`) uses
`i18n.t` from `src/i18n`.

## `styles/`

`tailwind.css`: font imports, the Tailwind layers, the design tokens as CSS
variables on `:root`/`[data-theme='light']` and `[data-theme='dark']`
(backgrounds, foregrounds, lines, accent, danger, warn, ok, wire, one fill
per node category plus derived `-soft`/`-text` tints) and the `.gr-node*`
rules for canvas nodes. `tailwind.config.js` maps the variables to
utilities and sets the 11–24 px type scale. `test/tokens.test.ts` checks
contrast and that `utils/nodeCategories.ts` and the CSS agree.
`reactflow-overrides.css` restyles xyflow's own elements.

## `utils/`

- `api.ts`: the REST client (see `../AGENTS.md`), `getWebSocketUrl`,
  `ExportFormat`, `ImportResult`, `ImportedFlow`, `RequestOptions`.
- `errors.ts`: `errorMessage(e: unknown)`, the one way to turn a caught
  value into text for a toast or a store error field.
- `id.ts`: `generateId()`, a version 4 UUID from `crypto.randomUUID`, built
  from `crypto.getRandomValues` where `randomUUID` is missing (plain http
  on a LAN address is not a secure context). Used for node and connection
  ids.
- `markdown.ts`: `renderMarkdown` (headings, lists, fenced code, bold,
  italics, inline code, links) sanitized with DOMPurify.
- `nodeCategories.ts`: `CATEGORY_ORDER`, `CATEGORY_COLORS`,
  `getCategoryColor`, `readableTextColor`, `contrastRatio`, `sortCategories`.

## `pages/StyleGuide.tsx`

Living style guide at `/styleguide`: tokens in both themes, node shells for
every category, widgets and debug entries. Extend it when adding a visual
element.

## Working here

- Read the store you touch before adding state; most "new state" belongs in
  an existing store or is a selector over one.
- A new edit on the flow document is a pure function in
  `lib/flowDocument.ts` (with a test in `test/flowDocument.test.ts`) plus a
  one-line action in `flowStore` that passes it to `commit`.
- A change that adds a server event or field goes in this order:
  `go generate ./internal/dto/...`, `bindServerEvents.ts`, the store, the
  component. `types/AGENTS.md` has the full checklist.
- Store and helper tests are plain Vitest files in `test/`; `test/AGENTS.md`
  shows the store reset and API mock pattern.
