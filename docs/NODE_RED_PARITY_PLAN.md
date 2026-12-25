# Go-RED: Plan zur Node-RED-Parität

Stand: 2026-12-07, Basis `c0a0e91` (nach Abschluss von `NEXT_LEVEL_PLAN.md`, Phasen 0–7).

Ziel: Go-RED soll eine bestehende Node-RED-Installation ersetzen können. Das heißt konkret:
ein typischer `flows.json` aus der Praxis (mit Subflows, Function-Nodes mit mehreren
Ausgängen, JSONata, Cron-Injects, Credentials) lässt sich importieren, deployen und läuft
ohne Handarbeit; Werkzeuge, die die Node-RED-Admin-API sprechen, funktionieren weiter.

Die Liste unten beschreibt Lücken gegenüber dem Code, nicht gegenüber Prosa. Jede Phase endet
mit Tests, aktualisierter `docs/PROTOCOL.md` und den betroffenen `AGENTS.md` (siehe Regeln im
Root-`AGENTS.md`).

---

## 1. Ist-Analyse: was fehlt

### 1.1 Blockiert die Migration bestehender Flows

| # | Lücke | Fundstelle |
|---|---|---|
| L1 | **Subflows** (`subflow`, `subflow:<id>`) werden beim Import übersprungen; Engine und Editor kennen kein Subflow-Konzept | `internal/nodered/nodered.go` (Import), kein Engine-Modell |
| L2 | **Gruppen** (`group`) werden übersprungen | `internal/nodered/nodered.go` |
| L3 | **Function-Node** nur teilkompatibel: ein Ausgang, kein `node.send/done/status/warn/error`, kein `context`, kein `env`, kein asynchrones Senden (`setTimeout`, Promises), keine *On Start*/*On Stop*-Tabs, keine `libs`; eine VM hinter einem Mutex | `internal/nodes/function/node.go` |
| L4 | **JSONata** bewusst nicht unterstützt; Change/Switch/Inject/Join-Ausdrücke aus Node-RED sind nicht übertragbar | `internal/typedvalue/typedvalue.go:9` |
| L5 | **Unbekannte Node-Typen** verhindern das Deploy; kein Erweiterungsmechanismus für Contrib-Nodes | `internal/registry` |

### 1.2 Gängige Funktionen, die fehlen

| # | Lücke |
|---|---|
| L6 | Inject: nur *einmal beim Deploy* und festes Intervall; kein Cron, keine Uhrzeit/Wochentage, kein *Intervall zwischen Zeiten* (Phase 3: erledigt) |
| L7 | Kontext nur im Speicher (`internal/registry/context_store.go`); kein persistenter Store (`contextStorage`), kein Node-Kontext (Phase 3: erledigt) |
| L8 | Keine getrennte, verschlüsselte Credential-Ablage; Passwörter stehen in der Flow-Datei (Phase 3: erledigt) |
| L9 | Link Out nur innerhalb eines Flows, kein `link call` mit Rückgabe (Phase 5: erledigt) |
| L10 | `env` liest nur `os.Getenv`; keine Umgebungsvariablen pro Flow/Gruppe/Subflow |
| L11 | Typed Values ohne `date`, `bin`, `re`, `jsonata` |
| L12 | Deploy nur pro Flow; kein *Full* / *Modified Flows* / *Modified Nodes*, keine Konflikterkennung bei geändertem Serverstand (Phase 5: erledigt) |
| L13 | Fehlende Nodes: `link call`, `filter`-Modi prüfen, E-Mail, Serial, SQLite, Feed; Dashboard als eigenes Thema |

### 1.3 Betrieb und Ökosystem

| # | Lücke |
|---|---|
| L14 | Keine Node-RED-kompatible Admin-API (`/flows`, `/flow/:id`, `/nodes`, `/context/...`) |
| L15 | Nur ein Bearer-Token; kein `adminAuth` mit Benutzern, Rollen (read/full), OAuth |
| L16 | Keine *Projects* (Git-Versionierung der Flows, Diff) |
| L17 | Kein Kontext-Sidebar-Tab im Editor |
| L18 | Editor: keine Gruppen, keine flowübergreifende Suche, kein Diff vor Deploy, keine Bibliothek, keine Config-Node-Verwaltung |

---

## 2. Phasen

### Phase 0 — Bereinigung und stabile Basis (eigene Session, vor allem anderen)

Das Repository enthält Altlasten früherer Agent-Durchläufe. Bevor neue Konzepte (Subflows,
Credentials, persistenter Kontext) in Engine und Registry einziehen, braucht es eine Basis,
auf der diese sauber andocken können. Die Bereinigung läuft in einer eigenen Session auf
eigenem Branch und darf große Umbauten oder Neubauten vorschlagen und umsetzen, wo der Befund
es rechtfertigt.

Schwerpunkte:

- **Inventur**: toter Code, doppelte Hilfsfunktionen, veraltete Pläne (`IMPLEMENTATION_PLAN.md`,
  `FRONTEND_NODE_RED_REDESIGN.md`, `NODE_PALETTE_PLAN.md` gegen den Code prüfen), Dateien ohne
  Zweck, inkonsistente Benennung.
- **Node-Modell**: das damalige `NodeExecutor`/`ExecuteMulti`/`NodeRuntime` so schneiden, dass ein Node
  Nachrichten asynchron und auf mehrere Ausgänge senden, Status melden und `done` signalisieren
  kann (Voraussetzung für L3, L9, Subflows). Einheitliche Konfig-Dekodierung in `base/`.
- **Engine**: Grenzen zwischen Definition, Snapshot und Laufzeitinstanz prüfen; Platz für
  verschachtelte Instanzen (Subflows) und flowübergreifendes Routing (L9) schaffen.
- **Persistenz**: `internal/state` so schneiden, dass Credentials und Kontext eigene Stores
  bekommen können.
- **Frontend**: Store-Schnitt, doppelte Komponenten, Typen aus `generated.ts` statt Handarbeit.
- **Qualität**: Testlücken, flakige Tests, `make check` grün.

Ergebnis: ein Bericht (`docs/CLEANUP_REPORT.md`) mit Befunden und Entscheidungen, die Umbauten
selbst, alle Checks grün. Die folgenden Phasen bauen auf diesem Stand auf.

**Status: abgeschlossen (2026-12-07, Branch `claude/cleanup-stable-base`).** Details in
`docs/CLEANUP_REPORT.md`. Für die folgenden Phasen wichtig:

- Node-API neu: `registry.InputNode.Receive(ctx, msg, out)`, `Starter.Start(ctx, out)`,
  `Output.Send(port, msg)` aus jeder Goroutine, `registry.Defer` für asynchrones `done`,
  `NodeRuntime` mit `Status`/`Warn`/`Error`/`Env`/Node-, Flow-, Global-Kontext/`Deliver`.
  `NodeExecutor`, `ExecuteMulti`, `EmittingNode`, `SubmitToNode` gibt es nicht mehr.
  Phase 1 baut den Function-Node darauf (er ist nur portiert, nicht neu gebaut).
- Engine: Laufzeit aus Instanzen mit vorberechneter Verdrahtung (`internal/engine/runtime.go`).
  Subflows docken in `plan()` an (Phase 2), flowübergreifendes Routing in
  `flowRuntime.deliver()` (Phase 5), persistenter Kontext über `EngineConfig.NewContext`
  (Phase 3).
- Persistenz: `state.FlowStore` auf `state.DataDir`; Credential- und Kontext-Stores kommen als
  eigene Typen daneben und schreiben über `state.WriteFileAtomic` (Phase 3).
- Wire-Änderungen: `GET /api/messages` und `-message-log` entfernt; `version`,
  `config.timeout`, `config.retryPolicy` und die Status `deploying`/`undeploying` entfernt
  (Schema-Version 3); `message:send` übergibt an den Eingang des Nodes.

### Phase 1 — Node-API und Function-Node (L3)

- Node-API: `send(msgs, port)`, `done(err)`, `status`, `warn/error`, Node-Kontext, `env`.
- Function-Node: `outputs: n`, Rückgabe als Array (auch verschachtelt), `node.send` synchron
  und asynchron, `setTimeout`/`setInterval`/Promises mit Abbruch bei Undeploy, `context` /
  `flow` / `global`, `env.get`, Tabs *On Start* / *On Stop*, VM-Pool statt eines Mutex.
- Import: `outputs`, `initialize`, `finalize`, `libs` (mit Warnung, solange `require` fehlt).
- Abnahme: Node-RED-Beispiel-Functions (mehrere Ausgänge, async, Kontext) als Tests.

**Status: umgesetzt** (2026-12-07). Die Node-API kam aus Phase 0 (`out.Send(port, msg)`,
`registry.Defer`, `NodeRuntime` mit Status, Warn, Error, Kontext, `Env`). Der Function-Node
(`internal/nodes/function`) ist neu gebaut:

- `msg` als Parameter, Rückgabe nach Node-RED-Regeln (Nachricht, Array pro Ausgang, inneres
  Array für mehrere Nachrichten, `null`/`undefined` sendet nichts, andere Typen sind ein Fehler);
  `outputs` 0–64 über `OutputsFrom` auf einer Zahl (neu im Registry und in `ports.ts`).
- `node.send` (auch aus Timern), `node.done` (Code, der es benutzt, schließt die Nachricht
  selbst ab, wie in Node-RED an der Zeichenkette erkannt), `node.status/warn/error/log`,
  `node.id/name/outputCount`; `context`/`flow`/`global` mit `get/set/keys`, Pfaden
  (`a.b[0]`), Arrays von Schlüsseln und Callback-Form; `env.get`; `RED.util.cloneMessage`;
  `setTimeout`/`setInterval`/`clear*`; `await` (der Wrapper wird dann `async`) und
  zurückgegebene Promises.
- *On Start* (darf ein Promise liefern, Nachrichten warten darauf) und *On Stop* (beim
  `Close`, begrenzt durch `timeout` oder 10 s); `timeout` pro Ausführung; Abbruch des
  Kontexts unterbricht laufenden Code (`vm.Interrupt`), `Close` stoppt alle Timer
  (`ctx_test.go`).
- Import/Export Node-RED: `outputs`, `initialize`, `finalize`, `timeout`; `libs` mit Warnung.
- Schema-Version 4: Ports `"0"`, `"1"`, … statt `"output"`, `useMsg` standardmäßig `true`
  (Migration schreibt `false`, wo es fehlte, der Legacy-Modus mit `input` bleibt). Go-RED-
  Exporte tragen `schemaVersion` und laufen beim Import durch dieselben Migrationen.

Abweichungen vom Plan:

- **Kein VM-Pool.** Eine Laufzeit pro Node, Ausführungen nacheinander (über
  `x/sync/semaphore`, damit wartende Nachrichten den Kontext beachten). So verhält sich
  Node-RED (ein JavaScript-Kontext pro Node): Closures aus *On Start*, Timer und Promises
  gehören zu genau einer Laufzeit, und Kontextzugriffe brauchen keine Sperren. Ein Pool hätte
  diese Semantik gebrochen. Verschiedene Function-Nodes laufen weiterhin parallel.
- Kontextwerte werden beim Lesen und Schreiben kopiert; Node-REDs Memory-Store gibt Referenzen
  zurück (`flow.get('arr').push(x)` ohne `set` wirkt dort, hier nicht). Benannte Stores werden
  angenommen und ignoriert, bis Phase 3 sie einführt.
- Durchsatz `BenchmarkFunctionChain` 92–103 k msg/s gegen 100–105 k vorher auf derselben
  Maschine (`docs/PERFORMANCE.md`): Nachricht in native Objekte und zurück, Interrupt für
  Abbruch und Timeout, Promise-Prüfung.
- Nicht enthalten: `require`/`libs`, `node.on('close')`, `msg._msgid`. `Buffer` kam später dazu (F11 im
  `INDUSTRY_NODE_CATALOG.md`).

### Phase 2 — Subflows und Gruppen (L1, L2, L10)

- Modell: Subflow-Definition (Ein-/Ausgänge, Eigenschaften, `env`), Instanz-Node
  `subflow:<id>`; Persistenz mit `schemaVersion`-Migration.
- Engine: Instanziierung beim Deploy (ID-Präfixe, eigener Kontext, Status-Node des Subflows).
- Gruppen: Rahmen, Name, Farbe, `env` pro Gruppe; Import und Export.
- Env-Auflösung: Node → Gruppe → Subflow → Flow → Prozess.
- Editor: Subflow anlegen aus Auswahl, Subflow bearbeiten, Gruppen zeichnen.

**Status: umgesetzt** (2026-12-08, Branch `claude/fervent-davinci-repg5i`).

- Modell und Persistenz: `engine.Subflow` (Knoten, Verbindungen, ein Eingang, n Ausgänge
  mit Position und Label, `env`, Kategorie, Farbe, Icon, Gruppen) und `engine.Group`
  (Mitglieder, Rahmen, Node-RED-`style`, `env`, verschachtelbar). Subflows liegen global in
  `data/subflows/` über einen generischen Dokument-Store; Flows tragen `groups`.
  Schema-Version 5. Der Eingang ist der Pseudo-Node `$in`, Ausgang k eine Verbindung nach
  `$out` mit `targetPort: "<k>"`.
- Engine (`internal/engine/scope.go`, `subflows.go`): Beim Deploy kopiert die Engine die
  benutzten Subflows (auch verschachtelte) in den Snapshot und expandiert jede Instanz in
  einen eigenen Scope. Volle IDs `instanz/innen`, eigener Event-Bus (Catch, Status,
  Complete sehen nur ihren Scope), eigener Flow-Kontext pro Instanz; nicht gefangene Fehler
  steigen als Fehler des Instanz-Nodes in den umgebenden Scope auf. Env-Kette: `NR_*`
  (`NR_NODE_ID`, `NR_FLOW_ID`, `NR_GROUP_ID`, …) → Gruppen (innen nach außen) →
  Instanz-Werte über Subflow-Vorgaben → umgebender Scope → Flow → Prozess; `${NAME}` und
  `env`-Typed-Values lösen darüber auf. Zyklen (ein Subflow, der sich selbst enthält) werden
  beim Speichern abgelehnt; Löschen eines benutzten Subflows ergibt 409. Ändert sich ein
  Subflow, gelten die Flows, die ihn benutzen, als geändert; laufende Flows behalten den
  Stand ihres Deploys.
- REST und WebSocket: `/api/subflows` (GET, POST) und `/api/subflows/{id}` (GET, PUT als
  vollständiges Ersetzen, DELETE), Broadcast `subflow:list`, `state:sync` mit `subflows`.
- Node-RED-Import und -Export: `subflow`-Definitionen mit `in`/`out`-Verdrahtung,
  `subflow:<id>`-Instanzen mit `env`, Gruppen mit Mitgliedern, Stil und `env` (`g` beim
  Export). Importierte Subflows bekommen neue IDs (`sf-<uuid>`); Go-RED-Exporte tragen die
  benutzten Subflows mit.
- Editor: Subflows werden unter `/subflow/:id` auf derselben Leinwand bearbeitet (Leiste für
  Name, Eingang, Ausgänge; Tray für Beschreibung, Kategorie, Farbe, `env`-Vorgaben). Die
  Palette führt jeden Subflow als Node-Typ (neu, bearbeiten, löschen); das Kontextmenü
  macht aus einer Auswahl einen Subflow mit Instanz an ihrer Stelle, Instanzen öffnen ihre
  Definition. Gruppen: aus der Auswahl erzeugen, Rahmen ziehen (samt Inhalt), Name und
  `env` im Tray, auflösen. Alles rückgängig machbar, autosaved; E2E in
  `web/e2e/subflows.spec.ts`.

Abweichungen vom Plan:

- **Kein Status-Ausgang des Subflows.** Node-REDs `status`-Port wird beim Import mit Warnung
  verworfen. Status-Meldungen innerer Nodes kommen unter ihrer vollen ID im Editor an, die
  Instanz auf der Leinwand zeigt sie aber nicht.
- Höchstens ein Eingang (wie Node-RED); weitere werden beim Import verworfen.
- Gruppenfarbe und -rahmen werden aus Node-RED übernommen und dargestellt, im Editor aber
  noch nicht bearbeitet (nur Name und `env`). Löschen eines Gruppenrahmens löst die Gruppe
  auf, statt wie Node-RED auch den Inhalt zu löschen.
- Eigenschaften-UI für Instanzen ist eine `env`-Liste, keine typisierte Formularansicht pro
  Variable wie in Node-REDs Subflow-Modul-Editor.

### Phase 3 — Zeitsteuerung, Kontext, Credentials (L6, L7, L8)

- Inject: Cron-Ausdrücke, Uhrzeit an Wochentagen, Intervall zwischen Zeiten; Import der
  Node-RED-Felder `crontab`, `repeat`.
- Kontext: Store-Schnittstelle mit `memory` und `localfilesystem` (verzögertes Schreiben,
  Flush beim Stopp), Node-Kontext, mehrere benannte Stores (`flow.get(key, store)`).
- Credentials: eigene Datei, AES verschlüsselt mit `credentialSecret`; Schema markiert
  geheime Felder; API liefert sie nie im Klartext zurück; Import/Export ohne Geheimnisse.

**Status: umgesetzt** (2026-12-08, Branch `claude/parity-phase3`, Basis `9325ce5`).

- **Inject (L6):** `repeat` mit den Modi `none`, `interval`, `time` (*zu einer Uhrzeit* `at`
  an Wochentagen `days`), `between` (*Intervall zwischen Zeiten*: alle `betweenEvery` Minuten
  von `betweenStart` bis `betweenEnd`, Ende exklusiv, über Mitternacht möglich) und `cron`
  (`crontab`, 5 Felder oder 6 mit Sekunden); `onceDelay` für *einmal nach dem Deploy*. Die
  Modi `time`/`between`/`cron` laufen über einen eigenen kleinen Cron-Parser
  (`internal/nodes/inject/cron.go`: Listen, Bereiche, Schritte, Namen, `?`, Wochentag 7,
  Vixie-Regel für Tag/Wochentag, `Next` mit Sommerzeit-Behandlung). Alle Wartezeiten laufen
  über eine injizierbare `Clock`; `schedule_test.go` treibt eine Fake-Uhr, `ctx_test.go`
  prüft den Abbruch in jedem Modus. Node-RED-Import/-Export: `repeat`, `crontab`, `once`,
  `onceDelay`; die beiden Crontab-Formen des Node-RED-Editors werden zu `time`/`between`,
  alles andere zu `cron`, der Export schreibt dieselben Formen (Wochentag-Bereiche als Liste,
  die der Node-RED-Editor lesen kann).
- **Kontext (L7):** `registry.ContextStorage` ist ein benannter Store (`Open(scope, id)`,
  `Delete`, `Flush`, `Close`); `registry.MemoryStorage` (`memory`) und
  `state.FileContextStorage` (`localfilesystem`: JSON unter `context/<store>/`, 0600, über
  `WriteFileAtomic`, verzögertes Schreiben alle `flushInterval`, Flush bei Undeploy, Close
  beim Shutdown). `EngineConfig.ContextStores`/`DefaultContextStore` ersetzen `NewContext`.
  Ein Store gibt pro Scope-Instanz immer denselben Kontext zurück: **Flow- und Node-Kontext
  überleben jetzt Redeploy und Undeploy**; entfernte Nodes (beim Redeploy) und gelöschte
  Flows verlieren ihren. Auswahl pro Zugriff: `NodeRuntime.Context(scope, store)`, im
  Function-Node `get(key, store)`, `set(key, value, store)`, `keys(store)` und das Präfix
  `#:(store)::key`, in Typed Values und Property-Refs (Change, Switch, Template, HTTP
  Request, …) `#:(store)::key`; unbekannte Stores fallen mit einer Warnung auf den Default
  zurück (wie Node-RED). Typed Values lesen und schreiben verschachtelte Kontext-Schlüssel
  (`flow` `a.b` ist Eigenschaft `b` des Werts unter `a`, geschrieben als Kopie).
  Konfiguration `contextStorage` (YAML wie Node-RED, `default` darf einen anderen Store
  nennen), `-context-storage`/`GORED_CONTEXT_STORAGE` (`default=memory,file=localfilesystem`),
  `-context-flush-interval`/`GORED_CONTEXT_FLUSH_INTERVAL`.
- **Credentials (L8):** Geheime Felder sind Schema-Properties mit `WidgetCredential`
  (`NodeMetadata.SecretFields`). Die Engine behält sie in den Definitionen (Deploy braucht
  sie), gibt sie aber nur als Platzhalter `"__PWRD__"` heraus (`GetFlow`, `GetAllFlows`, also
  REST und WebSocket); ein Schreiben mit Platzhalter behält den Wert, ein anderer Wert
  ersetzt ihn, `""` löscht ihn; `ExportFlow` lässt sie weg (Go-RED- und Node-RED-Export).
  `state.CredentialFlowStore` ist der Flow-Store des Servers: Geheimnisse gehen beim
  Speichern in `credentials.json` (0600, AES-256-GCM, Schlüssel SHA-256 von
  `credentialSecret`), Flow-Dateien und Backups enthalten keine mehr. Ohne `credentialSecret`
  (`-credential-secret`, `GORED_CREDENTIAL_SECRET`, YAML) wird einmalig ein Zufallsschlüssel
  in `.credential-secret` (0600) erzeugt und beim Start gewarnt; wird später ein Secret
  gesetzt, wird neu verschlüsselt. Ein falsches Secret verhindert den Start, statt die
  Geheimnisse zu verwerfen. Node-RED-Import übernimmt `credentials` von `mqtt-broker` und
  `http proxy`. Der Editor zeigt ein gespeichertes Passwort als „Gespeichert – tippen zum
  Ersetzen“.
- **Ohne Migration der Flow-Dateien:** Phase 3 ändert das Schema nicht (Version 5 kommt aus
  Phase 2). Flow-Dateien mit
  Klartext-Geheimnissen werden beim Laden in den Credential-Store übernommen und sofort ohne
  sie neu geschrieben (ohne Backup des alten Inhalts).

Abweichungen von Node-RED und vom Plan:

- **Eigene Cron-Implementierung statt Bibliothek.** Gebraucht wird nur `Next(t)`. Die
  verbreiteten Go-Bibliotheken bringen einen eigenen Scheduler mit Goroutinen und Uhr mit
  (mit einer injizierten Uhr nicht testbar), die bekannteste (`robfig/cron`) wird seit Jahren
  nicht mehr gepflegt. ~200 Zeilen mit Tabellentests. Nicht unterstützt: `L`, `W`, `#`,
  Jahresfeld. Eine wegen Sommerzeit nicht existierende Uhrzeit wird übersprungen.
- Wochentage sind im Editor ein Textfeld mit Cron-Liste (`*`, `1-5`, `0,6`), keine
  Checkboxen; Node-REDs Editor-Felder für das Intervall zwischen Zeiten sind Stunden, hier
  ebenso (`betweenStart`/`betweenEnd`).
- Eine Inject-Konfiguration ohne `repeat` gilt als `interval` (0 = nie), damit bestehende
  Flows unverändert laufen; der Default im Editor ist deshalb `interval` mit 0.
- Der Inject-Node merkt sich weiterhin die zuletzt manuell injizierte Nutzlast (Phase 0,
  *bewusst unverändert*); der Editor schickt ohnehin immer die konfigurierte.
- `localfilesystem` kopiert Werte beim Schreiben und Lesen (wie der Function-Node schon in
  Phase 1); Werte, die JSON nicht kodieren kann, bleiben nur im Speicher (Warnung). Node-IDs
  außerhalb `[A-Za-z0-9_-]` stehen hex-kodiert im Dateinamen. Die Dateien sind nicht mit
  Node-REDs `context/`-Verzeichnis kompatibel.
- Nur Passwort-artige Felder (`WidgetCredential`) sind Geheimnisse; Benutzernamen bleiben in
  der Flow-Konfiguration (Node-RED führt `user` als Credential vom Typ `text`). Der Export
  nach Node-RED schreibt den Benutzernamen als `credentials.user`.
- `credentials.json` nutzt AES-256-GCM (authentifiziert) statt Node-REDs AES-256-CTR und ist
  nicht mit `flows_cred.json` kompatibel. Ein kopierter Node verliert sein Passwort (wie in
  Node-RED).
- `EngineConfig.NewContext` gibt es nicht mehr (Breaking Change der Engine-API).

Offene Punkte: eingeplant in Phase 3.1 (unten, umgesetzt), Phase 6 (Admin-API `/context`), Phase 8
(Kontext-Tab, Editor für Zeitpläne) und in der Zusammenführung mit Phase 2 (Abschnitt 3).

Zusammenführung mit Phase 2 (2026-12-08, auf `claude/fervent-davinci-repg5i`):

- Kontext in Subflow-Instanzen: Node-Kontext unter der vollen ID (`<Flow>/<Instanz>/<Node>`),
  Flow-Kontext pro Instanz unter `<Flow>/<Instanz>`, beides in jedem benannten Store. Beim
  Redeploy und beim Löschen eines Flows werden auch die Kontexte entfernter Nodes in Instanzen
  und entfernter Instanzen gelöscht (`contextIDs` aus dem Expansionsplan).
- Geheimnisse in Subflow-Definitionen werden wie bei Flows behandelt: maskiert in
  `GET /api/subflows` und `subflow:list`, Platzhalter beim Speichern zurückgesetzt, ohne
  Geheimnisse in Exporten, auf der Platte nur in `credentials.json` unter `subflow:<id>`
  (`state.CredentialSubflowStore`). Ein Subflow-Deploy bekommt die echten Werte.

### Phase 3.1 — Nacharbeiten zu Zeitsteuerung, Kontext, Credentials

Kleine, voneinander unabhängige Pakete aus den offenen Punkten von Phase 3; jedes ein eigener
Commit mit Tests. Kann parallel zu Phase 4 laufen.

- **Klartext in alten Backups entfernen.** Beim Start (einmalig, über eine Markierung im
  Datenverzeichnis) werden Backups und Quarantäne-Dateien nach geheimen Feldern durchsucht;
  gefundene Werte gehen, falls der Credential-Store für den Node noch keinen hat, in den Store
  und werden in der Datei entfernt (atomar neu geschrieben, Zeitstempel im Namen bleibt).
  Abnahme: Test mit einem Backup voller Klartext-Passwörter; danach enthält keine Datei unter
  `<dataDir>` außer `credentials.json` das Passwort; Log-Zeile mit Anzahl der bereinigten
  Dateien.
- **Verwaisten Node-Kontext aufräumen.** `registry.ContextStorage` bekommt
  `Clean(flowID string, keep func(nodeID string) bool)`; die Engine ruft es bei jedem Deploy
  mit den Node-IDs der Definition (wie Node-REDs `context.clean`), statt nur den Unterschied
  zum vorigen Snapshot zu löschen. `FileContextStorage` listet dafür
  `context/<store>/node/<flowID>/`. Die Node-IDs kommen aus `contextIDs` (Engine,
  mit den präfixierten IDs in Subflow-Instanzen und deren Flow-Kontexten). Abnahme: Node löschen, speichern, Server neu starten,
  deployen – Kontext-Datei des Nodes ist weg; Kontext der übrigen Nodes bleibt.
- **Node-RED-Credentials importieren.** Import einer `flows_cred.json` zusammen mit der
  `flows.json` (REST: optionales Feld bzw. zweiter Upload; Editor: zweites Datei-Feld im
  Import-Dialog) samt Node-REDs `credentialSecret`; Entschlüsselung im Node-RED-Format
  (AES-256-CTR, Schlüssel SHA-256 des Secrets, IV als Hex-Präfix) und Zuordnung über die
  Felder aus `credentialFields` (`internal/nodered`). Ohne Secret oder mit falschem: Warnung,
  Import ohne Geheimnisse. Abnahme: Testdaten aus einer echten Node-RED-Installation
  (`internal/nodered/testdata/`), MQTT-Broker-Passwort kommt im Credential-Store an.
- **Weitere Nodes mit Geheimnissen.** HTTP Request bekommt Authentifizierung wie Node-RED
  (`authType` basic/digest/bearer, `user`, `password`/Token als `WidgetCredential`, Import der
  Node-RED-Felder); TLS-Config bekommt `passphrase` als `WidgetCredential`; Benutzernamen von
  MQTT-Broker und HTTP-Proxy werden auf Wunsch ebenfalls geheim (eigener Widget-Typ
  `credential` mit `Masked: false`? – Entscheidung im Paket, Node-RED behandelt `user` als
  nicht maskiertes Credential). Abnahme: `schema_test.go` und je ein REST-Test, dass die Werte
  maskiert und nicht exportiert werden.
- **Cron-Lücken.** `L` (letzter Tag des Monats), `W` und `#` (n-ter Wochentag) im Parser,
  soweit cronosjs sie kennt; Tabellentests gegen Werte, die mit Node-RED ermittelt wurden.
- **Kontext aus Node-RED übernehmen (optional).** Einmaliger Import eines Node-RED
  `context/`-Verzeichnisses (`localfilesystem`) in einen Go-RED-Store, per Kommandozeile
  (`go-red -import-context <dir> -store file`), mit Zuordnung der Node-RED-IDs über die
  importierten Flows.

**Status: umgesetzt** (2026-12-18, Branch `claude/fervent-davinci-repg5i`). Alle sechs Pakete,
je ein Commit mit Tests:

- Backups und Quarantäne werden beim ersten Start einmal bereinigt (`state.ScrubSecrets`,
  Markierung `.secrets-scrubbed`); ein Wert geht nur in den Store, wenn dort für Node und Feld
  noch keiner liegt.
- `ContextStorage.Clean` läuft bei jedem Deploy, beim Teil-Deploy eines Flows und beim Löschen
  eines Flows; `FileContextStorage` sieht auch Dateien auf der Platte, die seit dem Start nicht
  geöffnet wurden.
- Import von `flows_cred.json` (Klartext oder verschlüsselt) per REST-Umschlag
  `{flows, credentials, credentialSecret}` und im Import-Dialog; Testdaten aus Node-RED 4.1.20.
- HTTP Request: `authType` basic/digest (MD5, SHA-256, `-sess`, qop `auth`)/bearer;
  TLS-Config: `passphrase` für verschlüsselte Schlüssel (PKCS#8 PBES2 und alte PEM-Verschlüsselung).
- Inject-Cron folgt cronosjs 1.7.1: `L`, `LW`, `nW`, `xL`, `x#n`, Bereiche über das Feldende,
  Jahresfeld, `@yearly` usw.; Tag-des-Monats und Wochentag werden wie dort vereinigt.
  43 Tabellenfälle mit Zeiten, die cronosjs berechnet hat.
- `go-red -import-context <userDir>/context -import-context-flows <userDir>/flows.json`
  übernimmt Global-, Flow- und Node-Kontext aus `localfilesystem` in den Datei-Store.

Abweichungen von Node-RED und vom Plan:

- Benutzernamen (MQTT-Broker, HTTP-Proxy, HTTP Request) bleiben normale Konfiguration und
  werden nicht maskiert; Node-RED führt sie als Credential ohne Maskierung. Import und Export
  setzen sie in Node-REDs `credentials.user`.
- TLS-Config entschlüsselt nur PBES2 mit AES-CBC (PBKDF2, HMAC-SHA1/-SHA256) und die alte
  PEM-Verschlüsselung, nicht PBES1 (DES/RC2).
- Node-REDs hochgeladene Zertifikate in TLS-Config (`certdata`, `keydata`, `cadata`) werden
  zu `certType: "pem"`; daneben gesetzte Dateipfade fallen weg (Warnung), denn Go-RED hat eine
  Quelle für alle drei (Nachtrag 2026-12-18).
- Der Kontext-Import überspringt Nodes in Subflow-Instanzen (ihre IDs sind in Node-RED
  generiert) und meldet sie wie jede andere nicht zuordenbare Datei.
- Fällt eine Cron-Zeit in die Lücke der Sommerzeitumstellung, überspringt Go-RED sie;
  cronosjs feuert zur ersten gültigen Zeit danach.

Nachtrag (2026-12-18): Bei TLS-Config im Modus `pem` stand der private Schlüssel im Klartext in
der Flow-Datei. Er ist jetzt das geheime Feld `keyPem` (mehrzeilig, maskiert); Schema-Version 6
verschiebt ihn aus `key`, das Laden bringt ihn in den Credential-Store, und `ScrubSecrets` läuft
dafür noch einmal über Backups und Quarantäne (die Markierung trägt jetzt eine Versionsnummer).

### Phase 4 — Ausdrücke und Typed Values (L4, L11)

- Entscheidung JSONata: Go-Port prüfen (Abdeckung, Lizenz, Performance) gegen die
  Referenzimplementierung in goja. Benchmark beider Wege vor der Wahl.
  **Entschieden (2026-12-16): Referenzimplementierung (npm `jsonata` 2.3.3, MIT) in goja**,
  Paket `internal/jsonata`. Von 38 Ausdrücken aus Node-RED-Flows wertet sie 37 aus (mit
  `btoa`/`atob` aus Go), `xiatechs/jsonata-go` 30, `blues/jsonata-go` 29; den Ports fehlen
  `%`, die Bindungen `@`/`#`, `$eval`, `$formatInteger`, `$parseInteger`, `$assert`, und
  `$encodeUrlComponent` kodiert falsch. Die Ports sind 50- bis 100-mal schneller (1–5 µs
  gegen 140–610 µs je Auswertung, Zahlen in `docs/PERFORMANCE.md`). Kompatibilität geht
  vor: genau diese Konstrukte machen bestehende Flows sonst nicht übertragbar. Ausgleich:
  einfache Pfade (`payload.temp`) löst das Paket in Go auf (≈ 18 ns); Laufzeiten liegen in
  einem Pool (eine je CPU, je ≈ 3 ms Start), jede mit eigenem Cache kompilierter Ausdrücke.
  Endlose Rekursion bricht mit `U1001` ab (Tiefengrenze 1000), ein abgebrochener Context
  unterbricht die Auswertung.
- Typed Values `jsonata`, `date`, `bin`, `re`; Change/Switch/Inject/Join nutzen sie.

**Status: umgesetzt** (2026-12-16, Branch `claude/fervent-davinci-repg5i`).

- `internal/jsonata`: Referenzimplementierung im goja-Pool, Bindungen `$flowContext`,
  `$globalContext` (beide mit optionalem Store), `$env`, `$clone`; Abbruch über den Context,
  Tiefengrenze gegen endlose Rekursion; Ausdrücke werden prozessweit gecacht.
- `internal/typedvalue`: neue Typen `jsonata`, `date` (`""` Millisekunden, `iso`, `object`),
  `bin` (JSON-Array oder -String), `re`; `Value.Validate` prüft beim Deploy,
  `Value.Evaluate` bindet zusätzliche Variablen. Pfade wie `RED.util`: Indizes und
  Schlüssel in Klammern (`payload.items[0]["a b"]`), beim Schreiben entstehen fehlende
  Arrays und Objekte; verschachtelte Kontext-Schlüssel kopieren jeden Container auf dem Pfad.
- Nodes: Switch (Property als JSONata oder `env`, Operator `jsonata_exp`), Change (Prüfung
  beim Deploy), Inject (typisierte Eigenschaften `props`), Join (Reduce-Modus mit `$A`,
  `$I`, `$N`, Startwert, Fix-up, umgekehrter Reihenfolge), Sort (Schlüssel als JSONata).
  Alle übrigen Nodes mit Typed Values bieten die neuen Typen über `registry.ValueTypes`.
- Import/Export: alle Typen; Inject-`props` (Literale in die Nachricht, übrige Typen in
  `props`; JSON-Payloads werden jetzt dekodiert statt als Text übernommen), Switch,
  Join-Reduce, Sort-`seqKey`.
- Editor: TypedInput mit Textfeld für JSONata und Buffer, Formatliste für Zeitstempel.

Abweichungen von Node-RED und vom Plan:

- **Langsamer als in Node-RED.** 140–610 µs je Auswertung (`docs/PERFORMANCE.md`); einfache
  Pfade laufen ohne JavaScript. Ein Flow mit JSONata in jedem Node schafft wenige tausend
  Nachrichten pro Sekunde und Kern.
- **Kein `$moment`.** Node-RED bindet Moment.js; Datumsfunktionen gehen über JSONatas eigene
  (`$now`, `$toMillis`, `$fromMillis`). Ausdrücke mit `$moment` scheitern mit „not a function“.
- **Regex in Go-Syntax (RE2)** für `re` und Switch `regex`: keine Lookarounds und
  Rückverweise. In JSONata-Ausdrücken gelten JavaScript-Regexe.
- **Join** kennt weiter nur den automatischen Modus und Reduce (beide mit Zeitlimit, das es
  in Node-RED dort nicht gibt und das der Export weglässt); der manuelle Modus (nach
  Anzahl, Zeit, `msg.complete`) wird mit Warnung zum automatischen. **Sort** sortiert nur
  Sequenzen, kein Array innerhalb einer Nachricht.
- **Change** behält `from` als Text oder Regex (wie `fromt` `str`/`re`); andere `fromt`-Typen
  (`msg`, `num`, …) und typisiertes `to` beim Ersetzen fehlen noch.
- Die Editor-Felder prüfen JSONata nicht beim Tippen; ein Syntaxfehler fällt beim Deploy auf.

### Phase 4.1 — JSONata vollständig in Go

Ziel: `internal/jsonata` wertet JSONata ohne JavaScript aus, mit dem Verhalten der
Referenzimplementierung (npm `jsonata` 2.3.3) und dem Tempo der Go-Ports (Ziel: wenige µs je
Auswertung statt 140–610 µs). Kein Hybridbetrieb: die Go-Engine ersetzt die goja-Lösung in
einem Schritt, sobald sie die offizielle Testsuite vollständig besteht.

- Eigene Session, eigener Branch (`claude/parity-phase4.1-jsonata-go`), Basis nach Phase 4.
- Schnittstelle bleibt: `Compile`, `MustCompile`, `Cached`, `Expr.Eval(ctx, input, Bindings)`
  mit `(value, ok, error)`, `Bindings` (`FlowContext`, `GlobalContext`, `Env`, `Extra`),
  `*Error` mit `Code`/`Position`/`Token`/`Message` (die Codes der Referenz, z. B. `T2001`,
  `D3030`, `S0203`, `U1001`), Abbruch über den Context, Tiefengrenze gegen endlose Rekursion.
  Nodes, Typed Values und das Node-RED-Mapping ändern sich nicht.
- Parser (Pratt) und AST wie die Referenz; Auswertung mit Sequenzen und Singleton-Auflösung,
  Filtern, Sortierung, Gruppierung, `%` (Parent), `@`/`#`, Transform `|…|`, Lambdas,
  Closures, partielle Anwendung, Funktionskomposition `~>`, Tail-Call-Optimierung.
- Alle eingebauten Funktionen inklusive `$formatNumber`, `$formatInteger`,
  `$parseInteger`, `$formatDateTime`/`$fromMillis`/`$toMillis` mit Bildmustern, `$eval`,
  `$match`/`$replace`/`$split`/`$contains` mit JavaScript-Regexen (`dlclark/regexp2`).
- JavaScript-Semantik, wo sie sichtbar ist: Zahlenausgabe wie `Number#toString`/
  `toPrecision(15)`, Zeichenlängen und -positionen in UTF-16, Objekte mit erhaltener
  Schlüsselreihenfolge (intern ein eigener Typ, an der Grenze `map[string]any`).
- Abnahme: die offizielle Testsuite (jsonata-js `test/test-suite`, MIT) läuft als Go-Test
  vollständig grün (Ausnahmen nur einzeln begründet im Plan); Vergleichstests mit zufälligen
  Ausdrücken gegen die eingebettete Referenz (nur noch im Testcode); Benchmarks in
  `docs/PERFORMANCE.md`. Danach verlässt `jsonata.min.js` den Laufzeitcode.

**Status: umgesetzt** (2026-12-16, Branch `claude/parity-phase4.1-jsonata-go`).

- `internal/jsonata` ist eine Go-Portierung von jsonata-js 2.3.3: Tokenizer und Pratt-Parser
  mit derselben AST-Nachbearbeitung (Pfade, Stufen, Parent-Slots, Thunks für Tail-Calls),
  Auswertung mit Sequenzen und Singleton-Auflösung, Tupel-Strömen (`@`, `#`, `%`), Filtern,
  Sortierung, Gruppierung, Transform, Lambdas, Closures, partieller Anwendung, `~>`,
  Template-Strings (`«…»`, `<<…>>`) und Trampolin; alle eingebauten Funktionen inklusive
  `$formatNumber`, `$formatInteger`/`$parseInteger`, `$fromMillis`/`$toMillis`/`$now` mit
  Bildmustern, `$eval` und den Matcher-Funktionen mit JavaScript-Regexen (`regexp2`,
  ECMAScript-Modus, Positionen in UTF-16). Zahlen als Text wie `Number#toString`, Objekte mit
  Schlüsselreihenfolge wie JavaScript (Array-Indizes zuerst), Fehler mit den Codes und
  Meldungen der Referenz.
- Öffentliche Schnittstelle unverändert; die bestehenden Tests in `internal/jsonata`,
  `internal/typedvalue` und den Nodes laufen ohne Änderung. Nachrichten werden nicht vorab
  konvertiert, sondern beim Lesen (`norm`), Ergebnisse an der Grenze (`export`).
- Die goja-Lösung ist in einem Schritt ersetzt; `jsonata.min.js` liegt nur noch in
  `internal/jsonata/testdata` und wird nur vom Testcode geladen (`reference_test.go`), goja
  ist nicht mehr Teil des Paket-Builds.
- Abnahme: die offizielle Testsuite (`testdata/test-suite`, 2020 Fälle, MIT, Herkunft im
  README) läuft als `TestOfficialSuite` vollständig grün, ohne Ausnahmen.
  `TestRandomExpressionsMatchTheReference` vergleicht 3000 zufällige Ausdrücke (Pfade,
  Operatoren, Funktionen, Transform, Templates, `$eval`, Datumsbilder) mit der Referenz in
  goja; geprüft vor dem Commit mit zehn Seeds ohne Abweichung. Benchmarks in
  `docs/PERFORMANCE.md`: 0,8–2,9 µs statt 140–610 µs je Auswertung.

Abweichungen von der Referenz:

- **Reihenfolge bei mehreren Fehlern.** Die Referenz wertet die Elemente von Array- und
  Objektkonstruktoren verschränkt aus (`Promise.all`); schlagen mehrere fehl, meldet sie
  unter Umständen einen späteren. Go wertet von links nach rechts aus und meldet den ersten.
  Das Ergebnis ohne Fehler ist gleich; der Vergleichstest überspringt nur solche Fälle.
- **Zirkuläre Ergebnisse.** Ein Transform kann ein Objekt in sich selbst einhängen
  (`$ ~> |payload|{'x': $}|`). Die Referenz gibt das zirkuläre Objekt zurück, `Eval` meldet
  einen Fehler (eine Nachricht mit Zyklus ließe sich ohnehin nicht klonen oder senden);
  Lesen über den Zyklus hinweg funktioniert wie in der Referenz.
- **Zeichenketten sind UTF-8.** Einzelne Surrogate (aus `"\ud83d"` oder `$split(s, "")` auf
  Emoji) werden zu U+FFFD. Längen und Teilstrings zählen wie die Referenz Codepoints,
  Regex-Positionen UTF-16-Einheiten.
- **Groß-/Kleinschreibung** folgt Go (`strings.ToUpper`/`ToLower`) mit den Sonderfällen `ß`,
  `ŉ` und `İ`; seltene kontextabhängige Regeln von JavaScript (griechisches Schluss-Sigma)
  fehlen.
- **Eingaben aus Go-Maps** haben keine Reihenfolge; Schlüssel werden sortiert gelesen
  (Array-Indizes zuerst). Was ein Ausdruck selbst baut, behält die Reihenfolge.
- **`$toMillis` ohne Bild** liest Zeitangaben ohne Offset in der lokalen Zeitzone (wie
  `Date.parse`); Zeitangaben mit Offset oder nur mit Datum sind UTC.
- Gegenüber der goja-Lösung in Go-RED: `$base64encode` verhält sich wie in Node-RED
  (Node.js `Buffer`, das untere Byte jedes Zeichens) statt mit einem Fehler bei Zeichen über
  U+00FF abzubrechen; die Tiefengrenze 1000 zählt verschachtelte Auswertungsschritte wie
  zuvor, eine endlose Endrekursion läuft bis zum Abbruch über den Context.

Vorschlag `regexp2` für Typed Value `re` und Switch `regex` (nicht umgesetzt): Node-RED
nimmt dort JavaScript-Regexe; Go-RED nimmt RE2 (keine Lookarounds, keine Rückverweise,
andere Syntax für benannte Gruppen). Mit `regexp2` im ECMAScript-Modus, wie ihn
`internal/jsonata` jetzt nutzt, würden importierte Flows gleich matchen. Dagegen spricht:
`TypeRegexp` liefert heute `*regexp.Regexp` (Change und Switch nutzen dessen API), ein
Wechsel ändert also die Schnittstelle von `internal/typedvalue` und zwei Nodes, und
`regexp2` garantiert keine lineare Laufzeit (katastrophales Backtracking), braucht also
einen `MatchTimeout`. Vorschlag: eigener Schritt nach dem Merge von Phase 5, mit
`MatchTimeout` (z. B. 1 s), Fehlermeldung bei Zeitüberschreitung und einem Hinweis in der
Node-Doku; Regexe, die schon heute gültig sind, matchen in beiden Engines gleich, nur die
zusätzlichen JavaScript-Konstrukte werden neu möglich.

### Phase 5 — Routing und Deploy (L9, L12)

- Link Out über Flows hinweg, `link call` mit Rückgabe und Timeout.
- Deploy-Modi *Full*, *Modified Flows*, *Modified Nodes*; Revision und Konflikterkennung.

**Status: umgesetzt** (2026-12-16).

- **Links:** Ziele in anderen Flows heißen `flowId:nodeId` und müssen `link in`-Nodes auf
  oberster Ebene eines laufenden Flows sein. Die Engine veröffentlicht die laufenden Flows in
  einer atomaren Tabelle, damit Nodes ohne Engine-Sperre zustellen. Neuer Node `link call`
  (statisch oder `msg.target` nach ID oder Name, Timeout mit fangbarem Fehler), Link Out mit
  Modus `return`. `GET /api/links` speist die Auswahl im Editor. Der Node-RED-Import
  übersetzt Ziele auf anderen Tabs in die neuen Flow-IDs, der Export entfernt den Flow-Teil.
- **Deploy-Modi:** `POST /api/flows/{id}/deploy?mode=nodes` und `POST /api/deploy {mode:
  full|flows|nodes}`. Beim Modus `nodes` laufen unveränderte Nodes mit ihrem Zustand weiter
  (MQTT-Verbindungen, Timer, Intervalle); ersetzt werden neue, entfernte, geänderte Nodes und
  solche, deren Konfiguration auf sie verweist. Verbindungen werden ohne Neustart umgehängt.
  Der Editor bietet im Deploy-Menü „alle geänderten Flows“, „alle laufenden Flows neu
  starten“ und die Wahl des Modus (im Browser gespeichert).
- **Revision:** Jeder `Flow` trägt `revision`. Speichert der Editor auf einer älteren
  Revision, antwortet der Server mit `409`; der Editor führt beide Stände zusammen
  und fragt nur, was beide verschieden geändert haben (seit dem Projektmodus). Das Verschieben eines Tabs gilt nicht mehr als Änderung.
- Beim Testen behoben: zwei wackelnde Engine-Tests (ein Catch-Ersatz, der nicht auf seine
  Anmeldung warten ließ; ein Zähler-Test, der zwei Nachrichten gleichzeitig schickte).

Abweichungen von Node-RED und vom Plan:

- **Modified Nodes mit Einschränkungen:** Ändern sich Name, Umgebung, Nebenläufigkeit oder
  Gruppen eines Flows oder enthält er Subflow-Instanzen, startet der ganze Flow neu.
  Node-RED startet auch dann nur die betroffenen Nodes neu.
- **Scheitert ein Teil-Deploy** (ein neuer Node lässt sich nicht anlegen), läuft der Flow
  in der alten Fassung weiter. Beim vollen Deploy steht er danach still mit Status `error`.
- **Deploy über alle Flows** umfasst die laufenden und die mit gescheitertem Deploy.
  Entwürfe startet nur „Diesen Flow deployen“; Node-RED kennt keine Entwürfe.
- **Konflikterkennung pro Flow**, nicht über den ganzen Arbeitsbereich wie Node-REDs `rev`.
  Offene Tabs übernehmen fremde Änderungen von selbst.
- **`link call` dynamisch** sucht Namen erst im eigenen Scope, dann in allen laufenden
  Flows; ein mehrdeutiger Name ist ein Fehler wie in Node-RED.

### Phase 6 — Kompatible Admin-API und Benutzer (L14, L15)

- Node-RED-Admin-API v2 (`/flows` mit `rev`, `/flow/:id`, `/nodes`, `/context`) neben der
  eigenen API, gleiche Middleware.
- `/context/global`, `/context/flow/:id`, `/context/node/:id[/:key]` mit `?store=`: lesen
  über `registry.ContextStorage`, Löschen eines Schlüssels; Werte wie Node-RED
  (`{msg, format}` je Store). Dafür braucht `ContextStorage` eine Auflistung der Scopes, die
  Engine eine Methode, die Kontext außerhalb eines Deploys öffnet. Credentials bleiben auch in
  `/flows` maskiert (`credentials: {has_password: true}` wie Node-RED).
- `adminAuth`: Benutzer mit bcrypt-Passwörtern, Rollen `read`/`*`, Tokens; optional OIDC.

**Status: umgesetzt** (2026-12-18, Branch `claude/fervent-davinci-repg5i`).

- **Benutzer:** `adminAuth` in der YAML-Konfiguration wie in Node-REDs `settings.js`
  (`type: credentials`, `users` mit bcrypt-Hash und `permissions`, `default` für Anonyme,
  `sessionExpiryTime`). Hashes aus Node-RED (`$2a$`/`$2b$`) gelten unverändert;
  `go-red -hash-password` erzeugt neue. Anmeldung über `POST /auth/token` (Node-REDs
  Password-Grant, Clients `node-red-editor` und `node-red-admin`), Abmelden über
  `/auth/revoke`. Tokens liegen nur als SHA-256-Hash in `<dataDir>/.sessions.json` und
  überstehen einen Neustart. Ein `read`-Benutzer darf nur lesen (`403` sonst); das statische
  Token bleibt daneben gültig und hat volle Rechte.
- **Editor:** Anmeldedialog mit Benutzername und Passwort, wenn der Server Benutzer kennt
  (sonst wie bisher das Token); im Menü „Angemeldet als …“ und „Abmelden“. Ein
  Playwright-Test läuft gegen einen zweiten Server mit Benutzern.
- **Admin-API:** `GET`/`POST /flows` (v1 und v2 mit `rev`, `Node-RED-Deployment-Type`
  `full`, `flows`, `nodes`, `reload`), `GET`/`POST`/`PUT`/`DELETE /flow/:id`, `GET /nodes`
  (JSON), `GET /settings`, alles hinter derselben Middleware. Gespeicherte Geheimnisse
  erscheinen als `credentials.has_<feld>` und bleiben erhalten, wenn ein Client sie nicht
  mitschickt. Ein Browser-Aufruf von `/flow/:id` bekommt weiterhin den Editor.
- **Kontext:** `GET /context/global|flow/:id|node/:id[/:key]` mit `?store=` und `DELETE` eines
  Schlüssels, Werte als `{msg, format}` wie Node-RED. Die Engine öffnet dafür dieselben Stores,
  die die Nodes benutzen (`OpenContext`); eine Auflistung der Scopes im Store war nicht nötig.

Abweichungen von Node-RED und vom Plan:

- **Keine eigenen Strategien** (`adminAuth.type: strategy`, Passport); Benutzer kommen aus der
  Konfiguration oder über einen OIDC-Anbieter (`adminAuth.oidc`, nach Phase 9 ergänzt). Kein `tokens`-Callback für eigene Token-Prüfung.
- **Nur die Rechte `*` und `read`** (dazu `dashboard:<id>` und `dashboard:<id>:operate`). Feinere Scopes wie `flows.read` werden beim Start
  abgelehnt, statt still ignoriert zu werden.
- **Kein `httpAdminRoot`:** Die Admin-API liegt immer an der Wurzel.
- **`/nodes`** antwortet nur mit JSON; Module installieren, aktivieren oder entfernen geht
  nicht (`400 not_supported`), Node-REDs Editor-HTML gibt es nicht. `PUT /flow/global` fehlt.
- **Deaktivierter Tab = gestoppter Flow.** Go-RED kennt keine deaktivierten Flows; ein Tab mit
  `disabled: true` wird gespeichert, aber nicht gestartet.
- **Alte IDs mit Punkt** (`1a2b.3c4d`) werden zu Flow-IDs mit `-`, weil Flow-IDs keinen Punkt
  erlauben; die Zuordnung ist stabil.
- **Kontext:** nur Schlüssel der obersten Ebene (`a.b` ist der Schlüssel `a.b`); Nodes in
  Subflow-Instanzen sind nicht erreichbar.
- **`POST /flows` ist nicht atomar:** Scheitert der Deploy eines Flows, sind die übrigen
  schon gespeichert und deployt; die Antwort ist dann `400 deploy_failed`.

### Phase 7 — Erweiterbarkeit und Nodes (L5, L13)

- Entscheidung Erweiterungsmodell: Go-Plugins (eingeschränkt), externe Prozesse über ein
  Protokoll, oder JS-Nodes in goja für einfache Contrib-Nodes. Prototyp vor Entscheidung.
- Nodes: `link call` (Phase 5), E-Mail, Serial, SQLite, Feed; Dashboard als eigener Plan.
- Unbekannte Typen: als Platzhalter deploybar machen (Nachrichten verwerfen, Warnung).

**Status: umgesetzt** (2026-12-21, Branch `claude/fervent-davinci-repg5i`); das
Erweiterungsmodell ist ein Prototyp.

- **Unbekannte Typen: umgesetzt.** Solche Nodes laufen als Platzhalter (`missingNode` in der
  Engine): Nachrichten werden verworfen, einmal gewarnt, Complete-Nodes feuern nicht. Import
  und Export erhalten alle Ausgänge und die Config-Nodes, auf die sie verweisen; Credentials
  unbekannter Typen werden weiterhin nicht übernommen. Node-RED startet Flows mit fehlenden
  Typen dagegen gar nicht.
- **Erweiterungsmodell: externe Prozesse** (`internal/extension`, `docs/EXTENSIONS.md`).
  JSON-Zeilen über stdin/stdout, in jeder Sprache, nur über die Konfigurationsdatei
  einzuschalten; ein abgestürzter Prozess wird neu gestartet und reisst den Server nicht mit.
  Messwerte in `docs/PERFORMANCE.md`: rund 70 000 Nachrichten/s, 0,12 bis 0,14 ms für eine
  einzelne. Damit ist die Geschwindigkeit kein Grund für Go-Plugins oder goja.
- **Contrib-Nodes aus npm** laufen in `extensions/node-red-host/host.js` (Node.js). Erprobt
  mit `node-red-contrib-moment`, `node-red-node-random` und `node-red-node-feedparser`.
  Grenzen des Prototyps: generiertes Formular statt des eigenen Dialogs, kein
  `RED.httpNode`/`httpAdmin` (also kein Dashboard), eigener flüchtiger Kontext, keine
  eingebauten Config-Nodes, feste Anzahl Ausgänge. Module installiert man selbst mit npm.
- **Nodes E-Mail, Serial, SQLite, Feed: eingebaut**, mit den Typ- und Feldnamen von Node-RED
  (`e-mail`, `e-mail in`, `serial-port`, `serial in`, `serial out`, `serial request`,
  `sqlitedb`, `sqlite`, `feedparse`), Import und Export inbegriffen. Abweichungen:
  - E-Mail: kein `e-mail mta` (eigener Mailserver); Anhänge nur mit Inhalt, nicht als `path`;
    das Passwort geht nur verschlüsselt an den SMTP-Server (ausser localhost); `e-mail in`
    hat immer einen Eingang; Absender und Empfänger in `msg.header` sind Text, keine Objekte.
  - Serial: kein `serial control`, kein `msg.count`; CTS und DSR sind Eingänge und nicht
    setzbar; die Liste der vorhandenen Anschlüsse fehlt im Editor. Getestet mit einem
    Pseudo-Terminal, nicht mit echter Hardware.
  - SQLite: keine ladbaren Erweiterungen (`msg.extension`); Text in `DATE`-, `DATETIME`- und
    `TIMESTAMP`-Spalten kommt als `YYYY-MM-DD HH:MM:SS` zurück.
  - Das Programm wächst dadurch von 25 auf 31 MB (`-s -w`), vor allem durch SQLite.
- **In Arbeit:** Dashboard (Phasen D1 bis D6 fertig: Datenpunkte, Ansicht, Bedienen, Editor, Verlauf, Rechte und Geräte, Hinweise, Fragen und eigene Kacheln), siehe [`DASHBOARD_PLAN.md`](DASHBOARD_PLAN.md).

### Phase 8 — Editor-Parität (L16–L18)

- Kontext-Tab (Node, Flow, Global, je Store; Aktualisieren und Löschen von Schlüsseln) auf der
  REST-Seite von Phase 6.
- Inject-Zeitplan im Editor: Wochentage als Checkboxen statt Cron-Liste, Uhrzeit-Picker,
  Vorschau der nächsten fünf Ausführungen (Server berechnet sie mit `inject.Cron`, z. B.
  `GET /api/nodes/inject/schedule?…`), Validierung des Cron-Ausdrucks schon im Formular.
- Flowübergreifende Suche, Diff vor Deploy, Bibliothek, Config-Node-Verwaltung.
- Projects (Git) als letzter Schritt.

**Status: umgesetzt** (2026-12-22, Branch `claude/fervent-davinci-repg5i`), Projects ohne
Branches und Remotes.

- **Kontext-Tab:** Werte des ausgewählten Nodes, des offenen Flows und des globalen Kontexts je
  Store, mit Aktualisieren und Löschen. Nodes in Subflow-Instanzen fehlen (wie in der REST-API).
- **Inject-Zeitplan:** Wochentage als Checkboxen, Uhrzeit-Picker, die nächsten fünf Zeitpunkte in
  Serverzeit (`GET /api/nodes/inject/schedule`). Ein ungültiger Zeitplan sperrt „Done“.
- **Suche** über alle Flows und Subflows (Ctrl+Shift+F, `GET /api/search`), auch in den
  Einstellungen der Nodes, nie in Geheimnissen. Filter: `type:`, `is:disabled`, `uses:<id>`.
- **Diff vor Deploy** im Deploy-Menü: Nodes, Verbindungen, Gruppen und Einstellungen gegen den
  laufenden Stand.
- **Config-Nodes:** Tab mit allen Config-Nodes und ihrer Verwendung. In Go-RED gehören sie zu
  einem Flow; globale Config-Nodes wie in Node-RED gibt es weiterhin nicht.
- **Bibliothek** für Flow-Teile, Funktionscode und Templates im Datenverzeichnis. Eigenes
  Format; Node-REDs `/library`-Endpunkte gibt es nicht.
- **Projects:** eine Git-Ablage pro Datenverzeichnis (`<dataDir>/project`, go-git, kein
  installiertes Git nötig): Versionen speichern, vergleichen, einzelne Flows wiederherstellen.
  Geheimnisse stehen nicht darin. Abweichungen: ein Projekt statt mehrerer, keine Branches,
  keine Remotes (Push und Pull gehen mit dem Git-Programm im Ordner), kein Zusammenführen.
  Das Programm wächst dadurch von 31 auf 35 MB (`-s -w`).

### Phase 9 — Projektmodus (L16) — fertig

Versionen gibt es seit Phase 8. Jetzt kommen Branches, Zusammenführen und der Abgleich mit
einem Git-Server dazu, alles im Editor und ohne installiertes Git.

- **Zusammenführen nach Inhalt, nicht nach Zeilen** (`internal/flowmerge`): Verglichen werden
  Nodes, einzelne Einstellungen, Verbindungen, Gruppen und Kacheln. Ein Konflikt entsteht nur,
  wenn beide Seiten dieselbe Einstellung verschieden ändern. Mehrzeilige Texte (Function-Code)
  werden zeilenweise zusammengeführt; haben beide dieselben Zeilen geändert, wählt man je Stelle
  meine, andere oder beide. Verschobene Nodes sind nie ein Konflikt.
- **Ein Knopf „Synchronisieren“:** speichern, holen, zusammenführen, senden. Nachgefragt wird
  nur bei Konflikten: meine, andere oder selbst schreiben.
- **Branches** anlegen, wechseln, zusammenführen, löschen. Einzelne Versionen rückgängig machen
  oder übernehmen, das ganze Projekt auf eine Version zurücksetzen.
- **Vergleich auf dem Canvas** in Farbe, zusätzlich zur Liste.
- **Nichts geht verloren:** Geheimnisse, Verläufe der Datenpunkte und Rechte der Geräte
  überstehen einen Branch-Wechsel. Laufende Flows ändern sich erst beim Deploy; nur ein Flow,
  den es im anderen Branch nicht gibt, wird gestoppt, nach Rückfrage.
- **Nicht dabei:** mehrere Projekte je Server, SSH, Tags. Der Flow-Kontext eines Flows, den der
  andere Branch nicht hat, geht beim Wechsel verloren.

---

## 3. Reihenfolge und Abhängigkeiten

| Phase | Inhalt | Hängt ab von |
|---|---|---|
| 0 | Bereinigung, stabile Basis | – |
| 1 | Node-API, Function-Node | 0 |
| 2 | Subflows, Gruppen, Env | 0, 1 |
| 3 | Cron, Kontext-Stores, Credentials | 0 |
| 3.1 | Nacharbeiten: Backups bereinigen, Kontext aufräumen, Node-RED-Credentials, weitere Geheimnisse, Cron-Lücken | 3 |
| 4 | JSONata, Typed Values | 0 |
| 4.1 | JSONata vollständig in Go | 4 |
| 5 | Link über Flows, Deploy-Modi | 1, 2 |
| 6 | Admin-API, Benutzer | 3, 3.1, 5 |
| 7 | Erweiterbarkeit, Nodes | 1 |
| 8 | Editor-Parität | 2, 3 |
| 9 | Projektmodus: Branches, Zusammenführen, Git-Server | 8 |

Phasen 3 und 4 können nach Phase 0 parallel zu 1 und 2 laufen, Phase 3.1 parallel zu 4, Phase 4.1
parallel zu 5 (die Schnittstelle von `internal/jsonata` bleibt fest).

**Zusammenführung von Phase 2 und Phase 3** (erledigt 2026-12-08, Merge `18c01be`, Ergebnis
unter Phase 3). Die Prüfpunkte waren:

- Konflikte in `internal/engine/engine.go` (`Deploy`, `deployLocked`, `UpdateFlow`,
  `DeleteFlow`, `GetFlow`/`GetAllFlows`), `internal/engine/runtime.go` (`newNodeRuntime`
  mit der `Context`-Option, `plan()`) und `internal/nodered/mapping.go`.
- Subflow-Instanzen: Node-Kontext über `nodeContextID(flowID, präfixierte ID)`; Aufräumen
  (Phase 3.1, `Clean`) muss die präfixierten IDs kennen, sonst löscht es den Kontext der
  Instanzen.
- Geheimnisse in Subflow-Definitionen: `SecretFields`-Maskierung, `CredentialFlowStore` und
  `ExportFlow` müssen auch die Nodes in Subflow-Definitionen erfassen (je nach Modell aus
  Phase 2 eigene Datei oder Teil des Flows).
- Schema-Version 5 kommt aus Phase 2; Phase 3 hat keine Migration und braucht keine.
- Abnahme: `make check` und Playwright grün; ein Test mit einem Subflow, der einen
  MQTT-Broker mit Passwort und einen Function-Node mit `flow.set(…, "file")` enthält.

## 4. Definition of Done

- Ein Referenz-Set echter `flows.json` (in `internal/nodered/testdata/`, mit Subflows, Gruppen,
  Function mit mehreren Ausgängen, JSONata, Cron-Inject, MQTT mit Credentials) importiert ohne
  Warnung, deployt und verhält sich in Ende-zu-Ende-Tests wie in Node-RED.
- Ein Skript gegen die Node-RED-Admin-API (`GET/POST /flows`) läuft unverändert.
- `make check` grün; `docs/PROTOCOL.md` und die README-Feature-Matrix beschreiben den Stand.
