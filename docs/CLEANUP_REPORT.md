# Phase 0: Bereinigung und stabile Basis – Bericht

Stand: Entwurf, wird während der Arbeit auf `claude/cleanup-stable-base` fortgeschrieben.
Basis: `a05a448`. Zugehöriger Plan: `docs/NODE_RED_PARITY_PLAN.md`, Phase 0.

Ausgangslage: `make check` war vor Beginn grün (gofmt, vet, Race-Tests, generierte Typen,
Web-Typecheck/Lint/Vitest/Build). Die Befunde unten sind also keine Build-Fehler, sondern
Strukturprobleme, die die Phasen 1–8 tragen müssen.

---

## 1. Befunde

### 1.1 Node-Modell (`internal/registry`) – trägt die kommenden Phasen nicht

| # | Befund | Folge |
|---|---|---|
| N1 | `NodeExecutor.Execute(ctx interface{}, input) (map, error)`: synchron, genau eine Ausgabe, `ctx` untypisiert | Kein `node.send` (asynchron, mehrfach), kein Function-Node mit mehreren Ausgängen, kein `done` |
| N2 | `MultiOutputExecutor.ExecuteMulti` liefert höchstens **eine** Nachricht pro Port | `split`, `sortnode`, `filein` umgehen das, indem sie sich selbst über `SubmitToNode(eigeneID, …)` Nachrichten schicken |
| N3 | Asynchrones Senden nur über `EmittingNode.Start(ctx, emit)` mit einem einzigen Ausgang | `delay`/`batch` brauchen dafür eine Goroutine, die bei jedem Node mitläuft |
| N4 | `delay` im Modus *delay* blockiert einen Ausführungs-Slot für die gesamte Wartezeit und läuft in das Ausführungs-Timeout (`DefaultTimeout` 30 s) | Ein Delay über 30 s scheitert immer – ein echter Fehler, der aus dem synchronen Modell folgt |
| N5 | `GetConfig` ist Teil des Interfaces, wird in Produktion nie aufgerufen; `Validate` wird doppelt aufgerufen (Nodes rufen es selbst in `SetConfig`, `InitializeNode` danach noch einmal) | 47 Nodes pflegen toten Code |
| N6 | `NodeRuntime` wird pro **Ausführung** neu gebaut (eine Allokation pro Nachricht) und kennt weder Node-Kontext noch `env` | Grundlage für Function-Node (`context`, `env.get`) fehlt |
| N7 | `ContextStore` ist ein konkreter Typ (Map + Mutex) | Kein Platz für persistente oder benannte Stores (Phase 3) ohne Umbau aller Aufrufer |

### 1.2 Engine (`internal/engine`)

| # | Befund | Folge |
|---|---|---|
| E1 | Routing über `Message.Path`: jede Nachricht trägt die Liste **aller** besuchten Nodes; das Ziel ergibt sich aus dem letzten Eintrag | Pfad wächst in Schleifen unbegrenzt (Speicher), jede Weitergabe kopiert ihn |
| E2 | `findTargetNodes` durchsucht pro Nachricht alle Verbindungen des Flows | O(Verbindungen) pro Nachricht statt einer vorberechneten Verdrahtung |
| E3 | Fan-out kopiert die Nachricht nur flach (`cloneMap`) und läuft dann parallel | Verschachtelte Objekte werden von nebenläufigen Nodes gemeinsam benutzt (Datenrennen möglich) |
| E4 | Routing kennt nur Node-IDs eines flachen Flows, keine Instanzen | Subflows (verschachtelte Instanzen) und flowübergreifendes Routing haben keinen Andockpunkt |
| E5 | `engine.go` mit 1279 Zeilen mischt Definitionsverwaltung, Laufzeit, Dispatch und Message-Log | schwer zu ändern, Grenzen zwischen Definition und Instanz nur per Kommentar |
| E6 | Toter Code: `Flow.AddNode/RemoveNode/AddConnection/RemoveConnection/Get*Connections`, `Message.SetMetadata/GetMetadata`, `NewMessage`, `GetFlowContext`, `GetFlowStatus`, `GetStateManager`, `SubmitMessage`, `FlowStatusDeploying/Undeploying` – nur von Tests benutzt | Scheinbare API, die niemand trägt |
| E7 | `FlowConfig.Timeout`, `FlowConfig.RetryPolicy`, `Flow.Version`, `EngineConfig.MaxRetries/RetryBackoff`: auf der Platte und im Protokoll, aber von nichts gelesen | Irreführende Felder im Wire-Format |
| E8 | Message-Log (`GET /api/messages`, `-message-log`) speichert `engine.Message` mit `Path`; vom Editor nicht benutzt | Bindet die Engine an das Pfad-Modell |

### 1.3 Persistenz (`internal/state`)

| # | Befund |
|---|---|
| P1 | `engine.StateManager`/`FileStateManager` heißen allgemein, speichern aber nur Flows; Credentials und Kontext brauchen eigene Stores neben dem Flow-Store |
| P2 | Hilfen für atomares Schreiben und das Verzeichnislayout stecken in `manager.go` und sind nicht wiederverwendbar |

### 1.4 Frontend (`web/src`)

| # | Befund |
|---|---|
| F1 | Handgeschriebene, ungenutzte Typen in `types/flow.ts`, `node.ts`, `message.ts`, `api.ts` (`FlowMetadata`, `NodeCategory`, `NodeTypeDefinition`, `PaginatedResponse`, `StatsResponse`, …) |
| F2 | (wird ergänzt: Store-Schnitt, Duplikate) |

### 1.5 Dokumente

| Dokument | Befund | Entscheidung |
|---|---|---|
| `docs/IMPLEMENTATION_PLAN.md` | Ursprünglicher Plan (Go-Plugin-Loader, CLI, Wochen-Schätzungen); nichts davon beschreibt den Code | gelöscht |
| `docs/FRONTEND_NODE_RED_REDESIGN.md` | Umgesetzter Plan; nennt Komponenten, die es nicht mehr gibt (`MessageLogPanel.tsx`) | gelöscht (Inhalt steht in `web/AGENTS.md` und Git-Historie) |
| `docs/NODE_PALETTE_PLAN.md` | Umgesetzt (47 Nodes); begründet, warum `link call`/`unknown` fehlen | als historisch markiert |
| `docs/NEXT_LEVEL_PLAN.md` | Umgesetzte Phasen 0–7 | als historisch markiert |

---

## 2. Entscheidungen

(wird mit jedem Umbau ergänzt)

## 3. Bewusst unverändert

(wird ergänzt)

## 4. Offene Punkte für die folgenden Phasen

(wird ergänzt)
