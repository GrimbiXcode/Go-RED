# Changelog

What matters to people who run Go-RED. The section of a version becomes the
notes of its release; every change is in the
[history](https://github.com/GrimbiXcode/Go-RED/commits/main).

## 1.0.0

The first release. Go-RED is a flow editor and runtime like Node-RED, in one
program without Node.js: 135 nodes, dashboards, import and export of
`flows.json`, for Linux, macOS, Windows and Docker.

### For use in industry

- **Machines**: Modbus, OPC UA, Siemens S7, Allen-Bradley Logix, BACnet/IP, KNX, MQTT 3.1.1 and 5, serial ports, and telegrams of your own from bytes.
- **Data**: PostgreSQL, MySQL, SQL Server, SQLite, InfluxDB 1 to 3, Kafka, SFTP and S3; example flows for SAP and Business Central.
- **Production**: alarms with acknowledgement and escalation, work calendar and shifts, counters, OEE, state machines.
- **Nothing gets lost quietly**: buffers and queues on disk, repeating with pauses, a store for failed messages, protection against handling something twice.
- **HTTP endpoints**, each with its own access: tokens, API keys, users, signatures, client certificates, addresses and limits, on ports of their own.
- **Access**: users and rights per area, sign-in through a provider (OpenID Connect), a log of who did what, secrets from files.
- **Several servers**: a hub that shows them, rolls out flows step by step and takes them back; a reserve that takes over; links between servers.
- **Watching it**: Prometheus metrics, Grafana dashboards and alerts, traces with OpenTelemetry.

### Know this before you rely on it

- **The nodes for Siemens S7, Allen-Bradley Logix, BACnet and KNX were not tested on real devices**, only against other programs and simulated controllers. Try them on your devices first, and please [report](https://github.com/GrimbiXcode/Go-RED/issues) what you find. Modbus and OPC UA were also tested against other programs only. Writing to machines is off until the config node allows it.
- **SAP and Business Central** were not tried with real systems either.
- **Go-RED is not a safety system.** What protects people or machines belongs into the controller.
- **A reserve server** takes over within 45 seconds by default. For a moment both can be at work, and messages can come twice. If the hub is away for longer, no server of the group stays active. Context, queues and data points are not shared.
- After a crash, a queue, buffer or Kafka node can send a message **a second time**.

### If you have run Go-RED from source before

Copy the data directory first. Flows are converted on the first start; older
builds do not read them any more (`schemaVersion` 11). Closed by default are now:

| What | What to do |
|---|---|
| Without a login, the server only answers on its own computer; in Docker it is locked until you create a user with the code from the log | *Set up access* in the editor, or `noAuth` behind a proxy that asks for a login |
| Endpoints (`http in`, `websocket in`) without an access profile answer 403 | Choose a profile, or `httpNodes.allowAnonymous` |
| Flows only reach files in `<dataDir>/files` and few variables of the system, no `GORED_*` | `flows.files`, `flows.env` |
| Flows do not reach cloud metadata, or the API of their own server | `flows.network` |

And these behave differently:

- The messages of a node are handled one after the other, unless its order is *parallel* or it waits for something.
- Binary data are buffers in every node, no longer strings or an `ArrayBuffer`.
- `http request` sends objects with `Content-Type: application/json`. `http response` accepts status codes from 200 to 599, and browsers no longer guess the type of an answer.
- Requests over the size limit get 413 instead of being cut off, a second endpoint with the same path is an error, and credentials are no longer in `msg.req.headers`.
- WebSocket connections end when the token or certificate they were opened with expires, and connections from other sites are refused.
- *Use TLS* of an MQTT broker encrypts whatever its URL begins with.

All settings are in [CONFIGURATION.md](https://github.com/GrimbiXcode/Go-RED/blob/main/docs/CONFIGURATION.md).
