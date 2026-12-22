# web/src/types

Five files. The wire format is generated from Go; the other files only
re-export it under the names the editor uses, plus one UI-only alias.
There is no `index.ts`; import the file you need.

| File | Content |
|---|---|
| `generated.ts` | Generated, never edited by hand. `MessageType`, `FlowStatus`, `Position`, `Node`, `Connection`, `FlowConfig`, `Flow`, `FlowSummary`, `FlowCreateRequest`, `FlowUpdateRequest`, `DeployResponse`, `ErrorResponse`, `FlowStatusEvent`, `NodeStatus`, `NodeStatusEvent`, `DebugMessage`, `NodeMetrics`, `FlowMetricsEvent`, `FlowSnapshot`, `SubscribeRequest`, `Port`, `Option`, `TypedInputOptions`, `Condition`, `Property`, `Schema`, `OutputsFrom`, `NodeMetadata`, `WebSocketMessage`. |
| `flow.ts` | Re-exports `Flow`, `Node as FlowNode`, `Connection as NodeConnection`. Hand-written: `NodeRegistry = Record<string, NodeMetadata>` (type name to metadata, used by `FlowCanvas`). |
| `node.ts` | Re-exports `NodeMetadata`, `Port`. |
| `message.ts` | Re-exports `WebSocketMessage`, `MessageType as WebSocketMessageType`. |
| `api.ts` | Re-exports what the REST client uses: `Flow`, `FlowSummary`, `FlowCreateRequest`, `FlowUpdateRequest`, `DeployResponse`, `NodeMetadata`. |

The domain files re-export only what is imported somewhere; add a
re-export when a module needs it, and drop it when the last import goes.
The import result types (`ImportResult`, `ImportedFlow`) are still
hand-written in `utils/api.ts`: `POST /api/flows/import` answers with a map
built in `cmd/go-red/main.go`, and `internal/dto` has no struct for it yet.

## Where `generated.ts` comes from

`internal/dto/flow.go` carries
`//go:generate go run ../../cmd/gentypes -out ../../web/src/types/generated.ts`.
`cmd/gentypes` reads the exported structs of `internal/dto`,
`internal/registry` (`NodeMetadata`, `Port`, `Property`, `Schema`, ...) and
`cmd/go-red/websocket` (`WebSocketMessage`, the `MessageType` union from
`AllMessageTypes`) and writes TypeScript. `make generate-types` runs it;
`make check-types` (CI) fails when the committed file is stale. ESLint
ignores the file.

Consequences:

- A backend shape is described once, in Go. A hand-written TypeScript
  interface that mirrors a Go struct is a regression; re-export from
  `generated.ts` instead, renaming where the old name is established, as
  `flow.ts` does for `FlowNode` and `NodeConnection`.
- `Node.config` is `Record<string, any>`; the frontend cannot narrow them further than the
  Go side does. Node configuration is typed at runtime by the node type's
  `configSchema` (`src/schema/`).
- Optional Go fields (`omitempty`) become optional TypeScript properties.
  Check `generated.ts` instead of assuming a field is always present
  (`Node.name`, `Connection.sourcePort` and `targetPort` are optional).
- The `FlowStatus` union is `draft | running | error`; the engine's own status names are translated in
  `internal/dto` and never reach the editor.

## Changing an interface (required steps)

Run these whenever you touch `internal/dto/**`,
`internal/registry/registry.go` (`NodeMetadata`, `Port`, `Property`,
`Schema`), `cmd/go-red/websocket/hub.go` (`WebSocketMessage`,
`MessageType`) or anything in this directory:

1. `go build ./... && go vet ./...`
2. `go generate ./internal/dto/...` (or `make generate-types`)
3. `git diff --exit-code -- web/src/types/generated.ts`. A diff means the
   file was stale or hand-edited: commit the regenerated file, never patch it.
4. `cd web && npm run typecheck`. Fix every call site in the same change.
5. `cd web && npx vitest run`. The store, canvas and edit tray tests build
   typed fixtures and must still pass.
6. If REST or WebSocket payloads changed: start the server and the dev
   editor once and exercise the affected path (create, deploy, inject), and
   update `docs/PROTOCOL.md`.

A new wire shape (struct field, enum value, message type) that does not go
through `internal/dto`, `internal/registry` or `cmd/go-red/websocket` and
show up in `generated.ts` is not allowed.

## Type checks and runtime checks

There is no dedicated type test; `npm run typecheck` over the stores,
components and the typed fixtures in `src/test/` stops compiling when
`generated.ts` drifts. There are no runtime type guards in this directory;
WebSocket payloads are checked field by field in `store/bindServerEvents.ts`
before they reach a store, and `schema/validate.ts` validates node
configuration against its schema.

## Using the types

- Import wire types through the domain files (`../types/flow`,
  `../types/node`, `../types/message`, `../types/api`) or, for event
  payloads and schema types that have no alias, directly from
  `../types/generated` (as `store/runtimeStore.ts` does for `NodeStatus`,
  `DebugMessage`, `NodeMetrics`, `FlowSnapshot`, and `store/flowStore.ts`
  for `FlowStatusEvent`). Both are fine; do not duplicate a type to avoid
  the import.
- `Flow.nodes` is a `Record<string, Node>` keyed by node id and
  `Flow.connections` a `Connection[]`; `FlowSummary` (from `GET /api/flows`)
  carries `nodeCount` instead of the nodes. `Flow.order` drives the tab order.
- `WebSocketMessageType` is the `MessageType` union from `hub.go`; adding a
  message type means adding the Go constant, not a string here.
