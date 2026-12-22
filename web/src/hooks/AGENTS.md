# web/src/hooks

Three hooks exist: `useConnectionState`, `useEditorShortcuts` and `useEscape`. Application
state does not live in hooks; it lives in the Zustand stores under
`src/store/`. Hooks here only bind browser or connection concerns to React.
There is no barrel file; import each hook from its module.

## `useConnectionState.ts`

```ts
export function useConnectionState(): ConnectionState; // { connected, connecting, error, attempts }
```

- The state of the singleton `wsClient` (`src/lib/wsClient.ts`) through
  `useSyncExternalStore(wsClient.onStateChange, wsClient.getState)`; the
  component re-renders on every change, `attempts` included.
- It neither opens nor closes the socket. `store/bindServerEvents.ts`
  (mounted once by `App.tsx`) calls `wsClient.connect()` and routes every
  server event into the stores; no component subscribes to WebSocket
  messages itself.
- Its one user is `components/WebSocketStatus.tsx`. One-off sends go
  through `wsClient` directly (the inject button sends `message:send`).

## `useEditorShortcuts.ts`

```ts
export interface EditorShortcutHandlers {
  undo: () => void;
  redo: () => void;
  deploy?: () => void;
  exportFlow?: () => void;
  help?: () => void;
  copy?: () => void;
  paste?: () => void;
  duplicate?: () => void;
}

export function useEditorShortcuts(handlers: EditorShortcutHandlers): void;
```

A `keydown` listener on `window` for the editor page: Ctrl/Cmd+Z undo,
Ctrl/Cmd+Shift+Z and Ctrl/Cmd+Y redo, Ctrl/Cmd+S deploy, Ctrl/Cmd+E export,
Ctrl/Cmd+C, V and D copy, paste and duplicate, `?` help. Everything is
ignored when `editorKeysBlocked` (`src/lib/keyboard.ts`) says so: the
target is an input, textarea, select or contenteditable (form fields keep
the browser's own clipboard), focus is inside a dialog such as the edit
tray, or a modal dialog (`aria-modal="true"`) is open. Optional
handlers that are absent leave the browser default in place. Mounted once by
`FlowEditor` with handlers that call `flowStore` and `store/editorActions`.

Keys handled elsewhere: arrows (nudge), Ctrl/Cmd+A (select all), zoom and
Delete/Backspace in `components/FlowCanvas.tsx` (behind the same guard;
xyflow's own delete key is off); `/` and Ctrl/Cmd+F (focus search) in
`components/NodePalette.tsx` (not while in a dialog); Escape in `useEscape` (dialogs and trays) and
in the menus themselves.

## `useEscape.ts`

```ts
export function useEscape(onEscape: () => void, active?: boolean): void;
```

Escape for dialogs and trays: only the newest open one gets it, and not
while a menu is open or a widget used the key (`defaultPrevented`). Callers
with changed fields ignore it, so Escape never throws input away; a handler
that does nothing blocks it for everything underneath (`ConflictDialog`).

## Adding a hook

- Only for browser and React glue: listeners, media queries, external
  stores. Data and editing logic go into `src/store/` or `src/lib/` so they
  are testable without React and reachable from non-component code
  (`editorActions` is called from menus, shortcuts and the header alike).
- Name it `useX.ts`, return stable callbacks (`useCallback`/`useMemo`) and
  remove every listener in the effect cleanup.
- Test the underlying logic as a plain module (the WebSocket client is
  tested in `test/wsClient.test.ts` without React); use `renderHook` from
  `@testing-library/react` only for React-specific behavior.

## Notes on the client underneath

- `wsClient.subscribe('*', cb)` receives every message (the `*` member of
  `MessageType`); typed listeners run first.
- Connection state changes are pushed through `onStateChange`;
  `useConnectionState` returns the same object `wsClient.getState()`
  returns.
