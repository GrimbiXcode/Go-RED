# Go-RED: Plan für das Dashboard

Stand: 2026-12-22, Basis `63180e2`. **Status: D0 freigegeben, D1 bis D6 fertig, D7 entfällt.**
Alles unter „Konzept“ beschreibt Absichten; was gebaut ist, steht bei den Phasen und in
`docs/PROTOCOL.md`.

**Ziel:** Bedienoberflächen für Flows, die man auf dem Handy, am Wandtablet und am großen
Bildschirm gern benutzt. Kein Nachbau des Node-RED-Dashboards: eigenes Modell, eigenes
Aussehen, und an den Stellen besser, an denen Node-RED-Nutzer regelmäßig hängen bleiben.

**In einem Satz:** *Flows liefern Datenpunkte, Dashboards zeigen sie. Im Normalzustand ist das
Bild ruhig, Farbe bedeutet Handlungsbedarf, und kein Schalter behauptet etwas, das nicht
bestätigt ist.*

---

## 1. Was am Node-RED-Dashboard stört

Grundlage: Dokumentation und Forum zu FlowFuse Dashboard 2 (Quellen am Ende). Forenbeiträge
sind Einzelberichte, zum Teil von 2024/2025. In D0 haben wir die Punkte an einer aktuellen
Installation nachgeprüft (Ergebnis in 1.1).

| # | Schwachstelle | Beleg | Unsere Antwort |
|---|---|---|---|
| W1 | **Ein Widget ist ein Node im Flow.** Denselben Wert zweimal zeigen heißt zwei Nodes; Umgestalten der Seite ist eine Änderung am Flow samt Deploy | Aufbau von Dashboard 2; der Layout-Editor speichert in den Flow [1] | Datenpunkte trennen Flow und Darstellung (2.1) |
| W2 | **Schalter und Wirklichkeit laufen auseinander.** In der Grundeinstellung zeigt der Schalter nach dem Klick „ein“, egal ob etwas geschaltet hat; mit *Passthrough* und Rückführung entsteht eine Endlosschleife | 1.1, [2], [3], [4] | Soll und Ist sind getrennt, mit Bestätigung (2.3) |
| W3 | **Diagramme sind nach einem Neustart leer**, wenn man die Daten nicht selbst sichert und wieder einspielt | [5], [6] | Verlauf gehört zum Datenpunkt und liegt auf dem Server (2.5) |
| W4 | **Layout ist mühsam.** Ein grafischer Editor existiert, aber Zeilen richten sich nach dem höchsten Widget, Gruppen lassen Lücken, Höhen sind Vielfache von 48 px | [1], [7], [8], [9] | Layout nach Inhalt, kein Pixelraster (2.6) |
| W5 | **Alte Werte sehen aus wie aktuelle.** Ein seit Stunden stummer Sensor zeigt weiter seine letzte Zahl | 1.1 | Jeder Wert kennt sein Alter (2.4) |
| W6 | **Mehrere Benutzer sind Handarbeit.** Ob eine Nachricht an alle oder einen geht, hängt an `msg._client`; geht es unterwegs verloren, sehen es alle | [10], [11] | Werte sind immer gemeinsam, Ansichten immer privat; Rechte pro Dashboard (2.7) |
| W7 | **Bunt statt lesbar.** Gauges und Farben ohne Bedeutung; der Blick findet die Störung nicht | eigene Einschätzung | Gestaltungsregeln (3) |
| W8 | **Befehle ohne Verbindung werden nachgeholt.** Bedienelemente bleiben frei; ein Klick geht nach dem Wiederverbinden doch noch an den Flow | 1.1 | Gesperrt ohne Verbindung, nie zwischengespeichert (2.3, 2.4) |

Dazu eine Hürde am Anfang: Bis der erste Wert zu sehen ist, braucht es Page, Group, Theme und
Widget. Bei uns genügt ein Klick auf den Node (2.2).

### 1.1 Nachgeprüft

Node-RED 4.1.20 mit `@flowfuse/node-red-dashboard` 1.41.0, 2026-12-22, Testflow mit Schalter,
Text und Diagramm, bedient über Chromium:

| # | Ergebnis |
|---|---|
| W1 | bestätigt: Layout und Widgets stehen im Flow, der Layout-Editor schreibt per `PATCH …/flows` |
| W2 | bestätigt: Schalter ohne jede Verbindung zeigt nach dem Klick in **beiden** offenen Browsern „ein“. Mit Passthrough und Rückführung (1 ms Verzögerung): ein Klick, 2072 Durchläufe in 3 s. Passthrough ist in der Grundeinstellung aus |
| W3 | bestätigt: nach dem Neustart sind Diagramm, Textwert und Schalterstellung weg |
| W4 | bestätigt: Gruppe mit 118 px neben einer mit 598 px lässt 480 px leer; die nächste beginnt erst darunter. Ziehen im Layout-Editor gibt es |
| W5 | bestätigt: Werte zeigen kein Alter; auch bei beendetem Server bleibt der letzte Wert unverändert stehen, dazu eine Meldung „Connection Lost“ |
| W6 | teilweise: nur `ui-notification` und `ui-control` beachten in der Grundeinstellung den Client, alles andere geht an alle. Den Verlust von `_client` haben wir nicht nachgestellt |
| W7 | nicht messbar, bleibt Einschätzung |
| W8 | neu gefunden: Klick bei beendetem Server zeigt „ein“ und erreicht den Flow nach dem Neustart |

Geladen wurden für die Testseite 4,3 MB (unkomprimiert, mit Schriften).

## 2. Konzept

### 2.1 Datenpunkte

Ein **Datenpunkt** ist ein benannter Wert auf dem Server, unabhängig davon, wer ihn schreibt
oder anzeigt.

| Feld | Beispiel | Wirkung |
|---|---|---|
| Pfad | `wohnzimmer/temperatur` | eindeutig, gruppiert in Listen und Suche |
| Name | Temperatur Wohnzimmer | Beschriftung |
| Art | Zahl, Ja/Nein, Text, Auswahl, Tabelle, Bild | bestimmt, welche Darstellungen passen |
| Einheit, Stellen, Bereich | °C, 1, 10–30 | einmal festgelegt, überall gleich formatiert |
| Grenzen | Warnung ab 26, Alarm ab 30 | Zustand *normal / Warnung / Alarm* |
| Erwartet alle | 5 min | danach gilt der Wert als veraltet |
| Verlauf | 30 Tage | siehe 2.5 |
| Bedienbar | nein | erlaubt Befehle, siehe 2.3 |

- Definition an einer Stelle: `<dataDir>/points.json` mit `schemaVersion`. Punkte gelten über
  alle Flows hinweg; Config-Nodes passen dafür nicht, sie gehören in Go-RED zu einem Flow.
- Angelegt wird ein Punkt nebenbei im Node-Dialog: Pfad eintippen, Art wird aus der ersten
  Nachricht vorgeschlagen. Eigene Verwaltung als Tab im Editor, mit „wird verwendet in“.
- Flow-Export nimmt die Definitionen der verwendeten Punkte mit, der Import legt fehlende an
  und überschreibt vorhandene nie ohne Rückfrage.
- Geheimnisse haben in Datenpunkten nichts verloren; ein Punkt ist für jeden sichtbar, der ein
  Dashboard damit öffnen darf.

### 2.2 Nodes

Vier Nodes statt einer Palette voller Widgets, Kategorie `dashboard`:

| Node | Aufgabe |
|---|---|
| **point** | schreibt eine Nachrichteneigenschaft als Ist-Wert in einen Datenpunkt |
| **command** | gibt aus, was jemand bedient hat: Wert, Punkt, Benutzer, Zeit |
| **notify** | Hinweis an alle oder an einen Benutzer, mit Stufe und Ablaufzeit |
| **ask** | stellt eine Frage (Ja/Nein, Auswahl, Formular) und gibt die Antwort oder den Zeitablauf auf einem eigenen Ausgang aus |

**Der schnelle Weg:** Rechtsklick auf Node oder Leitung → „Auf Dashboard zeigen“. Das legt
`point`-Node, Datenpunkt und passende Darstellung in einem Schritt an, rückgängig mit einem
Undo im Flow.

### 2.3 Bedienen mit Bestätigung

Ein bedienbarer Punkt hat **Soll** und **Ist**. Ist kommt nur von `point`, Soll nur aus der
Bedienung. Damit kann keine Schleife entstehen: `point` löst nie `command` aus.

1. Tippen: Der Schalter zeigt sofort „wird geschaltet“, nicht „ein“.
2. `command` gibt den Befehl in den Flow, der Flow schaltet das Gerät.
3. Die Rückmeldung über `point` bestätigt; der Schalter zeigt den neuen Zustand.
4. Bleibt sie aus (Vorgabe 5 s), fällt der Schalter auf Ist zurück und sagt „nicht bestätigt“.

Geräte ohne Rückmeldung: Der Punkt bekommt „ohne Rückmeldung“; der Befehl wird direkt zum
Ist-Wert, erkennbar an einem kleinen Zeichen. Hört kein laufender Flow zu, lehnt der Server den
Befehl mit einer verständlichen Meldung ab. Befehle werden **nie** zwischengespeichert und
später nachgeholt. Heikle Punkte verlangen Bestätigen oder Halten.

### 2.4 Ehrliche Werte

- Jeder Wert trägt Zeitstempel und Zustand: *aktuell, veraltet, kein Wert*. Veraltete Werte
  werden blass und zeigen ihr Alter („vor 3 h“).
- Reißt die Verbindung zum Server ab, sagt die Seite das deutlich, alle Werte gelten als
  veraltet und Bedienelemente sind gesperrt. Nach dem Verbinden kommt ein voller Stand.
- Gestoppter Flow: Seine Punkte werden als „Quelle gestoppt“ markiert.

### 2.5 Verlauf

- Pro Punkt einschaltbar, Aufbewahrung in Tagen, Vorgabe aus. Gespeichert in
  `<dataDir>/history.db` (SQLite ist bereits im Programm); geschrieben wird gebündelt, damit
  eine SD-Karte nicht leidet.
- `GET /api/points/{path}/history?from=&to=&buckets=` verdichtet auf dem Server zu
  Minimum/Maximum/Mittel je Abschnitt. Der Browser bekommt so viele Punkte, wie er zeichnen
  kann; Spitzen bleiben sichtbar.
- Diagramme brauchen nur den Punkt, keine eigene Datenhaltung im Flow.
- Kein Ersatz für eine Zeitreihendatenbank: feste Obergrenzen für Aufbewahrung und Größe.

### 2.6 Layout nach Inhalt

- **Dashboard → Abschnitt → Kachel.** Kein Pixelraster, keine Höhen. Eine Kachel wählt aus
  *klein, breit, groß*. Ein Abschnitt ist **ein Blatt mit feinen Linien** statt einzelner Karten;
  Kacheln wachsen, bis die Reihe voll ist, darum gibt es darin keine Lücken. Umbruch nach
  verfügbarem Platz (Container Queries), nicht nach Gerätetyp.
- Handy: automatisch einspaltig in derselben Reihenfolge. „Auf kleinem Bildschirm zuerst“ holt
  Wichtiges nach oben. Mehr Sonderfälle gibt es bewusst nicht.
- Bearbeitet wird **im Dashboard selbst mit echten Werten**: ziehen, Größe wählen, Darstellung
  wechseln. Alles geht auch mit der Tastatur; Undo wie im Flow-Editor.
- Entwurf und veröffentlichter Stand sind getrennt wie bei Flows. Veröffentlichen berührt
  keinen Flow, kein Deploy nötig.
- Mehrere Dashboards mit eigener Adresse (`/d/<id>`). Ablage `<dataDir>/dashboards/<id>.json`,
  mit Versionen aus `internal/history` und Schutz vor gleichzeitigem Bearbeiten (`revision`).

### 2.7 Benutzer und Geräte

- **Werte sind gemeinsam, Ansichten privat.** Gewählter Zeitraum, offene Seite und Hell/Dunkel
  bleiben im Browser. Es gibt keine Werte „nur für einen Client“; wer das braucht, nutzt einen
  Punkt pro Benutzer oder `ask`.
- Neue Rechte neben `*` und `read`: `dashboard:<id>` (ansehen) und `dashboard:<id>:operate`
  (bedienen). Ein solcher Benutzer sieht **keine** Flows, keinen Kontext, kein Debug.
  Achtung: `read` öffnet heute auch den Editor lesend und reicht dafür nicht.
- **Wandtablet:** ein eigener, widerrufbarer Gerätezugang, gekoppelt über einen Code, den ein
  Administrator bestätigt. Kein Passwort auf dem Gerät, kein Token in der Adresse.
- **Wer hat was bedient:** letzte Befehle je Punkt mit Benutzer, Zeit, Wert und Ergebnis.

### 2.8 Darstellungen

| Zuerst | Danach |
|---|---|
| Wert (mit kleinem Verlauf), Zustand, Schalter, Taster, Regler, Auswahl, Text | Diagramm mit mehreren Punkten, Tabelle, Formular, Bild/Kamera, Zustandsband über die Zeit, eigene Kachel |

Dieselbe Darstellung passt sich ihrer Größe an: *klein* zeigt die Zahl, *breit* den Verlauf
dazu, *groß* das Diagramm mit Achsen. Ein Rundinstrument gibt es zunächst nicht; ein Balken mit
Grenzen zeigt dasselbe auf weniger Platz.

**Eigene Kachel:** HTML/JS in einem `iframe` mit `sandbox` ohne `allow-same-origin`, Austausch
nur über `postMessage` mit den freigegebenen Punkten. Fremder Code kommt nie an Sitzung oder API.

## 3. Eigener Charakter

1. **Ruhig, wenn alles gut ist.** Normalzustand in neutralen Tönen. Bernstein nur für Warnung,
   Rot nur für Alarm, Akzent nur für Bedienbares. Die ganze Kachel färbt sich, nicht ein Punkt;
   auch Diagrammlinien sind neutral. Farbe steht nie allein, immer mit Zeichen und
   Text.
2. **Die Zahl ist der Held.** Große Ziffern gleicher Breite, Einheit klein daneben, Beschriftung
   leise. Werte springen nicht, wenn sie sich ändern.
3. **Was wichtig ist, meldet sich.** Eine Zeile oben fasst zusammen: „Alles in Ordnung“ oder
   „2 Hinweise“, mit Sprung zur Kachel.
4. **Mit dem Daumen bedienbar.** Ziele mindestens 44 px, keine Funktion nur über Hover, keine
   versehentliche Bedienung beim Scrollen.
5. **Bewegung erklärt, sie schmückt nicht.** Nur Zustandswechsel, unter 200 ms, aus bei
   `prefers-reduced-motion`.
6. **Erkennbar Go-RED:** Schrift und Farb-Tokens des Editors, hell und dunkel. Anpassbar sind
   Akzentfarbe, Logo und Dichte, nicht beliebiges CSS.

Deutsch und Englisch, WCAG 2.1 AA als Mindestmaß.

## 4. Technik

| Thema | Entscheidung | Grund |
|---|---|---|
| Serverseite | `internal/points` (Werte, Zustände, Befehle), `internal/dashboard` (Definitionen), Verlauf als eigenes Paket | Engine bleibt unberührt; Nodes greifen über eine schmale Schnittstelle der `NodeRuntime` zu |
| Oberfläche | React wie der Editor, aber **eigener Einstieg im Vite-Build** | der Editor-Code wiegt heute 394 KB (gzip); ein Tablet soll ihn nicht laden. Budget Ansicht: 150 KB JS (gzip), ohne Diagramm |
| Echtzeit | eigener WebSocket `/api/dashboards/{id}/live` | der bestehende verteilt `flow:list` und Subflows an alle Clients; Dashboard-Benutzer dürfen das nicht sehen |
| Datenmenge | nur Punkte des offenen Dashboards; neuester Wert gewinnt, höchstens 5 Aktualisierungen/s je Punkt; bei langsamer Leitung verwerfen statt stauen | kein Rückstau in den Flow |
| Befehle | `POST /api/dashboards/{id}/commands` | „Ein Schreibweg“ (AGENTS.md); Prüfung von Recht, Art und Bereich auf dem Server, mit Rate-Limit |
| Diagramme | uPlot | Messung unten |
| Seiten | `/d/<id>` neben dem Editor | gleicher Server, gleiche Anmeldung |
| Offline | installierbar; Hülle lädt aus dem Cache, Werte nie | Browser verlangen dafür HTTPS, das gehört in die Anleitung |

Neue Endpunkte laufen durch `newRouter` (Anmeldung, Herkunftsprüfung). `middleware` in
`cmd/go-red/auth.go` unterscheidet heute nur lesen und schreiben; die Dashboard-Rechte brauchen
dort eine eigene Prüfung je Pfad, die im Zweifel ablehnt.

**Diagrammbibliotheken**, nur Liniendiagramm mit Achsen, 10 000 Punkte, Chromium mit 6-fach
gedrosselter CPU, Median aus drei Läufen:

| | JS (gzip) | erstes Bild | neuer Wert |
|---|---|---|---|
| uPlot 1.6.32 | 23 KB | 118 ms | 6 ms |
| Chart.js 4.6.3 | 60 KB | 275 ms | 21 ms |
| ECharts 6.1.0 | 176 KB | 348 ms | 58 ms |

Auf einem echten schwachen Gerät ist das noch nicht gemessen; das gehört zur Abnahme von D4.

## 5. Phasen

Jede Phase endet lauffähig, mit Tests, Doku und einem Playwright-Durchlauf gegen den echten
Server.

### D0 — Klickbarer Entwurf und Entscheidungen
**Stand:** erledigt und freigegeben. Entwurf: [`dashboard/prototype.html`](dashboard/prototype.html)
(im Browser öffnen, keine Installation), mit Zuhause und Pumpstation, fünf Situationen und
Bearbeiten-Modus. Werte und Verläufe sind erfunden. Nicht enthalten: der Weg vom Flow zum
Datenpunkt („Auf Dashboard zeigen“); ob der Begriff verständlich ist, zeigt erst D1.

- W1–W7 an aktuellem Node-RED-Dashboard nachprüfen, Tabelle berichtigen.
- Klickbarer Entwurf mit erfundenen Werten: ein Zuhause, eine kleine Anlage; Handy, Tablet,
  Desktop; hell und dunkel; normal, Warnung, veraltet, keine Verbindung, „wird geschaltet“.
- Diagrammbibliothek messen (Größe, 10 000 Punkte auf schwachem Gerät).
- **Abnahme:** Du hast den Entwurf bedient und das Aussehen freigegeben. Vorher kein Produktcode.

### D1 — Datenpunkte und erste Ansicht
- `internal/points`, `points.json`, Node `point`, „Auf Dashboard zeigen“, eigener WebSocket,
  Ansicht mit Wert, Zustand und Text, Alter und Verbindungsverlust.
- **Abnahme:** vom laufenden Inject zum sichtbaren Wert in unter 30 Sekunden und höchstens
  drei Klicks.

**Stand:** fertig. Abnahme als Playwright-Test (`web/e2e/dashboard.spec.ts`): Rechtsklick, „Auf
Dashboard zeigen“, „Öffnen“. Die Seite lädt rund 75 KB JavaScript (gzip).

Entscheidungen und Abweichungen vom Konzept:
- Arten sind Zahl, Zustand (wahr/falsch) und Text; „auto“ folgt den Werten.
- Werte liegen nur im Speicher. Nach einem Neustart steht „Kein Wert“, bis der Flow einen liefert.
- Veraltet gilt ab dem 1,5-Fachen des erwarteten Abstands, damit ein leicht verspäteter Sensor
  nicht flackert. Ohne erwarteten Abstand altert ein Wert nicht; „Quelle gestoppt“ erscheint immer.
- Einheit, Grenzen und erwarteter Abstand stehen im Dialog des `point`-Nodes und gelten sofort.
- Deployt wird beim Schnellweg nur, wenn der Flow ohne offene Änderungen läuft, und dann nur der
  neue Node. Sonst bittet der Hinweis um ein Deploy.
- Kacheln entfernt man im Bearbeiten-Modus, mit Undo.
- Der Socket sendet alle 10 s ein Lebenszeichen: Browser merken ein stilles Netzende sonst nicht.
- Nicht dabei: der Schnellweg in Subflows, Verwaltung sowie Export und Import von Punkten (D3).

### D2 — Bedienen
- Soll/Ist, Node `command`, Schalter, Taster, Regler, Auswahl; Zeitablauf, Sperren, Halten.
- **Abnahme:** Tests für Bestätigung, ausbleibende Rückmeldung, zwei Clients gleichzeitig,
  Verbindungsabriss während des Befehls, gestoppten Flow.

**Stand:** fertig. Die Abnahmefälle stehen in `internal/points/command_test.go`,
`cmd/go-red/dashboards_test.go` und `web/e2e/dashboard.spec.ts`.

Entscheidungen und Abweichungen vom Konzept:
- Das Bedienelement gehört zum Punkt, nicht zur Kachel. Eingestellt wird es im Dialog von
  `command` oder `point`; andere Darstellungen desselben Punkts kommen mit D3.
- Befehle gehen über das Dashboard (`POST /api/dashboards/{id}/commands`), und nur für Punkte,
  die es zeigt. So lassen sich die Rechte aus D5 pro Dashboard prüfen.
- Derselbe Befehl zweimal, während der erste läuft, wird abgelehnt: Doppeltippen oder zwei
  Personen lösen ein Gerät nicht doppelt aus. Ein anderer Wert ersetzt den laufenden Befehl.
- Ein Befehl, der mehr als 10 s nach dem Tippen ankommt, wird verworfen. Browser halten
  Anfragen bei Funklöchern zurück; das Tor soll nicht Minuten später aufgehen.
- Ein Taster hat keinen Sollwert. Bestätigt ist er, wenn sich der Wert des Punkts ändert.
- Eine späte Rückmeldung macht aus „nicht bestätigt“ doch noch „bestätigt“.
- „Nochmal tippen“ und „Halten“ sind Schutz vor Versehen im Browser, keine Zugriffskontrolle.
- Sichtbar ist der jeweils letzte Befehl mit Benutzer und Ergebnis; das Protokoll folgt in D5.

### D3 — Dashboard-Editor
- Ziehen, Größen, Abschnitte, Tastatur, Undo, Entwurf/Veröffentlichen, mehrere Dashboards,
  Punkte-Verwaltung, Versionen, Export/Import.
- **Abnahme:** ein Dashboard mit 20 Kacheln ohne Tastatureingabe von Maßen bauen; auf 360 px
  Breite ohne Nacharbeit benutzbar.

**Stand:** fertig. Die Abnahme mit 20 Kacheln und 360 px steht in `web/e2e/dashboard.spec.ts`.

Entscheidungen und Abweichungen vom Konzept:
- Der Entwurf liegt im Browser (mit Undo, übersteht ein Neuladen), nicht auf dem Server. Auf
  einem anderen Gerät weiterzubauen geht erst nach dem Veröffentlichen.
- Veröffentlicht jemand anderes zuerst, wird nichts still überschrieben: Man wählt zwischen
  dem eigenen und dem fremden Stand. Zusammengeführt wird nicht.
- Darstellungen: Bedienelement, Wert und Balken. Der Balken braucht einen Bereich
  (neu am Datenpunkt). Verlauf und Diagramm folgen in D4.
- Versionen enthalten jetzt auch Dashboards und Punkte. Ein zurückgeholtes Dashboard gilt
  sofort; fehlende Punkte kommen mit, vorhandene bleiben, wie sie sind.
- Import von Flow und Dashboard legt fehlende Punkte an und nennt die, die schon anders
  definiert sind. Überschreiben auf Rückfrage gibt es nicht.
- Datenpunkte lassen sich nicht umbenennen: Nodes und Dashboards verweisen über den Pfad.

### D4 — Verlauf und Diagramme
- SQLite-Verlauf, Verdichtung, kleiner Verlauf in der Wertkachel, Diagramm, Zustandsband.
- **Abnahme:** Diagramm nach Neustart unverändert; 30 Tage bei einem Wert pro 10 s öffnen in
  unter einer Sekunde auf einem Raspberry Pi 4 (messen, nicht schätzen).

**Stand:** fertig bis auf die Messung auf dem Raspberry Pi 4; dafür fehlt ein Gerät. Die Werte vom
Entwicklungsrechner und der Befehl zum Nachmessen stehen in `docs/PERFORMANCE.md`.

Entscheidungen und Abweichungen vom Konzept:
- Verdichtet wird schon beim Schreiben: 10 Sekunden (zwei Tage lang) und 5 Minuten (bis zum Ende
  der Aufbewahrung, höchstens 366 Tage), je mit Minimum, Maximum und Mittel. Einzelne Rohwerte
  gibt es nicht; dafür hängt die Größe nicht davon ab, wie oft ein Gerät sendet.
- Ja/Nein-Punkte speichern Wechsel, höchstens einen pro Sekunde. Texte haben keinen Verlauf.
- Lücken bleiben Lücken: War der Flow oder der Server aus, wird nichts darüber gezeichnet.
- Keine neue Darstellung: *Wert* zeigt breit den kleinen Verlauf, groß das Diagramm; Ja/Nein
  zeigt das Zustandsband. Kacheln mit Bedienelement zeigen den Verlauf in den Details.
- Die Abfrage geht von jetzt aus zurück (`hours`) statt über `from`/`to`. Blättern in der
  Vergangenheit gibt es nicht.
- Diagramme mit mehreren Punkten bleiben „Danach“ (2.8).

### D5 — Rechte und Geräte
- `dashboard:`-Rechte, Gerätezugang mit Kopplung, Bedienprotokoll.
- **Abnahme:** Test, der mit einem Dashboard-Benutzer jeden Endpunkt des Routers und den
  Editor-WebSocket aufruft und überall 401/403 erwartet, außer bei den erlaubten.

**Stand:** fertig. Der Abnahmetest ist `cmd/go-red/access_test.go`; er bekommt die Liste der
Endpunkte vom Router selbst.

Entscheidungen:
- Rechte stehen bei Benutzern in der Konfiguration, bei Geräten vergibt sie ein Administrator im
  Editor („Geräte…“). Benutzer im Editor zu verwalten gibt es nicht.
- `read` sieht alle Dashboards, bedient aber keines; `[read, dashboard:home:operate]` ergänzt das.
- Wer nur ansehen darf, sieht den Wert statt eines Schalters, der nichts tut.
- Dashboard-Benutzer erfahren keine Namen von Flows und Nodes, auch nicht in den Details.
- Kopplung: Das Gerät zeigt sechs Zeichen, der Administrator tippt sie ein und wählt die Dashboards.
  Der Zugang läuft nicht ab, lässt sich ändern und entziehen; eine offene Seite merkt das in
  höchstens zehn Sekunden.
- Bedienprotokoll: die letzten 100 Befehle je Punkt in `history.db`, sichtbar in den Details der
  Kachel. Befehle, die kein Flow annahm, stehen nicht darin.
- Ohne Anmeldung am Server (weder `adminAuth` noch `authToken`) gibt es keine Rechte und keine
  Kopplung: Dann darf jeder alles, wie bisher.

### D6 — Hinweise, Fragen, eigene Kacheln
- Nodes `notify` und `ask`, Zusammenfassungszeile, Tabelle, Formular, Bild, Sandbox-Kachel.

**Stand:** fertig. Beschreibung in `docs/PROTOCOL.md` („Notices and questions“, „Tables and
images“, „Custom tiles“); der Test im echten Browser ist `web/e2e/messages.spec.ts`.

Entscheidungen:
- Hinweise und Fragen liegen nur im Speicher und enden mit dem Node. Ausblenden gilt für einen
  Browser und erledigt nichts: Warnungen und Alarme zählen weiter in der Überschrift.
- Fragen sieht nur, wer das Dashboard bedienen darf. Die erste Antwort zählt.
- Fragen stehen vor Hinweisen, Alarme vor Warnungen.
- Tabellen: höchstens 500 Zeilen. Bilder: PNG, JPEG, GIF, WebP, BMP bis 8 MB aus dem Flow; kein SVG
  und keine fremden Adressen. Beides ohne Verlauf.
- Ein Formular ist ein Bedienelement eines Datenpunkts und kommt als Objekt am `command`-Node an.
  Im Bedienprotokoll steht der Inhalt nicht.
- Eigene Kacheln lesen nur, und nur die gewählten Punkte. Netzwerk, Sitzung und Seite sind gesperrt.
  Nebenkanäle des Browsers (WebRTC, DNS) schließt das nicht sicher; deshalb nur Kacheln von Leuten
  übernehmen, denen man die gezeigten Werte anvertraut.

Danach: mehrere Punkte in einem Diagramm, Zustandsband für Texte.

### D7 — Übernahme aus Node-RED (entfällt)
**Entscheidung (2026-12-22):** wird nicht gebaut, kein Bedarf. Dashboard-Nodes aus Node-RED bleiben
beim Import als unbekannte Nodes erhalten. Die ursprüngliche Idee:
- `ui_*` und `ui-*` beim Import in Punkte und Kacheln übersetzen, soweit eindeutig; der Rest
  bleibt wie heute als unbekannter Node erhalten, mit Bericht. Aussehen wird nicht übernommen.

| Phase | Hängt ab von |
|---|---|
| D1 | D0 |
| D2, D4 | D1 |
| D3 | D1, sinnvoll nach D2 |
| D5 | D2, D3 |
| D6 | D2 |
| D7 | D2, D3, D4 |

Seit D5 braucht ein Dashboard-Benutzer keinen Zugang zum Editor mehr.

## 6. Bewusst nicht

- Kompatibilität mit Widgets oder Themes von Node-RED, freies CSS, Pixel-genaues Platzieren.
- Dashboards über mehrere Go-RED-Server hinweg.
- Push auf gesperrte Handys: bräuchte fremde Dienste; heute gehen dafür E-Mail und HTTP-Nodes.
- Schichtbuch und Leitsystem. Der `alarm`-Node meldet Alarme, die sich hier quittieren lassen.
  Sicherheitskritische Bedienung (Not-Halt) gehört nicht in dieses Dashboard.

## 7. Risiken

| Risiko | Umgang |
|---|---|
| Datenpunkte sind ein neuer Begriff für Umsteiger | „Auf Dashboard zeigen“ macht ihn anfangs unsichtbar; in D0 mit dem Entwurf prüfen |
| Layout ohne Maße wirkt zu starr | drei Größen in D0 an echten Beispielen testen, erst danach erweitern |
| Verlauf belastet kleine Geräte | Vorgabe aus, gebündelt schreiben, Obergrenze, Benchmark in `docs/PERFORMANCE.md` |
| Rechte undicht | der Endpunkt-Test aus D5 schlägt bei jedem neuen, nicht eingeordneten Endpunkt fehl |
| Umfang | D1 bis D3 sind für sich nützlich; danach neu entscheiden |

## 8. Offene Entscheidungen

1. **Wofür zuerst?** Entschieden: beides, je ein Entwurf für Zuhause und eine kleine Anlage.
2. **Name.** Vorschlag: schlicht „Dashboard“, der eigene Charakter steckt im Produkt.
3. **D7 überhaupt?** Vorschlag: nach D3 anhand echter `flows.json` entscheiden.

## Quellen

1. [Dashboard 2: Layout-Editor, Ankündigung](https://flowfuse.com/blog/2024/11/dashboard-new-group-type-app-icon-and-charts/), [About layout changes](https://discourse.nodered.org/t/about-layout-changes/92896)
2. [ui-switch, Dokumentation](https://dashboard.flowfuse.com/nodes/widgets/ui-switch.html)
3. [Sync ui-switch, infinite loop problem](https://discourse.nodered.org/t/how-to-sync-ui-switch-with-global-variable-infinit-loop-problem/44823) (Dashboard 1)
4. [Status dashboard switch](https://discourse.nodered.org/t/status-dashboard-switch/573) (Dashboard 1)
5. [Data output from DBv2 chart node](https://discourse.nodered.org/t/data-output-from-dbv2-chart-node/98591)
6. [Storing Chart Data from a D2 Dashboard](https://discourse.nodered.org/t/storing-chart-data-from-a-d2-dashboard/90832)
7. [Dashboard 2 layout issues](https://discourse.nodered.org/t/dashboard-2-layout-issues/98920)
8. [How to Make Widgets Fill Empty Space](https://discourse.nodered.org/t/how-to-make-widgets-fill-empty-space/100456)
9. [Dashboard 2: Layout, Navigation, Styling](https://flowfuse.com/blog/2024/05/node-red-dashboard-2-layout-navigation-styling/)
10. [Multi-Tenancy, Dokumentation](https://dashboard.flowfuse.com/user/multi-tenancy)
11. [Hiding Group causes page refresh, other clients lose data](https://discourse.nodered.org/t/dashboard-2-0-hiding-group-causes-page-refresh-other-clients-lose-data/100398)
