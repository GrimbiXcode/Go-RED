# web/src/components

Every component in this directory, what it owns and where its state comes
from. Components render store state and call store actions or
`store/editorActions`; they keep local state only for transient UI (open
menus, drag, input drafts). There is no barrel file; import components by
path. Components export only named symbols (no default exports).

## Shell

| Component | Role |
|---|---|
| `FlowEditor.tsx` | The page. Reads `:flowId` or `:subflowId`, selects the flow or subflow (with a subflow open: `SubflowBar` above the canvas, the deploy button deploys all modified flows, no export, back returns to the last flow), wires the palette's subflow actions (new, edit, delete with confirm; a subflow still in use is not deleted and the toast names its users), composes `Header`, `FlowTabs`, `NodePalette`, `FlowCanvas` (inside `ReactFlowProvider`), `SidebarTabs` with `Sidebar` and `DebugPanel`, `NodeEditTray`, `StatusBar`, `ExportModal`, `ImportModal`, `ShortcutHelp`, `NoFlowsState`; mounts `useEditorShortcuts`; on tray save prunes wires to removed output ports (`schema/ports`). |
| `Header.tsx` | Top bar: deploy, deploy all, stop, undo/redo, export/import and the main menu (Escape closes it); shows the connection only while there is none. Props-driven (`HeaderProps`); `GoRedMark` is the logo. `FlowEditor` passes `modifiedFlows` (count of `selectModifiedOtherFlows`, plus one for changed shared config nodes) and wires deploy all to `flowStore.deployAll`. |
| `FlowTabs.tsx` | Flow tabs: click selects, double-click renames inline, drag reorders (`reorderFlows`), right-click menu (rename, duplicate, delete); the store's `isSummaryModified(flow)` drives the dirty dot. |
| `StatusBar.tsx` | Bottom bar: `WebSocketStatus`, `ProjectStatusButton`, `OpenServerHint`, save state (`save-state` with `data-state`), node and connection counts. |
| `SidebarTabs.tsx` | Right-hand icon strip plus panel; clicking the active tab collapses the panel. Exports `InfoTabIcon`, `DebugTabIcon`. |
| `Sidebar.tsx` | The Info tab: flow details, or the selected node's details, status, counters, settings (`settingsRows`), description and help (`renderMarkdown`). |
| `DebugPanel.tsx` | The Debug tab: live feed from `runtimeStore` (the open flow and the shared config nodes) with node/text filter, pause and clear; exports `formatPayload`, `filterDebug`, `DebugEntry`. |
| `ContextPanel.tsx` | The Context tab: selected node, open flow and global context per store (`contextStore`), refresh and delete. |
| `ConfigNodesPanel.tsx` | The Config nodes tab: every config node with its usage; opens it, searches its users, deletes unused ones of the open flow. Those of all flows come first; they are added, deployed and deleted here (`sharedStore`). |
| `SharedNodeTray.tsx` | `NodeEditTray` for a config node of all flows (`editorStore.sharedConfigId`): stays open until it is saved, asks before it replaces somebody else's change. |
| `PointsPanel.tsx` | The Data points tab: every data point with its value (read every 3 s while the tab is open) and the nodes and dashboards that use it; edits the settings in a tray, deletes after a question. |
| `FailedPanel.tsx` | The Failed messages tab: what nodes of the open flow failed on and the server keeps (`failedStore`); shows the content, sends again, deletes. Read again on `flow:failed`; the tab shows the number (`runtimeStore.failed`). |
| `EmptyStates.tsx` | `NoFlowsState` (create or import) and the empty-flow illustration. |
| `ToastNotification.tsx` | `ToastHost` renders `notificationStore` toasts at the bottom center, with their links (`toast-link`) and actions (`toast-action`). |
| `SignIn.tsx` | What pages mount for a missing login: `SetupDialog` while the server is locked without users (`GET /auth/setup`), else `TokenPrompt`. |
| `SetupDialog.tsx`, `OpenServerHint.tsx` | Creates the first user (`lib/setup.ts`), with the code from the log where the server wants it; the hint in the status bar of a server without a login opens it. |
| `TokenPrompt.tsx` | Dialog shown while `useAuthStore.required`: user name and password when `GET /auth/login` offers credentials, a button when it names a provider, else the static token (with users, a link switches); checks a token with `GET /api/me` before it stores it, then reloads. The dashboard page adds pairing (`pairing`). |
| `WebSocketStatus.tsx` | Connection dot or label from `useConnectionState()`. |

## Canvas

| Component | Role |
|---|---|
| `FlowCanvas.tsx` | The `@xyflow/react` canvas for one flow: converts `flow.nodes`/`connections` to canvas nodes and edges (`flowNodeToCanvasNode`, `connectionToEdge`), merges store updates without disturbing a drag or the selection (`mergeCanvasNodes`), handles palette drop, connect, Delete/Backspace (its own, behind `lib/keyboard`'s guard), Ctrl+A, arrow-key nudge, zoom, node and pane context menus (`ContextMenu`), double-click quick add (`QuickAdd`) and dropping a node onto a wire (`edgeIdAt` plus `insertNodeOnEdge`/`spliceNodeIntoEdge`). Groups: `groupsToCanvasNodes` (outer frames first, `zIndex` -1, `elevateNodesOnSelect` off so a selected frame never covers its nodes); dragging a frame drags its contents (`groupContents`) and commits `moveGroup`; deleting a frame ungroups; group context menu (edit, ungroup); node menu adds group selection, create subflow from selection and, on an instance, edit subflow (`onEditSubflow`). Pseudo nodes are not deletable and have no tray or menu. Node type map: `default: NodeComponent`, `inject: InjectNode`, `debug: DebugNode`, `gr-group: GroupNode`. |
| `GroupNode.tsx` | Group frame (`gr-group` canvas type, id `group:<id>`, drawn behind the nodes; style fill and stroke from the group, else tokens). |
| `canvasTypes.ts` | `CanvasNodeData` (`label`, `node`, `metadata`, `outputs`, `flowId`) and `CanvasNode`. |
| `NodeShell.tsx` | Visual shell of a node: category color through `--node-color`, icon well, label, optional control, Node-RED style status line; geometry lives in the `.gr-node*` CSS rules. |
| `NodeHandles.tsx` | Input and output handles from `outputs`, evenly spaced, labels for multi-output nodes (`port-label`). When the set of ports changes (`portLayoutKey`) it has xyflow measure the node again, since the node keeps its size and xyflow would keep the old handle positions. |
| `NodeComponent.tsx` | Generic node: `NodeShell` plus `NodeHandles`, and for endpoints `EndpointLock`. |
| `EndpointLock.tsx` | Lock on a node whose schema has `auth` selecting an `http-auth` node: closed with a profile that asks who is calling, open otherwise. |
| `InjectNode.tsx` | Inject node whose icon well is the trigger button (sends `message:send` through `wsClient`); off in a subflow, a toast when the flow is stopped or the server unreachable. |
| `DebugNode.tsx` | Debug node rendering; no interactive control. |
| `CategoryIcon.tsx` | `CategoryIcon` and `NodeIcon` (icon by name from `icons.ts`, category fallback). |
| `icons.ts` | The Lucide icon vocabulary a node type can name in `NodeMetadata.icon`; only listed icons ship. |
| `ContextMenu.tsx` | Positioned menu (`context-menu`, items `context-<id>`). |
| `QuickAdd.tsx` | Search popover on canvas double-click or from the button of an empty canvas; offers `placeableTypes` (`quick-add`, `quick-add-<type>`). |

## Palette, tray, dialogs

| Component | Role |
|---|---|
| `NodePalette.tsx` | Left palette grouped by category, search (`/` focuses it), collapsed categories remembered in `localStorage`; `filterNodeTypes`; items are `palette-node-<type>`; a click or Enter adds the node to the visible canvas (`editorStore.requestAdd`), dragging places it. Shows `placeableTypes` (no pseudo nodes, no subflow that would contain the open one); with `subflowActions` it shows "new subflow" (`palette-new-subflow`) and per subflow edit and delete (`palette-edit-<id>`, `palette-delete-<id>`). |
| `SubflowBar.tsx` | Bar above the canvas while a subflow is open: back, name, input checkbox, outputs -/+ (`subflow-*` test ids), properties toggle. |
| `SubflowPropertiesTray.tsx`, `GroupEditTray.tsx` | Trays for a subflow's description, category, color and env defaults, and a group's name and env (Done applies; group tray can ungroup). Both use `SideTray.tsx` (shell) and `EnvFields.tsx` (env list through the schema `list` widget). |
| `NodeEditTray.tsx` | Slide-in tray for `editorStore.configNodeId` with tabs `properties` and `help` (the type's help, then the node's notes), the *Enabled* switch next to the name; renders `PropertyFields` from `configSchema`, validates on every change (`validateConfig`), Done (`config-done`) only while valid; `onSave(patch: NodePatch)` (`NodePatch` from `lib/flowDocument`). For a subflow instance `onEditSubflow` adds a link to the definition; the env overrides come from the instance type's schema. |
| `ExportModal.tsx` | Download as Go-RED JSON or Node-RED `flows.json` (`api.exportFlow`). |
| `ImportModal.tsx` | File picker with preview (our own button over a hidden file input; `previewNodeRed` lists unsupported types against `nodeTypesStore`); for a Node-RED export a second picker for `flows_cred.json` and the `credentialSecret` (sent together as one body by `api.importFlow`), then `flowStore.importFlow`, which also refreshes the flow list (and the subflows when the file had any; a file with only subflows opens no flow). |
| `Dialog.tsx` | Modal frame (title, body, footer) for the dialogs. Escape and a click outside close it unless `dirty`; `size="full"` uses the whole window; `SideTray` and `NodeEditTray` do the same with Escape (`hooks/useEscape.ts`). |
| `SearchDialog.tsx` | Search over all flows (Ctrl+Shift+F); picking a hit goes through `editorStore.requestReveal`, which `FlowCanvas` serves once the flow is drawn. |
| `ChangesDialog.tsx`, `FlowDiffView.tsx` | What a deploy would change (`lib/flowDiff` over `GET /api/flows/{id}/deployed`); a flow that does not run is compared with nothing. |
| `DeploysDialog.tsx` | Earlier deploys of the open flow, compared with what runs, and going back to one (`flowStore.rollback`). |
| `ParametersDialog.tsx` | Parameters of this server: edits all of them and saves at once, offers names flows miss, restarts flows with old values. |
| `ConflictDialog.tsx` | What this tab and somebody else changed differently (`flowStore.conflict`), as `project/ConflictCard`s. No way around a decision. |
| `FlowDiffCanvas.tsx`, `DiffChange.tsx` | Read-only drawing of two versions over each other (`buildDiffModel` over `lib/flowDiff`), with previous/next change; its property changes and those of `FlowDiffView` are `NodeChanges`. |
| `LibraryDialog.tsx`, `TextLibrary.tsx` | Library of flow parts, and the load/save buttons for function code and templates in the tray (`libraryStore`). |
| `AuditDialog.tsx` | Who did what: filters, export; `lib/audit.ts` puts the saves of one sitting into one row. |
| `DevicesDialog.tsx` | Paired devices: approve one by its code, change name and rights, revoke. |
| `FleetDialog.tsx` | Several servers (`fleet-dialog`): those that report to this one (search by name and label, code for a new one, remove) and the hub of this one (join, state, leave). Reads again every 5 s; `ERRORS` and `PROBLEMS` are the codes of the server that have a text. |
| `UsersDialog.tsx`, `DashboardRights.tsx` | Users with their rights, and the areas of the flows (administrators); `lib/users.ts` has the texts. |
| `PasswordDialog.tsx` | A new password of one's own. |
| `project/ProjectDialog.tsx` | The project (`projectStore`), opened from the main menu or the status bar: `ProjectToolbar` on top, `VersionList` on the left, on the right the current state (save a version, of everything or of the checked entries) or what a version changed. Restores single flows, subflows and dashboards; that saves the current state as a version first and asks before it publishes a dashboard or drops nodes with secrets. |
| `project/useProjectActions.ts` | The operations with their questions, toasts and errors. An operation that needs everything in a version, or stops running flows, asks once in `LeavePrompt`; a merge waits for `MergeView` through the store's `Decide` callback. |
| `project/ProjectToolbar.tsx`, `BranchMenu.tsx`, `RemoteForm.tsx`, `BranchHere.tsx` | Branches (switch, create, merge, delete), the synchronize button, and the connection to the Git server. |
| `project/MergeView.tsx`, `ConflictCard.tsx`, `StopWarning.tsx` | What a merge, revert, pick or reset does: a card per conflict (two sides to choose from, texts also to edit), everything that changes, the running flows it stops. Nothing is sent before the last button. Places and values are named by `lib/project`. |
| `project/ChangeList.tsx`, `FlowComparison.tsx` | The entries that differ (`lib/versionDiff`), a flow opened as list or canvas (`FlowDiffCanvas`, loaded when first shown). Points that differ are only listed. |
| `project/ProjectStatusButton.tsx` | Branch, unsaved changes and versions to send or fetch in the status bar (`project-status`). |
| `PointSettings.tsx` | Settings of the data point a `point` node writes or a `command` node listens to; the tray saves them on Done, without a deploy. |
| `PointControlSettings.tsx` | How the point is operated (switch, button, slider, selection); sets the kind the control needs (then `PointSettings` hides the kind) and suggests a control for a `command` node. |
| `SchedulePreview.tsx` | Next times of an inject node in the tray; a schedule the server refuses blocks Done. |
| `ShortcutHelp.tsx` | Keyboard reference opened with `?` or from the main menu (`shortcut-help`). |
| `JsonTree.tsx` | Collapsible JSON view of debug entries, context values and failed messages; a `BufferView` in it opens as a hex dump. |
| `HexDump.tsx` | Bytes as offset, hexadecimal and ASCII, and the helpers for `BufferView`. |

## `config/` (edit-tray widgets)

- `types.ts`: `WidgetProps` (`id`, `property`, `value`, `onChange`, `error`,
  `context`, `setInvalid`), `WidgetContext`, shared input class names.
- `widgets.tsx`: one component per `Widget` and `widgetRegistry` (`text`,
  `textarea`, `number`, `boolean`, `select`, `typedInput`, `code`, `list`,
  `keyValue`, `credential`, `duration`, `json`, `stringList`, `nodeSelect`,
  `time`, `weekdays`, `dashboard`, `point`).
  `credential` never shows a stored secret: the server sends it as
  `SECRET_PLACEHOLDER` (`"__PWRD__"`), the field stays empty with the
  *stored* hint and the marker goes back unchanged until the user types.
- `PropertyFields.tsx`: renders a schema's resolved, grouped, visible
  properties with their widgets and errors (`field-<id>`, `field-error`).
- `ParameterField.tsx`: a value taken from a parameter, `${NAME}`. `Field` in
  `PropertyFields.tsx` shows it instead of the widget; which widgets offer it is
  `takesParameter` in `schema/properties.ts`.
- `ExploreField.tsx`, `ExploreDialog.tsx`: the button *Find…* below a property with
  `explore` and its dialogs: a tree of items to pick from, or the certificates of both
  sides (`explore-<id>`, `explore-dialog`, `explore-item-<id>`, `explore-accept`).
- `ListWidget.tsx`: arrays of sub-schemas (`list-<id>`, `list-add-<id>`,
  `list-item-<id>-<index>`). `TypedInputWidget.tsx`: Node-RED style
  `{ type, value }` input. `CodeEditor.tsx`: CodeMirror 6 with `javascript`,
  `json`, `mustache`, `text` (`code-editor`).

Adding a widget: extend `Widget` in `schema/properties.ts`, add the component
and registry entry here, mirror the constant in `internal/registry/schema.go`, cover it
in `test/editTray.test.tsx` and show it in `pages/StyleGuide.tsx`.

## Conventions

- Props interfaces are exported next to the component (`HeaderProps`,
  `NodeEditTrayProps`, ...). Store-bound components take at most ids.
- Text through `useTranslation()`; every new key goes into `i18n/en.ts` and
  `i18n/de.ts`.
- Caught errors become text through `errorMessage` (`utils/errors.ts`);
  components never call `utils/api` for a write (only `ExportModal`
  downloads through `api.exportFlow`).
- Colors only through the semantic utilities (`bg-panel`, `text-muted`,
  `border-line`, `bg-accent`, `bg-cat-*`) so both themes work without
  per-component code.
- Dialogs use `role="dialog"` with an `aria-label`, menus `role="menu"` and
  `menuitem`, tabs `role="tab"` with `aria-selected`; the e2e suite selects
  by these roles and by `data-testid`. Keep both when refactoring. Overlays
  that cover the editor (import, export, shortcut help, sign-in) also carry
  `aria-modal="true"`, which switches the editor's keys off
  (`lib/keyboard.ts`); a new modal needs it too.
- Node help and descriptions are Markdown rendered by `utils/markdown.ts`
  (DOMPurify); never put unsanitized input into `dangerouslySetInnerHTML`.
- Canvas behavior that does not need the DOM lives in exported pure helpers
  (`flowNodeToCanvasNode`, `mergeCanvasNodes`, `lostPorts`,
  `portLayoutKey`, `filterNodeTypes`, `previewNodeRed`, `settingsRows`,
  ...) so it can be unit-tested; the rest is covered by the e2e suite.
- Component tests: `test/components.test.tsx`, `test/editTray.test.tsx`,
  `test/debugPanel.test.tsx`, `test/flowCanvas.test.tsx`, `test/auth.test.tsx`, `test/subflows.test.tsx`.

## How a node gets on screen

1. `FlowEditor` selects the flow and loads the catalogue; `useFlowStore`
   holds `flow.nodes` (a record keyed by id), `useNodeTypesStore` the
   `nodeTypes`.
2. `FlowCanvas` builds a `NodeRegistry` (type to `NodeMetadata`) and maps
   each `FlowNode` through `flowNodeToCanvasNode`, which resolves the label,
   the metadata and the current output ports (`schema/ports.outputPortsFor`,
   so a switch with three rules shows three handles).
3. xyflow renders the node with the component from the type map
   (`NodeComponent`, `InjectNode` or `DebugNode`), each of which reads its
   runtime status with `selectNodeStatus` and composes `NodeShell` (look,
   status line) and `NodeHandles`.
4. Store updates (autosave results, server events) are folded in with
   `mergeCanvasNodes`, which keeps the on-screen position of a node being
   dragged and the current selection.
5. Selection goes to `editorStore.selectedNodeIds`; a double-click sets
   `configNodeId`, which opens `NodeEditTray`; its `onSave` calls
   `updateNode`, and the cycle starts again from the store.

Runtime data (status, counters, debug entries) never lives on the canvas
node; components read it per node with `selectNodeStatus`/`selectNodeMetrics`
so a status event re-renders one node, not the canvas.
