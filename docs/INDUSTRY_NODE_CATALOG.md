# Katalog: Nodes und Pakete für den Industrieeinsatz

Stand: 2026-12-23, Basis `main` (2c4415d) mit den Korrekturen zu F1, F3, F4, F6 und F7 sowie H1 bis H3. Dies ist ein
Planungsdokument: Gebaut ist nur, was mit **✔** (vorhanden) oder **◐** (teilweise vorhanden)
markiert ist.

Der Katalog entstand in drei Schritten: eigene Analyse von Code und laufendem Server, davon
unabhängige Marktrecherche, danach Abgleich ([Abschnitt 8](#8-abgleich-eigene-analyse-und-recherche)).

## 1. Ergebnis in Kürze

1. **Erst das Fundament, dann Protokolle.** Go-RED hat die Node-RED-Kernpalette. Für die
   Industrie fehlen zuerst Zusagen, auf die man sich verlassen kann: keine verlorenen
   Nachrichten, stabile Reihenfolge, sichere Voreinstellungen. Zugangsdaten sind inzwischen
   verschlüsselt abgelegt.
2. **HTTP-Absicherung je Endpunkt ist die beste Chance, sich von Node-RED abzusetzen.** Node-RED kennt bis
   heute nur einen globalen Benutzer für alle Endpunkte. n8n und Ignition können es je
   Endpunkt, Go-RED mit H1 bis H3 jetzt auch.
3. **Mehr-Instanz-Betrieb ist das, wofür Firmen zahlen.** Bei n8n und FlowFuse liegen SSO,
   Umgebungen, Flotte und Hochverfügbarkeit in den Bezahlstufen, nicht die Konnektoren.
4. **Vier Protokollpakete decken den größten Teil der Nachfrage:** Modbus, OPC UA, S7 und SQL.
   Sparkplug B, Kafka und BACnet werden deutlich seltener genutzt, als ihr Ruf vermuten lässt.

**Reihenfolge:** Fundament (F) → HTTP-Sicherheit (H) → Pufferung (Z), Modbus/SQL (G, D) und
Alarme (A) → OPC UA/S7, Benutzer und Versionen (G, F, M) → Flotte (M).

### Lesehilfe

| Kürzel | Bedeutung |
|---|---|
| **P0** | Voraussetzung für jeden Betrieb in einem Firmennetz |
| **P1** | gehört in die erste Version, die man „industrietauglich“ nennt |
| **P2** | zweite Welle |
| **P3** | nur auf konkrete Nachfrage |
| **✔** / **◐** | in `main` vorhanden / teilweise vorhanden, der Rest steht im Ziel |
| **F, H, M, Z, G, D, A, U, B** + Nummer | Kennung eines Eintrags; die Buchstaben stehen in den Überschriften |
| **S** | ein Node oder Paket, keine Änderung an der Engine |
| **M** | mehrere Pakete, oder eine Änderung an Server oder Editor |
| **L** | Engine, Persistenz und Editor gemeinsam |
| **XL** | eigenes Teilprodukt |

## 2. Fundament (F): Änderungen an der Plattform

Ohne diese Punkte erben alle neuen Nodes dieselben Schwächen. „Heute“ ist am Code oder am
laufenden Server geprüft.

| ID | Was | Heute | Ziel | Prio | Größe |
|---|---|---|---|---|---|
| F1 ✔ | **Function-Node: Laufzeitgrenze** | Code wird bei Timeout und Undeploy unterbrochen; ein Node, der sich nicht unterbrechen lässt, hält Undeploy, API und Shutdown höchstens rund sechs Sekunden auf | Offen: ein solcher Node belegt noch bis zu einer Minute einen Prozessorkern; Grenze für den Speicherverbrauch | P0 | S |
| F2 ✔ | **Function-Node: korrekte Laufzeitumgebung** | Natives `Math`, `flow`, `global`, `context`, `env`, `node.*`, Timer, mehrere Ausgänge, `Buffer` wie in Node.js | Offen: `require` und eigene Bibliotheken | P1 | S |
| F3 ✔ | **Zustellung ohne stillen Verlust** | Quellen warten, solange zu viele Nachrichten im Flow stehen, und geben das weiter (TCP liest nicht, MQTT ab QoS 1 bestätigt später, HTTP antwortet mit 503). Je Flow umstellbar auf Verwerfen. Jeder Verlust steht am Node, im Debug-Feed und in `/metrics`. 5000 Nachrichten in einem Schwung kommen alle an | Was einen Neustart überstehen muss, geht durch den `queue`-Node (Z1); alles andere, was beim Stopp wartet, geht (sichtbar) verloren | P0 | L |
| F4 ✔ | **Reihenfolge** | Je Node wählbar: wie sie ankommen (Voreinstellung), streng nacheinander, nacheinander je `msg.topic`, gleichzeitig. Drei Hops mit 5000 Nachrichten ohne Vertauschung | Offen: nach einem Node, der auf Antworten wartet (`http request`), zählt die Reihenfolge der Antworten; wer es strenger braucht, stellt ihn um | P0 | L |
| F5 ✔ | **Secrets-Speicher** | Verschlüsselte `credentials.json` getrennt vom Flow; Export und API ohne Werte, alte Backups bereinigt; Secrets aus Dateien (Docker, Kubernetes) für Server und Nodes, im Flow steht nur der Name | Später: Vault, neue Werte ohne Deploy übernehmen | P1 | M |
| F6 ✔ | **Grenzen für Flows** | Erledigt: Der Administrator gibt Verzeichnisse, Variablen und Befehle frei und sperrt Node-Typen; ab Werk nur `<dataDir>/files`. Auch die Netzwerkziele lassen sich begrenzen (H6). `GORED_*` und die Dateien mit Geheimnissen des Servers bleiben immer gesperrt | Offen: Grenzen je Flow statt je Instanz | P0 | M |
| F7 ✔ | **Sicher ab Werk** | Erledigt: ohne Zugangsschutz nur auf diesem Computer erreichbar; im Netz gesperrt, bis der erste Benutzer mit einem Code aus dem Log angelegt ist; HTTPS am Editor-Port mit eigenem oder selbst erzeugtem Zertifikat | Offen: weitere Benutzer im Editor verwalten, Zertifikate automatisch holen (ACME) | P0 | M |
| F8 ✔ | **Globale Config-Nodes** | Erledigt: Ein Config-Node gehört wahlweise einem Flow oder allen. Gemeinsame bestehen einmal (eine Verbindung, ein Port), zeigen ihre Verwendung und starten bei einer Änderung nur die Nodes neu, die sie benutzen. Der Import aus Node-RED legt Config-Nodes ohne Tab gemeinsam an | Offen: eine gemeinsame WebSocket-Verbindung wartet, solange einer ihrer Flows voll ist; eine gemeinsame SQLite-Datenbank ist eine einzige Verbindung, auch für Transaktionen | P0 | L |
| F9 ✔ | **Persistenter Kontext** | Benannte Speicher (`memory`, `localfilesystem`), Kontext überlebt Redeploy und Neustart | Später extern, siehe M15 | – | – |
| F10 ✔ | **Wiederholung und Fehlerablage** | Erledigt: Ein Flow hebt auf Wunsch fehlgeschlagene Nachrichten auf der Platte auf (alle oder die ohne `catch`); im Editor ansehen, erneut senden, löschen; Zahl in `/metrics`. Wiederholung mit `retry` (Z3) oder `queue` (Z1) | Offen: Verschlüsselung, Aufbewahrungsfrist | P1 | M |
| F11 ✔ | **Binärdaten als eigener Typ** | Erledigt: Bytes, die kein Text sind, bleiben in jedem Node ein Buffer, auch im Kontext auf der Platte und in `queue`; Debug, Kontext und Fehlerablage zeigen sie als Hexdump; `mqtt in`, `http request` und `http in` lassen die Form wählen | Offen: `split` nach fester Länge und an beliebigen Bytes | P1 | M |
| F12 ✔ | **Subflows, `link call`, Links über Flows** | Subflows mit Parametern, Gruppen, `link call`, Links zwischen Flows | – | – | – |
| F13 ✔ | **Benutzer, Rollen, OIDC** | Erledigt: Benutzer im Editor verwalten, eigenes Passwort ändern, Anmeldung über einen Anbieter (OIDC, darüber auch MFA), gekoppelte Geräte; Rechte: alles, nur lesen, bearbeiten und deployen getrennt, für alle Flows oder je Bereich, einzelne Dashboards ansehen oder bedienen | Offen: Freigabe mit Kommentar vor dem Deploy (Vier-Augen-Ablauf als eigener Schritt) | P1 | M |
| F14 ✔ | **Audit-Log** | Erledigt: Wer hat wann was geändert, deployt, eingespeist, bedient oder sich angemeldet, auch Abgelehntes; nur anfügbar, im Editor zu filtern, als CSV und JSON zu exportieren, auf Wunsch auch im Serverlog | Offen: Weitergabe an Syslog, Schutz gegen Änderung durch Betreiber des Servers | P1 | M |
| F15 ✔ | **Pakete und Bauweise** | Zwei Varianten: `industrial` mit allen Nodes und `core` ohne SQL-Server, InfluxDB, Kafka, SFTP/S3, Modbus, OPC UA, S7, Logix, BACnet, KNX und Seriell (`internal/packs`, Build-Tags); einzelne Pakete lassen sich beim Bauen dazunehmen. Fehlt ein Node im Build, läuft der Flow ohne ihn weiter. Version 1 des Erweiterungsprotokolls ist stabil ([`EXTENSIONS.md`](EXTENSIONS.md)) | Weitere Protokolle (OPC UA, S7) als eigene Pakete | P1 | M |

## 3. HTTP und Web-Endpunkte (H)

### 3.1 Ausgangslage

So war es vor H1 bis H3; alle vier Punkte unten sind behoben.

`http in` kannte Methode, Pfad und Timeout. Alle Endpunkte und WebSocket-Listener teilten sich
Port 1880, ohne TLS und ohne Anmeldung. `-auth-token` und `adminAuth` schützen nur den Editor, nicht diesen Port.
Außerdem galt:

- Zwei Flows mit gleicher Methode und gleichem Pfad deployten beide erfolgreich; nur einer antwortete.
- Ein Body über 10 MiB wurde abgeschnitten und trotzdem verarbeitet, statt mit `413` abgelehnt.
- `Authorization` landete in `msg.req.headers` und damit im Debug-Feed.
- Der WebSocket-Listener nahm Verbindungen von jeder Herkunft an.

### 3.2 Aufbau: zwei Config-Nodes

```mermaid
flowchart LR
    R[Anfrage] --> L["http-listener<br/>Port, TLS, Client-CA,<br/>CORS, Grenzen"]
    L --> B["Mindestregel des Admins<br/>(Serverkonfiguration)"]
    B --> A["http-auth<br/>Verfahren, Rollen, IP-Liste, Rate"]
    A --> V["Größe, Content-Type,<br/>JSON-Schema"]
    V --> M["http in → msg.auth"]
    B -. abgelehnt .-> X["401 / 403 / 429<br/>+ Audit + Metrik"]
    A -. abgelehnt .-> X
    V -. abgelehnt .-> Y["413 / 415 / 422"]
```

- **`http-listener`** beschreibt, *wo* gelauscht wird. Mehrere sind möglich, etwa ein interner
  Port im Maschinennetz und ein TLS-Port für das ERP.
- **`http-auth`** beschreibt, *wer* hinein darf. Profile sind wiederverwendbar; jeder Endpunkt
  wählt sein eigenes.
- **Die Mindestregel des Admins** steht in der Serverkonfiguration. Ein Flow darf sie
  verschärfen, nie lockern. Genau diesen Konflikt nennt ein Node-RED-Maintainer als Risiko einer
  Lösung je Node ([Diskussion](https://discourse.nodered.org/t/enhancement-add-option-to-http-in-node-to-ignore-httpnodemiddleware/74052)).

```yaml
# go-red.yaml
httpNodes:
  allowAnonymous: ["/health"]   # überall sonst ist ein http-auth-Profil Pflicht
  minTLS: "1.2"
  maxBodyBytes: 10485760
```

Beispiel mit vier Endpunkten in einer Instanz:

| Endpunkt | Listener | Profil | Zusätzlich |
|---|---|---|---|
| `POST /erp/orders` | TLS, 8443 | JWT vom Firmen-Login, Scope `orders:write` | JSON-Schema, Idempotenz-Schlüssel |
| `POST /machines/:id/state` | TLS, 8443 | Client-Zertifikat (mTLS), Name muss `:id` entsprechen | 50 Anfragen/s je Zertifikat |
| `POST /hooks/shop` | TLS, 8443 | HMAC-Signatur mit Zeitstempel | IP-Liste |
| `GET /health` | intern, 1880 | keins, vom Admin freigegeben | 1 Anfrage/s je IP |

Der Flow erhält `msg.auth = {method, subject, scopes, claims}`. Geheimnisse werden vorher aus
`msg.req.headers` entfernt; `Cookie` bleibt, weil Flows ihn brauchen können. Vier Endpunkte dieser Art
liefen am 2026-12-22 in einer Instanz mit den erwarteten Antworten; der Idempotenz-Schlüssel (H9)
gehört noch nicht dazu.

Beim Bauen anders entschieden als geplant:

- Eine doppelte Route oder ein Endpunkt ohne Zugang ist ein Fehler **am Node** (rot, mit Eintrag im
  Debug-Feed), kein Abbruch des Deploys. Sonst stünde nach einem Update der ganze Flow still.
- Geforderte Rollen stehen am Endpunkt, nicht im Profil. So teilen sich Endpunkte ein Profil.
- Listener und Profile gelten je Flow oder für alle Flows (F8). Auch getrennte Listener können sich
  einen Port teilen, wenn die TLS-Einstellungen gleich sind.

### 3.3 Katalog

| ID | Node | Art | Inhalt | Prio | Größe | Braucht |
|---|---|---|---|---|---|---|
| H1 ✔ | `http-listener` | Config | Port, Adresse, TLS mit Nachladen, Client-CA, CORS, Basispfad, vertrauenswürdige Proxys, Größen- und Zeitgrenzen. Instanzweit nutzbar (F8) | P0 | M | F8 |
| H2 ✔ | `http-auth` | Config | Basic, API-Key, Bearer, JWT/JWKS (OIDC), HMAC, mTLS; dazu IP-Liste, Rate-Limit, Rollen. Instanzweit nutzbar (F8). Ablehnungen stehen im Log und in `/metrics` | P0 | M | F5, F8 |
| H3 ✔ | `http in` | erweitert | Listener- und Profilwahl, `HEAD`/`OPTIONS`, Uploads, Wildcards, JSON-Schema; doppelte Route ist ein Fehler am Node; zu große Bodys `413`; Schloss-Symbol am Node | P0 | M | H1, H2 |
| H4 ✔ | `http response` | erweitert | Header und Cookies als Felder, `msg.cookies` und `msg.req.cookies`; Schutz im Browser (Standard, Daten, Seite); Datei oder ganzer Ordner mit Teilabruf, als Download; Antwort in Stücken; Live-Ereignisse (SSE) an alle verbundenen Clients | P1 | S | – |
| H5 ✔ | `websocket-listener` | erweitert | Dieselben Listener und Profile, Herkunftsprüfung; Antwort an den Absender, an einen Benutzer oder ein Gerät oder an alle; `msg.auth` und `msg.req`; Meldung, wer kommt und geht; offene Verbindungen enden mit dem Token oder Zertifikat, stumme werden getrennt | P0 | S | H1, H2 |
| H6 ✔ | `http request` | erweitert | Erledigt: Basic, Digest, Bearer; wiederverwendbares Anmeldeprofil `http-login` mit API-Key und OAuth 2.0 (Client Credentials), instanzweit nutzbar; Wiederholung mit wachsendem Abstand und `Retry-After`; seitenweises Abrufen (Link-Header, Adresse oder Token in der Antwort, Seitenzahl); Zielregeln der Instanz gegen SSRF, für alle Nodes, die Verbindungen aufbauen (`flows.network`) | P0 | M | F5, F6 |
| H7 ✔ | `http-client` | neu, Config | Basisadresse, die kein Request verlässt, Anmeldung, Header, TLS und Proxy, gemeinsame Verbindungen mit Obergrenze, Pause nach mehreren Fehlern in Folge (Circuit Breaker), für alle `http request`-Nodes zusammen; instanzweit nutzbar | P1 | S | F8, H6 |
| H8 ✔ | `openapi` | neu | Endpunkte aus einer Spezifikation erzeugen (Import), bestehende als OpenAPI ausgeben | P2 | M | H3 |
| H9 ✔ | `idempotency` | neu | Erledigt: erkennt doppelte Anfragen am Schlüssel im Header und gibt die Antwort der ersten, auch wenn deren Client nicht mehr gewartet hat; Wiederholungen während der Arbeit warten mit; je Aufrufer getrennt; übersteht einen Neustart mit einem Speicher auf der Platte | P2 | S | F9 |
| H10 ✔ | `tls-config` | erweitern | Gebaut: Passphrase, privater Schlüssel im Secrets-Speicher, PKCS#12-Datei, eigene CA und Client-Zertifikat für HTTP, MQTT, WebSocket und TCP (auch `tcp in` als Server mit Pflicht zum Client-Zertifikat). Der Node zeigt, wie lange die Zertifikate gelten, gelb ab 30 Tagen vor Ablauf, dazu `/metrics`. Erneuerte Dateien wirken ohne Deploy | P0 | M | F5, F8 |

## 4. Mehr-Instanz-Betrieb (M)

**Leitidee:** eine Binary, zwei Rollen. Der *Hub* verwaltet, die *Edge*-Instanz führt aus. Die
Edge baut die Verbindung nach außen auf, damit im Werk kein Port geöffnet werden muss. Fällt
der Hub aus, laufen die Flows weiter.

```mermaid
flowchart TB
    subgraph Zentrale
        Hub["Hub<br/>Flotte, Versionen, Rollout, Audit"]
        Git[(Git)]
        Hub <--> Git
    end
    subgraph Werk A
        E1["Edge: Linie 1<br/>aktiv"]
        E2["Edge: Linie 1<br/>Reserve"]
    end
    subgraph Werk B
        E3["Edge: Energie"]
    end
    E1 -- "ausgehend, mTLS" --> Hub
    E2 -- "ausgehend, mTLS" --> Hub
    E3 -- "ausgehend, mTLS" --> Hub
    E1 <-. "Heartbeat / Lease" .-> E2
```

### 4.1 Plattform

| ID | Was | Inhalt | Prio | Größe | Braucht |
|---|---|---|---|---|---|
| M1 ✔ | **Identität** | Erledigt: feste Instanz-ID, Name, Labels (`werk=a`, `linie=1`) in Editor, Metriken, Log, Audit-Export und als Umgebungsvariablen der Flows (`GR_LABEL_LINIE`) | P1 | S | – |
| M2 ✔ | **Versionen, Diff und Rollback** | Versionen mit Kommentar, visueller Vergleich, Wiederherstellen einzelner Flows. Jeder Deploy wird je Flow festgehalten (die letzten 50, mit Person und Projektversion); „Frühere Deploys…“ zeigt, was läuft, und kehrt in einem Schritt zurück. Nach einem Neustart läuft der zuletzt deployte Stand | P1 | M | F14 |
| M3 ✔ | **Umgebungen** | Parameter je Server („Parameter…“ im Hauptmenü): Text, Zahl, Ja/Nein, geheim. Ein Feld mit `${NAME}` bekommt den Wert beim Start des Nodes; der Flow bleibt auf jedem Server gleich. Fehlende Namen und Flows, die noch mit alten Werten laufen, werden angezeigt | P1 | M | F5 |
| M4 ✔ | **Git-Abgleich** | Branches, Zusammenführen mit Konfliktlösung, Holen und Senden zu einem Git-Server | – | – | – |
| M5 ✔ | **Edge-Agent und Hub** | Erledigt: Jeder Server mit Anmeldung kann Hub sein. Andere melden sich mit einem Einmalcode an und verbinden sich ausgehend über TLS; der Hub zeigt Flows, Störungen, wartende und fehlgeschlagene Nachrichten, Version und wer fehlt („Flotte…“ im Hauptmenü). Statt mTLS weist sich jeder Server mit einem eigenen Geheimnis aus, das der Hub nur als Hash hat. Administratoren des Hubs sehen Log und Debug-Ausgaben eines Servers, wenn er es erlaubt; ändern kann der Hub nichts | P2 | XL | F13, F14, M1–M3 |
| M6 ✔ | **Gestaffelter Rollout** | Gruppen, erst 1, dann 10 %, dann alle; Abbruch und Rollback bei Fehlern; Freigabe durch zweite Person | P2 | L | M5 |
| M7 ✔ | **Reserve-Instanz** | Erledigt: Reserve-Gruppen aus zwei bis fünf Servern, von denen einer die Flows ausführt. Der Hub vergibt das Recht dazu auf Zeit; ohne Hub hält der aktive Server an, und erst danach übernimmt ein anderer. Kontext und Warteschlangen werden nicht übertragen. Eine Datenbank als Dritter ist nicht vorgesehen | P2 | L | F9, M1 |

### 4.2 Nodes

| ID | Node | Zweck | Prio | Größe | Braucht |
|---|---|---|---|---|---|
| M10 ✔ | `instance` | Schreibt eigene ID, Name, Labels und Rechnername in die Nachricht | P1 | S | M1 |
| M11 ✔ | `remote link in` / `out` / `call` | Erledigt: Nachrichten zwischen Instanzen wie über einen Draht, an einen Server, an alle anderen oder als Aufruf mit Antwort; Puffer auf der Platte, Wiederholtes kommt nur einmal an. Transport ist der vorhandene MQTT-Broker; über den Hub geht es später | – | – | – |
| M12 ✔ | `fleet status` | Erledigt: meldet auf dem Hub, wenn ein Server offline ist, Störungen hat oder eine alte Version, und wenn es vorbei ist; auf Anfrage die Liste aller Server | P2 | S | M5 |
| M13 ✔ | `leader gate` | Erledigt: Flows können auch auf der Reserve laufen und haben so Verbindungen und Werte bereit; der Node lässt dort Nachrichten nur auf dem aktiven Server durch und sendet bei einer Übernahme auf Wunsch die letzten Werte | P2 | S | M7 |
| M14 | `lock` | Verteilte Sperre um einen Abschnitt, mit Ablaufzeit | P3 | M | M7 |
| M15 | `shared context` | Kontext über Redis oder PostgreSQL teilen | P3 | M | F9 |

**Bewusst nicht:** aktiv/aktiv-Cluster und ein eigenes Konsensverfahren. Reserve-Instanz plus
Pufferung deckt den Bedarf mit viel weniger Risiko. Ohne unabhängigen Dritten kann auch M7 zwei
gleichzeitig aktive Instanzen nicht sicher ausschließen; das gehört in die Dokumentation.

## 5. Neue Node-Pakete

### 5.1 Zuverlässigkeit (Z)

| ID | Node | Zweck | Prio | Größe | Braucht |
|---|---|---|---|---|---|
| Z1 ✔ | `queue` | Erledigt: Pufferung auf Platte (SQLite), übersteht Neustart, Absturz und Stromausfall; bestätigt durch den nächsten oder einen gewählten Node, sonst Wiederholung mit wachsender Pause; Grenzen für Anzahl, Größe, Alter und Versuche mit eigenem Ausgang; Füllstand in `/metrics`. Zustellung mindestens einmal | P1 | M | F3, F4 |
| Z2 ✔ | Puffer an Ausgängen | Erledigt: dieselbe Queue als Schalter in `mqtt out`, `http request`, `sql query`, `sql insert`, `influxdb write` und `notify` (an einen Kanal); hält die Reihenfolge, gibt fehlerhafte Nachrichten sofort auf und wartet bei allen anderen Fehlern | P1 | M | Z1 |
| Z3 ✔ | `retry` | Erledigt: Wiederholung mit wachsender Pause und Obergrenze, jede Nachricht für sich, bestätigt durch den nächsten oder einen gewählten Node; danach Fehlerausgang, `catch` oder Fehlerablage | P1 | S | F10 |
| Z4 ✔ | `circuit breaker` | Erledigt: hält nach mehreren Fehlern in Folge Nachrichten von einem defekten Ziel fern und testet nach einer Pause mit einer einzelnen; Ausgang für einen Ersatzweg und einer, der den Zustand meldet | P2 | S | – |
| Z5 ✔ | `watchdog` | Erledigt: meldet je Topic, wenn Nachrichten ausbleiben oder ein Wert sich nicht mehr ändert, und wenn sie wieder kommen; Liste erwarteter Topics, Wiederholung | P1 | S | – |
| Z6 ✔ | `deduplicate` | Erledigt: verwirft wiederholte Nachrichten anhand eines Schlüssels im Zeitfenster, auf Wunsch ab der letzten Wiederholung gerechnet; was fehlschlug, darf noch einmal kommen; übersteht einen Neustart mit einem Speicher auf der Platte | P2 | S | F9 |
| Z7 ✔ | `validate` | Erledigt: prüft einen Wert der Nachricht gegen ein JSON-Schema, zweiter Ausgang für ungültige mit den Gründen, sonst Fehler; liest auf Wunsch JSON-Text | P1 | S | – |

### 5.2 Maschinen und Geräte (G)

Alle hier verlinkten Bibliotheken wurden mit `CGO_ENABLED=0` probeweise gebaut. Das belegt den Build, nicht die
Funktion an echten Geräten.

| ID | Paket | Nodes | Bibliothek | Prio | Größe | Hinweis |
|---|---|---|---|---|---|---|
| G1 ✔ | **Modbus** | `modbus-device` (Config), `modbus read` (auch zyklisch), `modbus write` | eigene Umsetzung in `internal/modbus` | P1 | M | Erledigt: TCP, TLS, RTU und RTU über TCP; benannte Werte mit Typ, Bytefolge und Faktor; Geräte an einer Leitung teilen sich die Verbindung; Schreiben ab Werk aus. [simonvetter/modbus](https://github.com/simonvetter/modbus) schied aus, weil sie Verbindungen selbst aufbaut und damit `flows.network` umgeht. Geprüft gegen `pymodbus`, nicht an echten Geräten. Offen: `server`, Werteliste aus CSV, Import aus `node-red-contrib-modbus` |
| G2 ✔ | **OPC UA** | `opcua-endpoint` (Config), `opcua read`, `opcua write`, `opcua subscribe`, `opcua method`, `opcua browse` | [gopcua/opcua](https://github.com/gopcua/opcua), MIT, nur in `internal/opcua` | P1 | L | Erledigt: signierte und verschlüsselte Verbindungen, Anmeldung mit Benutzer oder Zertifikat, Zertifikate prüfen und annehmen im Editor, eigenes Zertifikat je Server, Werte aus dem Adressraum auswählen; Schreiben und Methoden ab Werk aus. Geprüft gegen `asyncua` und einen Testserver in Go, nicht an echten Steuerungen. Offen: historische Werte, Ereignisse und Alarme, eigene Strukturen entschlüsseln, Import aus `node-red-contrib-opcua`; Server-Rolle P3 |
| G3 ✔ | **Siemens S7** | `s7-plc` (Config), `s7 read` (auch zyklisch), `s7 write` | eigene Umsetzung in `internal/s7` | P1 | M | Erledigt: S7-300, 400, 1200, 1500 und LOGO!; benannte Werte mit Siemens-Adresse und -Typ, Texte und Zeiten eingeschlossen; Nodes teilen sich die Verbindung; Schreiben ab Werk aus. [robinson/gos7](https://github.com/robinson/gos7) schied aus, weil sie Verbindungen selbst aufbaut und damit `flows.network` umgeht. S7-1200/1500 brauchen PUT/GET-Freigabe und nicht optimierte Bausteine; das schwächt die Steuerung, die Hilfe sagt es und empfiehlt OPC UA. Geprüft gegen die Snap7-Bibliothek, **nicht an echten Steuerungen; bis dahin nicht als stabil anzusehen**. Offen: Zähler, Zeiten (T), Arrays, Import aus `node-red-contrib-s7` |
| G4 ✔ | **Seriell** | `serial in`, `serial out`, `serial request` mit gemeinsamem Port | [go.bug.st/serial](https://pkg.go.dev/go.bug.st/serial), BSD | – | – | vorhanden; Basis für Modbus RTU, Waagen, Scanner |
| G5 ✔ | **Bytes** | `buffer parser`, `buffer builder` | eigene Umsetzung in `internal/frame`, auch für Modbus | P1 | S | Erledigt: ganze Zahlen bis 64 Bit, Gleitkomma, Bitfelder, BCD, Text, feste Bytes, Längenfelder, Bytefolge, Faktor, Prüfsummen, wiederholte Datensätze. Offen: Import aus `node-red-contrib-buffer-parser` |
| G6 ✔ | **EtherNet/IP** | `logix-plc` (Config), `logix read` (auch zyklisch), `logix write` | eigene Umsetzung in `internal/logix` | P2 | M | Erledigt: ControlLogix, CompactLogix und Micro800; Tags mit Namen, Elemente und Teile von Arrays, Bits, Texte, Strukturen als Bytes; der Typ kommt von der Steuerung; viele Tags je Anfrage; Schreiben ab Werk aus. [danomagnum/gologix](https://github.com/danomagnum/gologix) schied aus, weil sie Verbindungen selbst aufbaut und damit `flows.network` umgeht. Geprüft gegen `cpppo` und den Server von `gologix`, **nicht an echten Steuerungen; bis dahin nicht als stabil anzusehen**. Offen: Tags im Editor auswählen, PLC-5, SLC und MicroLogix, Antriebe und E/A-Module |
| G7 ✔ | **BACnet/IP** | `bacnet-network`, `bacnet-device` (Config), `bacnet read` (auch zyklisch), `bacnet write`, `bacnet subscribe`, `bacnet discover` | [otfabric/go-bacnet](https://github.com/otfabric/go-bacnet), MIT | P2 | M | Erledigt: Geräte über Nummer, Adresse oder Router; Finden per Broadcast oder BBMD; benannte Werte, viele je Anfrage; Schreiben mit Priorität und Rücknahme, ab Werk aus; Änderungen (COV) mit Erneuerung; Listen der Geräte und Objekte. Jedes Paket geht durch `flows.network`. Die Bibliothek ist jung, wird aber gegen neun fremde Implementierungen geprüft; Go-RED zusätzlich gegen BACpypes3, **nicht an echten Geräten; bis dahin nicht als stabil anzusehen**. Offen: Werte im Editor auswählen, BACnet/SC, Trendlogs, Alarme (Event Notifications) |
| G8 ✔ | **KNX** | `knx-gateway` (Config), `knx in`, `knx out`, `knx read` | eigener Client (`internal/knx`); [vapourismo/knx-go](https://github.com/vapourismo/knx-go) öffnet Verbindungen selbst, sodass `flows.network` nicht greifen könnte | P2 | M | Erledigt: Tunnelling über UDP und TCP, Routing über Multicast; Gruppenadressen aus dem XML-Export der ETS; 21 Haupttypen (DPT); Bestätigung vom Bus, Wiederverbindung, Abfrage beim Start; Schreiben ab Werk aus. Geprüft gegen knxd und xknx, **nicht an echten Geräten; bis dahin nicht als stabil anzusehen**. Offen: KNX IP Secure, Suche nach Gateways, auf Leseanfragen antworten |
| G9 | **Sparkplug B** | `host`, `edge node` | nur Host-Bibliothek gefunden | P3 | M | geringe Nachfrage |

**Gemeinsames Muster:** eine Tag-Liste im Config-Node (Name, Adresse, Datentyp, Skalierung,
Einheit), die alle Lese- und Schreib-Nodes nutzen. Schreiben ist je Verbindung abgeschaltet,
bis es jemand ausdrücklich freigibt, und wird im Audit-Log festgehalten.

### 5.3 Daten und Anbindung (D)

| ID | Paket | Nodes | Prio | Größe | Hinweis |
|---|---|---|---|---|---|
| D1 ✔ | **SQL** | `sql-connection` (Config), `sql query`, `sql insert` | P1 | M | Erledigt: PostgreSQL (auch TimescaleDB), MySQL/MariaDB, SQL Server und SQLite; Werte nur als Parameter; gebündeltes Schreiben, vorhandene Zeilen behalten oder überschreiben; TLS. Getestet mit PostgreSQL 16, TimescaleDB, MariaDB 10.11, MySQL 8.0 und SQL Server 2025. Die CI prüft PostgreSQL und MySQL, SQL Server nicht. Offen: Oracle, benannte Instanzen und Windows-Anmeldung bei SQL Server, Umsetzung der Node-RED-Pakete. MySQL-Treiber ist MPL-2.0, alle anderen MIT/BSD |
| D2 ✔ | **InfluxDB** | `influxdb-connection` (Config), `influxdb write`, `influxdb query` | P1 | S | Erledigt: InfluxDB 1, 2 und 3 über ihre HTTP-Schnittstelle, ohne fremde Bibliothek; gebündeltes Schreiben mit Puffer, ohne doppelte Punkte nach einem Ausfall; Abfragen in InfluxQL, Flux und SQL mit Parametern. Getestet mit 1.13, 2.10 und 3.12 Core; die CI prüft 1 und 2. Offen: Cloud (nicht erprobt), Umsetzung von `node-red-contrib-influxdb` |
| D3 ✔ | **E-Mail** | `e-mail` ein- und ausgehend | – | – | vorhanden; meistgeladenes Paket nach den Dashboards, zwei unplausibel hohe Werte ausgenommen |
| D4 ✔ | **MQTT** (erweitern) | Last Will, MQTT 5, TLS über `tls-config`, Bestätigung erst nach Verarbeitung, dauerhafte Sitzung | P0/P1 | M | Erledigt: TLS (H10); Nachrichten beim Verbinden, Trennen und bei Verbindungsverlust; Sitzung, die Stopp, Deploy und Absturz übersteht; Bestätigung nach dem nächsten oder einem gewählten Node; MQTT 5 mit Eigenschaften der Nachrichten. Getestet mit Mosquitto 2. Offen: Abonnieren per Nachricht, eigene Nachrichten ausblenden, Topic-Aliase, Sparkplug (G9) |
| D5 ✔ | **Dateitransfer** | `sftp`, `sftp in`, `s3`, `s3 in`, Config-Nodes `sftp-server`, `s3-bucket` | P2 | S | für ERP-Schnittstellen über Dateien: jede neue Datei genau einmal übernehmen und danach verschieben, vollständig schreiben (erst dann sichtbar), Windows-1252, Downloadlinks aus S3 |
| D6 ✔ | **Kafka** | `kafka in`, `kafka out`, Config-Node `kafka-cluster` | P2 | M | auf Basis von [franz-go](https://github.com/twmb/franz-go); Gruppen, Bestätigung erst nach der Verarbeitung, Schlüssel, Header, Puffer, TLS, SCRAM und PLAIN; ohne Kerberos, OAuth und Schema-Registry; wenig Nachfrage in dieser Community |
| D7 | **AMQP, Redis, NATS** | je `in`, `out` | P3 | S | auf Nachfrage |
| D8 ✔ | **ERP** | Vorlagen für SAP OData und Business Central auf Basis von H6/H7 | P2 | S | Vorlagen in der Bibliothek: Fertigungsaufträge und Rückmeldungen (S/4HANA), Verkaufsaufträge lesen und anlegen (Business Central). Dazu holt `http-client` das CSRF-Token von SAP. Mit nachgebauten Servern getestet, nicht an echten Systemen; kein eigener SAP-RFC-Node |

### 5.4 Industrielle Logik und Alarme (A)

| ID | Node | Zweck | Prio | Größe | Braucht |
|---|---|---|---|---|---|
| A1 ✔ | `alarm` | Erledigt: Grenzwerte mit Hysterese und Verzögerung oder wahr/falsch, ein Alarm je Topic, Quittieren am Dashboard oder per Nachricht, Zurückstellen mit Frist, Text für E-Mail. Offen: Überwachung, ob überhaupt Werte kommen; Liste und Verlauf der Alarme | P1 | M | F9 |
| A2 ✔ | `notify`, `escalate` | Erledigt: Hinweise und Rückfragen auf den Dashboards, E-Mail; Teams, Slack und Webhook über einen gemeinsamen Kanal (`notify-channel`), mit Puffer; `escalate` gibt Alarme Stufe für Stufe weiter, bis jemand quittiert; `on-call` sagt, wer Bereitschaft hat (im Wechsel oder nach Plan, mit Ausnahmen). Offen: SMS und Anruf als eigener Kanal, Quittieren direkt im Chat | P1 | M | A1 |
| A3 ✔ | `scheduler`, `shift` | Erledigt: Arbeitskalender (`work-calendar`) mit Zeitzone, Arbeitstagen, Feiertagen (fest, jährlich, nach Ostern), Schichten und Sonderschichten, für alle Flows; `scheduler` sendet nach Uhrzeit, Cron oder wenn Schichten beginnen und enden, nur an Arbeits- oder freien Tagen, und holt nach einem Stillstand Verpasstes nach; `shift` ordnet Nachrichten einer Schicht zu | P2 | S | – |
| A4 ✔ | `aggregate` | Erledigt: Mittel, Min, Max, Summe, Anzahl, Median, Perzentil, Standardabweichung über Zeitfenster nach der Uhr (mit Messzeit, auch nach einem Ausfall), Zählfenster oder gleitend. Offen: zeitgewichtetes Mittel, Fenster über einen Tag | P1 | S | F4 |
| A5 ✔ | `state machine` | Zustände und Übergänge als Konfiguration, mit Dauer je Zustand, Zustände, die nach einer Zeit enden, und Summen je Schicht | P2 | M | F9 |
| A6 ✔ | `oee` | Verfügbarkeit, Leistung, Qualität je Schicht oder Tag mit Stillstandsgründen | P2 | M | A3, A5 |
| A7 ✔ | `counter` | Erledigt: Verbrauch aus Zählerständen, Überlauf, Zählertausch und Rücksetzen, einzelne falsche Ablesungen, höchster Verbrauch je Stunde | P1 | S | F9 |
| A8 ✔ | `unit` | Einheiten umrechnen und mitführen (`msg.unit`, `msg.units`) | P2 | S | – |

Regelkreise und Sicherheitsfunktionen gehören in die Steuerung, nicht in Go-RED.

### 5.5 Bedienoberfläche (U)

| ID | Was | Prio | Größe | Hinweis |
|---|---|---|---|---|
| U1 ✔ | **Bedienseiten** | – | – | Dashboards mit Datenpunkten, Bedienung, Verlauf, Tabellen, Formularen, Rechten und gekoppelten Geräten ([`DASHBOARD_PLAN.md`](DASHBOARD_PLAN.md)). Offen ist die Alarmliste, zusammen mit A1 |
| U2 ✔ | **Grafana-Vorlagen** über D1/D2 | P2 | S | [`grafana/`](../grafana/README.md): Dashboards für die Server (Prometheus) und für Messwerte (PostgreSQL, InfluxDB) samt Flows, die sie speichern, und Alarmregeln |

### 5.6 Beobachtbarkeit (B)

| ID | Was | Prio | Größe |
|---|---|---|---|
| B1 ✔ | Erledigt: Laufzeit je Node als Histogramm, Füllstand je Flow und Verluste je Node in `/metrics` | P1 | S |
| B2 ✔ | Erledigt: OpenTelemetry (OTLP über HTTP): Spur einer Nachricht durch die Flows und über HTTP, MQTT 5, Kafka und Remote Links hinweg, mit Anteil und Kennung im Log. Getestet mit Jaeger 1.62 und Tempo 3.1 | P2 | M |
| B3 ✔ | Erledigt: `health`-Node, `/api/ready` und Metriken; ein Flow meldet sich selbst als gesund oder gestört | P1 | S |
| B4 ✔ | Erledigt: `certificate check` meldet Zertifikate der `tls-config`-Nodes, des Servers und fremder Hosts, bevor sie ablaufen; dazu die Metrik | P1 | S |

## 6. Bestehende Nodes gezielt erweitern

Kleine Lücken, die beim Umstieg von Node-RED oder im Dauerbetrieb auffallen, soweit nicht oben
schon genannt:

| Node | Ergänzung | Prio |
|---|---|---|
| `join` ✔ | Zeitlimit für unvollständige Sequenzen (ab Werk aus; meldet einen Fehler oder sendet, was da ist), Falten mit JSONata, manueller Modus: Array, Objekt, Text oder Buffer nach Anzahl, `msg.complete` oder Zeit, auch getrennt je Maschine und fortlaufend | P1 |
| `tcp in` / `out` / `request` ✔ | TLS (H10); Telegramme nach Zeile, Trennzeichen, Länge oder Verbindungsende; Antwort auf derselben Verbindung oder an alle; Verbindung offen halten; `tcp in` verbindet sich neu. Offen: Längenfeld im Telegramm | P1 |
| `file` / `file in` ✔ | Rotation nach Größe und täglich; Zeilen oder Stücke großer Dateien so schnell, wie der Flow sie annimmt. Offen: alte Dateien packen | P1 |
| `trigger` ✔ | Zurücksetzen, Verlängern, Wiederholen, getrennt je Topic. Offen: Verzögerung aus der Nachricht, zweiter Ausgang | P1 |
| `rbe` ✔ | Prozentuale Schwelle, `narrowband`, Vergleich mit dem letzten Wert, Zurücksetzen | P1 |
| `catch` ✔ | Nur unbehandelte Fehler | P1 |
| `batch` ✔ | Überlappende Fenster | P2 |
| `watch` ✔ | Neue Unterordner automatisch mitnehmen | P2 |

## 7. Umsetzung in Etappen

| Etappe | Inhalt | Fertig, wenn |
|---|---|---|
| **1 – Verlässlich** ✔ | F1, F3, F4, F6, F7 und das `join`-Zeitlimit sind erledigt | Hängender Code blockiert nichts dauerhaft; Lasttest ohne unbemerkten Verlust und in Reihenfolge; ohne Zugangsschutz ist der Server nur lokal erreichbar |
| **2 – Absicherbar** ✔ | F8, H1–H3, H5, H6, H10 und D4 (TLS) sind erledigt | Die vier Endpunkte aus 3.2 laufen in einer Instanz; ein Flow kann die Mindestregel nicht umgehen |
| **3 – Erste Industrieversion** | Erledigt: F2, F5, F10, F11, F15, Z1, Z2, Z3, Z5, Z7, G1, G5, D1, A1, A2, A4, A7, B1, B3, B4, D2, D4, H4, H7, P1 aus Abschnitt 6 | Energiedaten per Modbus nach SQL, mit Alarm und E-Mail; 24 h Netzausfall ohne Datenverlust |
| **4 – Firmentauglich** ✔ | F13 ✔, F14 ✔, M1 ✔, M2 ✔, M3 ✔, M10 ✔, M11 ✔, G2 ✔, G3 ✔ | Flow wandert mit Prüfung und Rollback von Test nach Produktion; jede Änderung ist einer Person zugeordnet |
| **5 – Flotte** | M5 ✔, M6 ✔, M7 ✔, M12 ✔, M13 ✔, übrige P2 | 50 Edge-Instanzen gestaffelt aktualisiert, eine absichtlich fehlerhafte Version rollt zurück |

Begleitend, nach außen klein, für Kunden wichtig, ✔: SBOM je Release, bezeugte Herkunft der
Archive (Attestation, `gh attestation verify`), Lizenztexte aller Teile und eine
`SECURITY.md` mit Meldeweg. Offen: Signaturen für macOS und Windows.

**Wenn nur drei Dinge gehen:** Etappe 1, dann H1–H3, dann Modbus und SQL mit der Queue aus Z1.

## 8. Abgleich: eigene Analyse und Recherche

| Thema | Eigene Einschätzung | Recherche | Ergebnis |
|---|---|---|---|
| Fundament | Wichtigster Punkt, am Server gemessen | Kannte den Code nicht; nennt „sicher ab Werk“ als Nr. 1 | Beides in Etappe 1 |
| HTTP je Endpunkt | Hoch | Bestätigt: Lücke in Node-RED, n8n und Ignition können es | P0, um Mindestregel des Admins ergänzt |
| Versionen und Diff | Nebenpunkt | Größtes Ärgernis im Produktivbetrieb (42 %) | Hochgestuft auf P1 |
| Sparkplug B | Gleichauf mit Modbus | Etwa 12 % der Modbus-Downloads, keine reife Bibliothek für Edge-Nodes | Herabgestuft auf P3 |
| Kafka, AMQP | P1 | Kaum genutzt | Herabgestuft auf P2/P3 |
| Hochverfügbarkeit | Leader-Wahl | Reserve plus Pufferung genügt meist | Nur aktiv/passiv, P2 |
| E-Mail, Seriell, KNX | Kaum beachtet | Hohe Downloads | E-Mail und Seriell P1, KNX P2 |
| SBOM, Meldeweg | Fehlte | Cyber Resilience Act | Aufgenommen ✔ |
| Dashboard | Spät | Höchste Downloads, aber nur 5 % der Produktivnutzer nennen es als Verbesserungswunsch | Inzwischen in `main` gebaut |
| KI-Nodes | Als Idee notiert | Nicht untersucht | Nicht aufgenommen, kein Beleg |

### Belege

**Nachfrage** nach npm-Downloads vom 22.11. bis 21.12.2026
([API](https://api.npmjs.org/downloads/point/last-month/node-red)). Die Zahlen enthalten
Automatisierung und taugen nur als Größenordnung; `node-red-contrib-s7` schwankte 2026 zwischen
rund 5.500 und 81.700.

| Paket | Downloads | Paket | Downloads |
|---|---|---|---|
| node-red (Vergleichswert) | 317.934 | node-red-contrib-s7 | 16.551 |
| node-red-dashboard | 176.852 | node-red-contrib-postgresql | 15.104 |
| @flowfuse/node-red-dashboard | 171.724 | node-red-contrib-influxdb | 14.608 |
| node-red-node-email | 94.826 | node-red-contrib-httpauth | 8.906 |
| node-red-contrib-modbus | 31.960 | node-red-contrib-mqtt-sparkplug-plus | 3.771 |
| node-red-contrib-knx-ultimate | 30.934 | node-red-contrib-bacnet | 2.266 |
| node-red-node-serialport | 29.504 | node-red-contrib-kafkajs | 2.207 |
| node-red-contrib-opcua | 17.246 | node-red-contrib-cip-ethernet-ip | 1.555 |

**Sicherheit und Markt**

- Offene Node-RED-Instanzen werden angegriffen: [CVE-2026-58115](https://cert-portal.siemens.com/productcert/html/ssa-834709.html)
  (Siemens IoT2050, CVSS 10.0) betrifft eine Node-RED-Oberfläche ohne Anmeldung.
  [VulnCheck](https://www.vulncheck.com/blog/exploitation-targeting-node-red) zählte 16 Versuche
  in drei Tagen, alle von einer IP-Adresse. Der Weg: Flow anlegen, `inject` mit `exec` verbinden.
- Node-RED sichert Endpunkte nur global mit einem Benutzer
  ([Dokumentation](https://nodered.org/docs/user-guide/runtime/securing-node-red)).
- n8n bietet je Webhook Basic, Header und JWT, dazu IP-Liste und CORS
  ([Dokumentation](https://docs.n8n.io/integrations/builtin/core-nodes/n8n-nodes-base.webhook/)).
- SSO, externe Secrets, Umgebungen, Git, Log-Streaming und Multi-Main fehlen in der freien
  n8n-Ausgabe ([Liste](https://docs.n8n.io/hosting/community-edition-features/)).
- 42 % der Produktivnutzer stören sich an Versionsverwaltung und Vergleich, 32 % an großen Flows
  ([Node-RED-Umfrage 2025](https://nodered.org/blog/2025/12/01/modernization-survey-results)).

**Anwendungsfälle und benötigte Bausteine**

| Anwendungsfall | Bausteine |
|---|---|
| [Maschinendaten über mehrere Werke](https://flowfuse.com/customer-stories/multi-plant-machine-data-collection) | G2, D2, D4, Z1, M2–M6 |
| [Auftragsdaten vom ERP an die Linie](https://flowfuse.com/customer-stories/precision-manufacturing-shop-floor-automation) | H6, D8, G1, G4, U1 |
| [Energiemonitoring](https://community.boschrexroth.com/ctrlx-automation-how-tos-qmglrz33/post/how-to-monitor-and-analyze-energy-data-with-ctrlx-os-and-janitza-energy-bDIXcll1gDLZDF3) | G1, G5, A4, A7, D1/D2 |
| [OEE](https://flowfuse.com/blog/2025/04/building-oee-dashboard-with-flowfuse-2/) | A3, A5, A6, D1, U1 |
| [Zustandsüberwachung](https://flowfuse.com/customer-stories/asset-condition-monitoring-power-grid) | D1, D2, A1, M2, M3, F13 |
| [Alarmierung mit Quittierung](https://flows.nodered.org/node/node-red-contrib-signl4) | A1, A2, Z5 |
| [Gebäudemanagement](https://flowfuse.com/customer-stories/node-red-building-management) | G7, G8, G1, M5, M6 |

Die FlowFuse-Berichte sind Herstellerangaben.

**Regulierung**

- **Cyber Resilience Act** ([Verordnung 2024/2847](https://eur-lex.europa.eu/eli/reg/2024/2847/oj)):
  [Meldepflichten](https://digital-strategy.ec.europa.eu/en/policies/cra-reporting) gelten seit
  11.09.2026, alles Übrige ab 11.12.2027. Freie Software, die ihr Hersteller nicht monetarisiert,
  soll [nicht als kommerzielle Tätigkeit gelten](https://digital-strategy.ec.europa.eu/en/policies/cra-open-source).
  Bei bezahlter Ausgabe oder Supportverträgen ist Rechtsrat nötig. Gefordert sind unter anderem
  sichere Voreinstellung, Zugriffsschutz, Protokollierung, Updates und SBOM: F5, F7, F13, F14.
- **NIS2** ([Richtlinie 2022/2555](https://eur-lex.europa.eu/eli/dir/2022/2555/oj)) bindet die
  Betreiber. Sie werden MFA, Audit-Export und Sicherung verlangen: F13, F14, M2.
- **IEC 62443-4-2** eignet sich als Prüfliste. Der Normtext lag nicht vor, nur das
  Inhaltsverzeichnis.

## 9. Entscheidungen

**Entschieden am 2026-12-22**

- **Alles bleibt frei**, auch Flottenverwaltung und Mehr-Instanz-Betrieb. Solange auch niemand
  Support oder eine bezahlte Ausgabe anbietet, soll das Projekt nach dem Cyber Resilience Act
  nicht als kommerzielle Tätigkeit gelten (Abschnitt 8); wer Go-RED in ein eigenes Produkt
  einbaut, prüft das für sich. SBOM und Meldeweg bleiben im Plan.
- **Sichere Voreinstellungen dürfen bestehende Installationen brechen** (F7, H2), mit neuer
  Hauptversion, Migration und deutlicher Warnung vorab.

**Entschieden am 2026-12-26**

- **Pakete werden einkompiliert**, mit den Varianten `industrial` und `core`. Das bleibt bei
  einer Datei und ist einfach zu prüfen. Drittanbieter nutzen das Erweiterungsprotokoll.
  Gemessen: 47,9 MB mit allen Paketen, 43,7 MB ohne (Linux, amd64, mit Editor); fast der ganze
  Unterschied sind die SQL-Treiber. Der Gewinn von `core` ist also weniger Fremdcode, nicht
  die Größe.

**Offen**

1. **Zugang zu echten Geräten.** Modbus und OPC UA lassen sich simulieren. Für S7, EtherNet/IP
   und BACnet sollte ohne Test an echter Hardware nichts als stabil gelten.

## 10. Bewusst nicht im Katalog

- PROFINET- oder EtherCAT-Echtzeit, Regelkreise, Sicherheitsfunktionen
- Aktiv/aktiv-Cluster
- Eigener SAP-RFC-Node
- IEC 61850: Die einzige untersuchte Go-Bibliothek steht unter einer GNU-Lizenz und braucht cgo;
  Go-RED ist MIT und baut ohne cgo
