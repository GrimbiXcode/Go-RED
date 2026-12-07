# Phase 0: Bereinigung und stabile Basis – Bericht

Stand: 2026-12-07, abgeschlossen. Branch `claude/cleanup-stable-base`, Basis `a05a448`.
Zugehöriger Plan: `docs/NODE_RED_PARITY_PLAN.md`, Phase 0.

Ausgangslage: `make check` war vor Beginn grün. Die Befunde sind also keine
Build-Fehler, sondern Strukturprobleme, an denen die Phasen 1–8 (Function-Node
mit `node.send`, Subflows, Credentials, persistenter Kontext, flowübergreifendes
Routing) gescheitert wären oder nur mit Umgehungen gebaut werden könnten.

Kurzfassung der Entscheidungen:

1. **Node-API neu gebaut** (nachrichtenbasiert statt `Execute` mit Rückgabewert).
2. **Engine-Laufzeit neu gebaut** (Instanzen mit vorberechneter Verdrahtung statt
   Routing über einen wachsenden Nachrichtenpfad).
3. **Persistenz neu geschnitten** (`FlowStore` auf einem `DataDir`-Layout, gemeinsames
   atomares Schreiben, Platz für weitere Stores).
4. **Tote Felder, toter Code und veraltete Pläne entfernt**, Schema-Migration v3.
5. **Frontend**: Store-Schnitt und Bereinigung (siehe 2.5).
6. **README** gegen den Code neu geschrieben (Status, Lücken zu Node-RED, korrekte
   Vergleichstabelle; kein Schnellstart über noch nicht existierende Releases).

---

## 1. Befunde

### 1.1 Node-Modell (`internal/registry`)

| # | Befund | Folge |
|---|---|---|
| N1 | `NodeExecutor.Execute(ctx interface{}, input) (map, error)`: synchron, genau eine Ausgabe, `ctx` untypisiert | Kein `node.send` (asynchron, mehrfach), kein Function-Node mit mehreren Ausgängen, kein `done` |
| N2 | `MultiOutputExecutor.ExecuteMulti` lieferte höchstens **eine** Nachricht pro Port | `split`, `sortnode`, `filein`, `trigger` umgingen das, indem sie sich selbst über `SubmitToNode(eigeneID, …)` Nachrichten schickten |
| N3 | Asynchrones Senden nur über `EmittingNode.Start(ctx, emit)` mit einem einzigen Ausgang | `delay`/`batch` brauchten dafür eine mitlaufende Goroutine |
| N4 | `delay` blockierte im Modus *delay* einen Ausführungs-Slot für die ganze Wartezeit und lief in das Ausführungs-Timeout (30 s) | **Fehler**: Ein Delay über 30 s scheiterte immer |
| N5 | `GetConfig` war Teil des Interfaces und wurde in Produktion nie aufgerufen; `Validate` lief doppelt | 47 Nodes und vier `base`-Helfer pflegten toten Code |
| N6 | `NodeRuntime` wurde pro **Nachricht** neu gebaut und kannte weder Node-Kontext noch `env` | Grundlage für Function-Node (`context`, `env.get`) fehlte |
| N7 | `ContextStore` war ein konkreter Typ (Map + Mutex) | Kein Platz für persistente oder benannte Stores |
| N8 | Status als freier Text; die Engine riet die Farbe aus Schlüsselwörtern (`fillForStatus`) | Nicht Node-RED-kompatibel (`node.status({fill, shape, text})`) |

### 1.2 Engine (`internal/engine`)

| # | Befund | Folge |
|---|---|---|
| E1 | Routing über `Message.Path`: jede Nachricht trug die Liste **aller** besuchten Nodes; das Ziel ergab sich aus dem letzten Eintrag | Pfad wuchs in Schleifen unbegrenzt, jede Weitergabe kopierte ihn |
| E2 | `findTargetNodes` durchsuchte pro Nachricht alle Verbindungen des Flows | O(Verbindungen) pro Nachricht |
| E3 | Fan-out kopierte die Nachricht nur flach und lief dann parallel | **Fehler**: verschachtelte Objekte wurden von nebenläufigen Nodes gemeinsam benutzt (Datenrennen) |
| E4 | Routing kannte nur IDs eines flachen Flows | Kein Andockpunkt für Subflows und flowübergreifendes Routing |
| E5 | `engine.go` (1279 Zeilen) mischte Definitionsverwaltung, Laufzeit, Dispatch und Message-Log | Grenzen zwischen Definition und Instanz nur per Kommentar |
| E6 | Toter Code: `GetFlowContext`, `GetFlowStatus`, `GetStateManager`, `SubmitMessage`, `Message`-Typ und -Helfer, `Flow.Get*Connections`, Status `deploying`/`undeploying` | Scheinbare API |
| E7 | `FlowConfig.Timeout`, `FlowConfig.RetryPolicy`, `Flow.Version`, `EngineConfig.MaxRetries/RetryBackoff`: gespeichert und übertragen, nie gelesen | Irreführende Felder im Wire-Format |
| E8 | Message-Log (`GET /api/messages`, `-message-log`) speicherte Pfad-Nachrichten; vom Editor nicht benutzt | Band die Engine an das Pfad-Modell |
| E9 | `InjectMessage` schickte die Nutzlast *aus* dem Node heraus, der Kommentar im Inject-Node behauptete das Gegenteil | Unklare Semantik des Inject-Buttons |

### 1.3 Persistenz (`internal/state`)

| # | Befund |
|---|---|
| P1 | `engine.StateManager`/`FileStateManager` hießen allgemein, speicherten aber nur Flows; Credentials und Kontext hätten das Interface aufgebläht |
| P2 | Atomares Schreiben und Verzeichnislayout steckten privat im Flow-Code (fester Modus 0644, für Credentials ungeeignet) |

### 1.4 Frontend (`web/src`)

| # | Befund |
|---|---|
| F1 | Ungenutzte handgeschriebene Typen (`FlowMetadata`, `NodeCategory`, `PaginatedResponse`, …), ungenutzte Barrel-Dateien, ungenutzte Exporte, i18n-Schlüssel und Abhängigkeiten |
| F2 | `flowStore.ts` (656 Zeilen) vereinte Flow-Liste, Node-Typen, Dokument mit 13 Edit-Operationen, Autosave und Deploy |
| F3 | Duplikate: `errorMessage` fünfmal, zwei ID-Generatoren, „seit Deploy geändert“ dreifach unterschiedlich berechnet |
| F4 | Komponenten an Stores vorbei (Deploy-all, Import direkt über die API); lokale Kopie von `FlowStatusEvent` statt generiertem Typ |
| F5 | Tests: Echtzeit-`sleep`-Test, Fake-Timer ohne Rücksetzen, `types.test.ts` prüfte nur Objektliterale |

### 1.5 Tests und Dokumente

| # | Befund | Entscheidung |
|---|---|---|
| T1 | `flow_integration_test.go`: `log.Printf`-Ausgaben, feste `sleep`s, prüfte über den Message-Log | gelöscht; die Abläufe decken `runtime_test.go` und `phaseN_*_test.go` ab |
| T2 | `phase0_test.go` testete das alte Pfad-Routing mit Mocks des alten Interfaces | durch `runtime_test.go` + `mocks_test.go` ersetzt |
| T3 | Event-Subscriber-Tests warteten mit `sleep` auf die Subscription | `nodetest.Start` wartet auf `SignalReady` |
| D1 | `docs/IMPLEMENTATION_PLAN.md`: Ursprungsplan (Plugin-Loader, CLI), beschreibt keinen Code | gelöscht |
| D2 | `docs/FRONTEND_NODE_RED_REDESIGN.md`: umgesetzt, nennt nicht mehr existierende Komponenten | gelöscht |
| D3 | `docs/NODE_PALETTE_PLAN.md`, `docs/NEXT_LEVEL_PLAN.md`: umgesetzt; Code-Kommentare zitieren die Scope-Schnitte | als historisch markiert |
| D4 | `docs/NODE_DEVELOPMENT.md` beschrieb ein Interface mit `context.Context`, das es so nie gab, und JS-/Plugin-Nodes, die nicht existieren | neu geschrieben |

---

## 2. Entscheidungen und Umbauten

### 2.1 Node-API (Neubau) – `internal/registry/node.go`, `runtime.go`

```go
type Node interface { SetConfig(config map[string]any) error }
type InputNode interface { Node; Receive(ctx context.Context, msg Msg, out Output) error }
type Starter interface { Node; Start(ctx context.Context, out Output) error }
type Output interface { Send(port int, msg Msg) }
func Defer(ctx context.Context) func(error)
```

- **Senden** (`out.Send(port, msg)`) geht beliebig oft, auf jeden Port, aus jeder
  Goroutine, auch nach `Receive` (Timer, Callbacks) – genau das braucht `node.send` im
  Function-Node, `link call` und asynchrone Nodes.
- **done**: Rückgabe von `Receive` meldet erledigt/fehlgeschlagen; `registry.Defer`
  verschiebt das auf später (Complete-/Catch-Semantik bei asynchronen Nodes).
- **`NodeRuntime`** = Node-REDs `node`-Objekt, einmal pro Instanz: `Status`, `Warn`,
  `Error`, `Debug`, Node-/Flow-/Global-Kontext, `Env` (Flow-Umgebung vor Prozess),
  `Deliver` (an den Eingang eines anderen Nodes), `GetNode` (Config-Nodes).
- **`ContextStore`** ist ein Interface (`MemoryContext` als einzige Implementierung);
  die Engine wählt den Store pro Scope über `EngineConfig.NewContext`.
- **Ports** sind Indizes; `OutputPortIDs` bildet sie auf die Port-IDs der Verbindungen ab
  (gespiegelt zu `web/src/schema/ports.ts`).
- **Nachrichten**: `CloneMsg` kopiert tief; der Empfänger besitzt seine Nachricht, kein
  defensives Kopieren mehr in den Nodes.
- `EventBus` mit Copy-on-write-Listen (keine Allokation pro veröffentlichtem Event).

Warum Neubau statt Erweiterung: Ein zusätzliches „async“-Interface neben `Execute`/
`ExecuteMulti`/`EmittingNode` hätte drei halbe Modelle hinterlassen; die Engine hätte
alle drei weiter tragen müssen. Alle 47 Nodes sind migriert, das alte Interface ist weg.
`schema_test.go` prüft jetzt, dass die implementierten Interfaces zu den Ports passen.

Verhaltensänderungen durch die Migration:

- `delay` wartet ohne Slot und ohne 30-s-Grenze (Fehler N4 behoben).
- `status` liefert Node-REDs Form `msg.status = {fill, shape, text, source: {id, type}}`.
- `complete` liefert die ganze Nachricht statt nur der Nutzlast.
- `debug` ist eine reine Senke (kein Pass-through-Ausgang mehr); die Konsolen-Optionen
  `prefix`, `showTimestamp`, `showPath`, `maxBufferSize` und der interne Puffer sind
  entfallen, `outputToConsole` schreibt ins Server-Log.
- Nodes wählen ihre Statusfarbe selbst.
- `trigger` sendet die zweite Nachricht auch ohne Runtime (braucht sie nicht mehr).

### 2.2 Engine-Laufzeit (Neubau) – `internal/engine/runtime.go`

- Deploy baut aus dem Snapshot über `plan()` einen flachen Graphen und daraus
  `nodeInstance`s mit **Verdrahtung pro Ausgangsport**. Routing ist ein Slice-Durchlauf
  plus eine Queue-Operation pro Ziel; der Pfad pro Nachricht entfällt (E1, E2).
- **Fan-out**: erstes Ziel bekommt die Nachricht, jedes weitere eine tiefe Kopie (E3).
- **Andockpunkte**: `plan()` ist die Stelle, an der Subflow-Instanzen (präfixierte IDs)
  expandiert werden; `flowRuntime.deliver()` ist die einzige Suche nach Node-ID und die
  Stelle für flowübergreifendes Routing (`link call`, Phase 5) (E4).
- `engine.go` enthält nur noch Definitionen und Lebenszyklus, `runtime.go` die Laufzeit (E5).
- `InjectMessage` übergibt an den **Eingang** des Nodes (Inject-Button = Nachricht an den
  Inject-Node, wie in Node-RED) (E9).
- Toter Code und Felder entfernt (E6, E7), Message-Log entfernt (E8); Migration v3
  löscht `version`, `config.timeout`, `config.retryPolicy` aus den Flow-Dateien.
- Benchmarks (gleiche 4 vCPU-Klasse): Function-Kette 87–93 k → 114–121 k msg/s,
  Switch-Fan-out 60–62 k → 101–104 k msg/s (`docs/PERFORMANCE.md`).

### 2.3 Persistenz (Neuschnitt) – `internal/state`

- `engine.FlowStore` / `state.FlowStore` statt `StateManager`/`FileStateManager` (P1).
- `state.DataDir` besitzt das Layout des Datenverzeichnisses und reserviert die Namen für
  `credentials.json` (0600) und `context/`; `WriteFileAtomic(path, data, perm)` ist für
  alle Stores gemeinsam (P2). Keine Änderung auf der Platte.

### 2.4 Hilfen

- `internal/nodes/nodetest`: `Recorder`, `Run`, `Single`, `Ports`, `Start`, `Runtime`.
- `base`: `Context(interface{})` entfällt (Kontext ist typisiert), `Resolvers` reicht
  `Env` durch; tote `*ToConfig`-/`CloneMap`-Helfer entfernt.

### 2.5 Frontend (Store-Schnitt und Bereinigung)

- `flowStore.ts` (656 → 519 Zeilen) aufgeteilt: `store/nodeTypesStore.ts` (Katalog,
  nur lesend), `lib/flowDocument.ts` (Edit-Operationen als reine Funktionen, ohne Store
  testbar), `store/autosave.ts` (Debounce und laufende Speicherung); `flowStore` behält
  Liste, offenen Flow, Historie, Deploy und Selektoren (F2).
- Neue Store-Aktionen `deployAll` und `importFlow`; FlowEditor und ImportModal rufen die
  API nicht mehr am Store vorbei. Der Kopie-Suffix kommt aus i18n (F4).
- Je eine Quelle für Fehlertext (`utils/errors.ts`), IDs (`utils/id.ts`, `crypto`-basiert
  mit Fallback für http im LAN) und „seit Deploy geändert“ (F3).
- Entfernt: Barrel-Dateien, ungenutzte handgeschriebene Typen, `sleep`/`generateId`/
  `getNode`, der breite `useWebSocket`-Hook (jetzt `useConnectionState`), doppelte
  Default-Exporte, neun i18n-Schlüssel, drei nie importierte Abhängigkeiten (F1).
  `applyFlowStatus` nutzt den generierten `FlowStatusEvent`.
- Tests: Echtzeit-Sleep-Test entfernt, Fake-Timer zurückgesetzt, Mock-WebSocket
  deterministisch, neue Tests für die reinen Module und Aktionen (89 → 108) (F5).
- Bewusst nicht: `ImportResult` bleibt handgeschrieben, weil `POST /api/flows/import` eine
  untypisierte Map liefert; dafür braucht es zuerst ein DTO in `internal/dto` (offener Punkt).

---

## 3. Bewusst unverändert

- **Function-Node** (`internal/nodes/function`): nur auf die neue API portiert. Er hat
  weiterhin eine VM hinter einem Mutex, eigene `Math`-Funktionen, `log`-Ausgaben und
  `return null` → `{payload: nil}`. Phase 1 baut ihn neu; ein Umbau jetzt wäre Phase-1-Arbeit.
- **Inject-Node** merkt sich die zuletzt manuell injizierte Nutzlast für spätere Klicks
  ohne Nutzlast; altes Verhalten, für den Editor unsichtbar, in Phase 3 (Cron/Inject)
  mit zu prüfen.
- **Flow-Kontext** lebt pro Deploy (Redeploy setzt ihn zurück); Node-RED behält ihn.
  Gehört zu Phase 3 (Kontext-Stores).
- **`Flow.AddNode/RemoveNode/AddConnection/RemoveConnection`**: nur in Tests benutzt,
  aber sinnvolle Modelloperationen; bleiben.
- **Port-IDs als Strings in Verbindungen** (statt Node-RED-Indizes): Der Editor speichert
  IDs; der Import mappt. Die Engine übersetzt beim Deploy.
- **REST-Pfade und WebSocket-Nachrichten** bleiben bis auf `GET /api/messages` gleich.

## 4. Offene Punkte für die folgenden Phasen

- Phase 1: Function-Node auf `Receive`/`out.Send`/`Defer`/`NodeRuntime` neu bauen
  (VM-Pool, mehrere Ausgänge, Timer mit Abbruch über `Close`).
- Phase 2: Subflow-Expansion in `plan()`; Env-Kette Node → Gruppe → Subflow → Flow in
  `newNodeRuntime` (heute Flow → Prozess).
- Phase 3: `EngineConfig.NewContext` mit persistentem Store belegen (Flush beim Stopp);
  Credential-Store in `internal/state` (`DataDir`, `WriteFileAtomic` mit 0600).
- Phase 5: `flowRuntime.deliver` auf engineweite Auflösung erweitern (`link call`,
  Link über Flows).
- `httpin`-Tests warten 50 ms auf die Registrierung der Route; ein Bereitschaftssignal
  für Listener-Nodes würde das ersetzen.
- `POST /api/flows/import` mit einem DTO in `internal/dto` typisieren, dann `ImportResult`
  im Frontend aus `generated.ts` beziehen.
- Playwright: Das gepinnte `@playwright/test` 1.56.1 erwartet Chromium-Build 1194; in
  Umgebungen mit anderem Browser-Build `npx playwright install chromium` ausführen oder
  `executablePath` setzen.
- Bundle über 500 kB (Vite-Warnung); Code-Splitting wäre ein eigener Schritt.
- `nodered`-Import: Debug-Nodes hatten früher einen Ausgang; importierte Verbindungen
  von einem Debug-Node werden beim Deploy mit Warnung ignoriert.

## 5. Ergebnis der Checks

Stand nach dem letzten Commit:

- `make check`: grün (gofmt, `go vet`, `go test -race` über alle 57 Pakete, generierte
  Typen unverändert, Web-Typecheck, ESLint ohne Warnungen, Vitest 108/108, Build).
- `go test -race -count=3 ./...`: dreimal grün, keine flakigen Tests gefunden.
- Playwright: 15/15 grün gegen den echten Server (mit dem vorinstallierten Chromium über
  `executablePath`, siehe offene Punkte).
- Benchmarks neu gemessen, siehe `docs/PERFORMANCE.md`.
