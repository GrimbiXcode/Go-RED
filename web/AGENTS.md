# web/ — the Go-RED editor

React 18 + TypeScript single-page app, built with Vite, that talks to the Go
server over `/api/*` (REST) and `/ws` (WebSocket). This file covers the
package as a whole: stack, build, scripts and how the app is wired. The
directories under `src/` have their own `AGENTS.md` (`src/`,
`src/components/`, `src/hooks/`, `src/types/`, `src/test/`). Everything
below was read from the code; where the code and a doc disagree, the code
wins and the doc needs a fix.

## Stack

| Concern | Used | Where |
|---|---|---|
| UI | React 18, react-router-dom 6 (`/`, `/flow/:flowId`, `/subflow/:subflowId`, `/styleguide`) | `src/App.tsx`, `src/index.tsx` |
| Canvas | `@xyflow/react` 12 | `src/components/FlowCanvas.tsx` |
| State | Zustand 4 stores | `src/store/` |
| Styling | Tailwind 3 with design tokens as CSS variables | `src/styles/tailwind.css`, `tailwind.config.js` |
| Text | i18next + react-i18next, English and German | `src/i18n/en.ts`, `src/i18n/de.ts` |
| Code fields | CodeMirror 6 (javascript, json) | `src/components/config/CodeEditor.tsx` |
| Icons | lucide-react, chosen by name | `src/components/icons.ts` |
| Auto-layout | `@dagrejs/dagre` | `src/lib/layout.ts` |
| Markdown | own subset renderer sanitized with DOMPurify | `src/utils/markdown.ts` |
| Fonts | Inter Variable, JetBrains Mono (`@fontsource`) | imported in `tailwind.css` |
| Unit tests | Vitest 1, Testing Library, jsdom | `src/test/` |
| E2E | Playwright against the real Go server | `e2e/`, `playwright.config.ts` |

`web/go.mod` exists only so Go tooling treats this directory as a separate
module and ignores it.

## Layout

```
src/
  App.tsx, index.tsx     routes, bindServerEvents(), theme and i18n bootstrap
  components/            editor UI (components/AGENTS.md)
  components/config/     edit-tray widgets
  dashboard/             the dashboard page (/d/<id>), an entry of its own (dashboard.html)
  hooks/                 useConnectionState, useEditorShortcuts
  i18n/                  en.ts, de.ts, index.ts (detectLanguage, setLanguage)
  lib/                   auth, clipboard, flowDocument (pure edits, groups), keyboard, layout, subflows, theme, wsClient
  pages/StyleGuide.tsx   living style guide at /styleguide
  schema/                node config schema -> widgets, defaults, validation, ports
  store/                 Zustand stores, autosave, history, bindServerEvents, editorActions
  styles/                tailwind.css (tokens), reactflow-overrides.css
  test/                  Vitest tests and setup.ts
  types/                 generated.ts (from Go) plus hand-written UI types
  utils/                 api.ts (REST client), fleetWatch.ts (socket for the log and debug output of a server in the fleet), errors.ts, id.ts, markdown.ts, nodeCategories.ts
e2e/                     Playwright suites (editor.spec.ts, subflows.spec.ts, auth.spec.ts, oidc.spec.ts with the provider oidcProvider.ts, setup.spec.ts, users.spec.ts and fleet.spec.ts (start their own servers), dashboard.spec.ts, messages.spec.ts, project.spec.ts; fixtures/)
```

## Scripts (`package.json`)

| Script | Does |
|---|---|
| `npm run dev` | Vite on :5173, proxying `/api` and `/ws` to `localhost:8080` (start the Go server separately) |
| `npm run build` | production build into `../internal/webui/dist`, which the Go binary embeds |
| `npm run preview` | serve that build locally |
| `npm run lint` | ESLint with zero warnings allowed (`eslint.config.js`) |
| `npm run typecheck` | `tsc --noEmit` (strict, `noUnusedLocals`, `noUnusedParameters`) |
| `npm test` | Vitest in watch mode (`npx vitest run` for a single pass) |
| `npm run test:coverage` | Vitest with v8 coverage |
| `npm run e2e` | Playwright; expects a fresh `npm run build` |
| `npm run e2e:full` | build, then Playwright |

`make build-web`, `make build-all`, `make test-frontend`, `make e2e` and
`make generate-types` in the repository root wrap the same commands, and
run `npm ci` first whenever `package-lock.json` is newer than `node_modules`.

ESLint rules to know: `no-console` (only `warn` and `error` allowed),
`@typescript-eslint/no-explicit-any` off, unused vars must start with `_`,
`src/types/generated.ts` is ignored.

## How the app is wired

- `index.tsx` calls `initTheme()`, imports `./i18n` and the stylesheet, and
  renders `<App/>` in a `BrowserRouter`. `index.html` applies the stored
  theme (`localStorage` key `go-red.theme`) before the first paint.
- `App.tsx` runs `bindServerEvents()` once and mounts `FlowEditor`,
  `ToastHost` and `SignIn`.
- REST (`src/utils/api.ts`): `fetchFlows`, `fetchFlow`, `createFlow`,
  `updateFlow`, `deleteFlow`, `deployFlow`, `undeployFlow`, `getNodes`,
  `exportFlow` (triggers a download), `importFlow(file)`, and the subflow
  calls `fetchSubflows`, `fetchSubflow`, `createSubflow`, `updateSubflow`,
  `deleteSubflow`. Only the stores
  call it, except `ExportModal`, which downloads with `exportFlow`. Every
  call sends `authHeaders()`; a 401 calls `authRequired()`; a non-2xx
  response throws an `Error` with the server's `error` text.
  `VITE_API_BASE_URL` overrides the `/api` base.
- WebSocket (`src/lib/wsClient.ts`): one module-level `WebSocketClient` per
  tab. It reconnects with exponential backoff (1 s to 30 s), queues sends
  until the socket is open (5 s timeout) and offers the `gored` subprotocol
  plus `gored.token.<token>` when a token is stored. It carries server events
  and read-only queries only; every flow change goes through REST.
- Stores (`src/store/`): `flowStore` (flow list, the open flow or subflow
  as an undoable working copy, import, deploy and deploy-all),
  `subflowStore` (the subflow definitions), `sharedStore` (the config nodes
  of all flows, saved at once), `nodeTypesStore` (the node type
  catalogue: the server's types plus one synthetic type per subflow), `editorStore` (UI state),
  `runtimeStore` (server-owned node status, metrics, debug log),
  `notificationStore` (toasts). The edits on the open flow are pure
  functions in `src/lib/flowDocument.ts`; `store/autosave.ts` debounces
  the `PUT /api/flows/{id}` and tracks the save in flight.
  `bindServerEvents.ts` routes WebSocket events into the stores and keeps
  the runtime subscription on the open flow. `editorActions.ts` holds
  copy/paste/duplicate/align/distribute/auto-layout. There are no barrel
  `index.ts` files; import each module by its path.
- Auth (`src/lib/auth.ts`, `components/TokenPrompt.tsx`): the token is kept
  in `localStorage` (`go-red.token`, with `go-red.user` after a user login);
  after a 401 the prompt asks `GET /auth/login` how to log in: user name and
  password (`POST /auth/token`, client `node-red-editor`) when the server
  has users, the static token otherwise (with users, a link switches), checks
  a token before it keeps it, and reloads the page once in. A sign-in provider is a button: the page
  comes back with `#signed-in`, and `finishSignIn` fetches the token before anything renders.
  `keepUnsaved` (`store/flowStore.ts`) carries unsaved edits over the reload. The main menu shows the
  user and signs out (`signOut`: `POST /auth/revoke`, then the provider if the answer names it). Vite proxies `/auth` like `/api`.
- Types (`src/types/`): `generated.ts` comes from
  `go generate ./internal/dto/...` and is never edited by hand; the other
  files re-export it and add UI-only types.

## Rules that apply everywhere under web/

- One write path: edits go through `useFlowStore` actions, never through
  direct `fetch` or `utils/api` calls from components or component state
  that outlives the interaction.
- Shared helpers exist once: `errorMessage` (`utils/errors.ts`) and
  `generateId` (`utils/id.ts`, UUIDs). Do not add local copies.
- User-visible strings come from `src/i18n` via `t('...')`, added to both
  `en.ts` and `de.ts`. No literals in components.
- Colors are the semantic Tailwind utilities (`bg-panel`, `text-muted`,
  `border-line`, `bg-accent`, `bg-cat-<category>`); no raw `gray-*` classes.
  Dark mode is `[data-theme="dark"]` on `<html>`, set by `src/lib/theme.ts`.
- HTML from data (node help, descriptions) goes through `renderMarkdown`,
  which sanitizes with DOMPurify.
- Elements the tests hook into carry `data-testid` (list in
  `src/test/AGENTS.md`); keep them when refactoring.
- Before pushing:
  `npm run lint && npm run typecheck && npx vitest run && npm run build`.
  After changing Go wire types: `go generate ./internal/dto/...` and commit
  `generated.ts` (CI fails on a stale file through `make check-types`).

## Reference

- `docs/PROTOCOL.md`: every REST route and WebSocket message.
- `docs/ARCHITECTURE.md`, section "Frontend Architecture (Web UI)".
- `docs/NEXT_LEVEL_PLAN.md`: the phases that produced the current shape.
