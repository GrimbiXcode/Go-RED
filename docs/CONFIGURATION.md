# Configuration

Every setting can be given as a flag, as a `GORED_*` environment variable or
as a key in a YAML file (`-config go-red.yaml` or `GORED_CONFIG`). Flags win
over the environment, the environment wins over the file; unknown keys in
the file are an error.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `-port` | `GORED_PORT` | `8080` | HTTP port of the editor and the API |
| `-host` | `GORED_HOST` | automatic | address to listen on: `localhost`, `0.0.0.0` for all, or one of this computer's addresses. See [Who can reach the server](#who-can-reach-the-server) |
| `-tls-cert`, `-tls-key` | `GORED_TLS_CERT`, `GORED_TLS_KEY` | – | PEM files for HTTPS (YAML: `tls: {cert, key}`) |
| `-tls-self-signed` | `GORED_TLS_SELF_SIGNED` | off | HTTPS with a certificate the server makes itself (YAML: `tls: {selfSigned: true}`) |
| `-no-auth` | `GORED_NO_AUTH` | off | let everybody who reaches the server do everything (YAML: `noAuth`); only behind a proxy that asks for a login |
| `-data-dir` | `GORED_DATA_DIR` | `data` | where flows, backups and quarantined files are kept |
| `-auth-token` | `GORED_AUTH_TOKEN` | – | bearer token for the API, the WebSocket and `/metrics` (at least 16 characters from `A-Z a-z 0-9 . _ ~ -`); the editor asks for it once |
| `-allowed-origins` | `GORED_ALLOWED_ORIGINS` | – | additional browser origins (`scheme://host[:port]`, comma-separated, or `*`); the editor's own origin is always allowed |
| `-rate-limit` | `GORED_RATE_LIMIT` | `60` | import and deploy requests per client and minute (`0` turns it off) |
| `-max-inflight` | `GORED_MAX_INFLIGHT` | `1024` | concurrent node executions per flow (a flow's `maxConcurrency` overrides it) |
| `-max-messages` | `GORED_MAX_MESSAGES` | `1000` | messages that may wait in a flow before its sources wait, or lose messages if the flow is set to that |
| `-flow-files`, `-flow-env`, `-flow-commands`, `-deny-nodes` | `GORED_FLOW_FILES`, `GORED_FLOW_ENV`, `GORED_FLOW_COMMANDS`, `GORED_DENY_NODES` | `<dataDir>/files`, –, –, – | what flows may use of this computer, comma-separated. See [What flows may use](#what-flows-may-use) |
| `-flow-secrets` | `GORED_FLOW_SECRETS` | – | directory with one file per secret that credential fields may name (YAML: `flows.secrets`). See [Secrets from files](#secrets-from-files) |
| `-flow-network`, `-deny-network` | `GORED_FLOW_NETWORK`, `GORED_DENY_NETWORK` | `*`, – | where flows may connect to, comma-separated. See [Where flows may connect to](#where-flows-may-connect-to) |
| `-backup-keep`, `-backup-interval` | `GORED_BACKUP_KEEP`, `GORED_BACKUP_INTERVAL` | `5`, `10m` | backups kept per flow and the minimum time between two |
| `-credential-secret` | `GORED_CREDENTIAL_SECRET` | generated | key that encrypts node credentials in `<dataDir>/credentials.json`; without it a random key is kept in `<dataDir>/.credential-secret` (with a warning) |
| – | `GORED_OIDC_CLIENT_SECRET` | – | client secret of the sign-in provider (YAML: `adminAuth.oidc.clientSecret`) |
| `-context-storage` | `GORED_CONTEXT_STORAGE` | `default=memory` | named context stores as `name=module` (`memory`, `localfilesystem`), e.g. `default=memory,file=localfilesystem`; `default=<name>` makes another store the default (YAML: `contextStorage`, see below) |
| `-context-flush-interval` | `GORED_CONTEXT_FLUSH_INTERVAL` | `30s` | how often `localfilesystem` stores write changed context (also on undeploy and shutdown) |
| `-import-context <dir>` | – | – | one-off: copy a Node-RED `localfilesystem` context directory (`<userDir>/context`) into a `localfilesystem` store (`-import-context-store`, default `default`) and exit; run it with the server stopped, after importing the flows. Flows are matched by their node IDs, using the installation's `flows.json` next to the directory (or `-import-context-flows`) |
| `-set-admin <name>` | – | – | one-off: read a password from standard input, store it for this user, who may do everything, and exit. Creates the user if needed; also the way back in after a forgotten password. Restart the server afterwards |
| `-hash-password` | – | – | one-off: read a password from standard input, print its bcrypt hash for `adminAuth` and exit |
| `-audit-days` | `GORED_AUDIT_DAYS` | `365` | how long to keep the log of who did what; `0` for good (YAML: `audit: {days, log}`). See [Who did what](#who-did-what) |
| `-audit-log` | `GORED_AUDIT_LOG` | off | write these entries to the server's log too |
| `-fleet-approval` | `GORED_FLEET_APPROVAL` | off | on a hub: a second administrator has to approve each rollout of flows (YAML: `fleet: {approval}`) |
| `-instance-name`, `-instance-labels` | `GORED_INSTANCE_NAME`, `GORED_INSTANCE_LABELS` | – | which server this is, e.g. `Press line 1` and `plant=berlin,line=1` (YAML: `instance: {name, labels}`). See [Several servers](#several-servers) |
| `-tracing-endpoint`, `-tracing-sample`, `-tracing-ca`, `-tracing-service` | `GORED_TRACING_ENDPOINT`, `GORED_TRACING_SAMPLE`, `GORED_TRACING_CA`, `GORED_TRACING_SERVICE`, `GORED_TRACING_HEADERS` | –, `1`, –, `go-red`, – | traces of messages for OpenTelemetry (YAML: `tracing`). See [Traces of messages](#traces-of-messages) |
| `-web-dir` | `GORED_WEB_DIR` | embedded | serve the editor from a directory (development) |
| `-log-level` | `GORED_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

```yaml
# go-red.yaml
port: 8080
host: 0.0.0.0
tls: { cert: /etc/go-red/cert.pem, key: /etc/go-red/key.pem }
authToken: change-me-to-something-long
allowedOrigins: [https://dashboard.example]
rateLimit: 30
contextStorage:            # like Node-RED's contextStorage
  default: { module: memory }
  file: { module: localfilesystem, flushInterval: 10s }
extensions:                # processes that provide node types (file only), see EXTENSIONS.md
  - name: upper
    command: [node, extensions/example/upper.js]
adminAuth:                 # like Node-RED's adminAuth (file only)
  users:
    - username: admin
      password: "$2a$10$..." # echo -n secret | go-red -hash-password
      permissions: "*"       # or read, develop, deploy, or a list such as [develop, "deploy:press", dashboard:home:operate]
  oidc:                      # sign-in through a provider (OpenID Connect), instead of or beside users
    issuer: https://id.example
    clientId: go-red
    redirectUrl: https://red.example/auth/oidc/callback
    users:
      - group: admins        # or email, or subject
        permissions: "*"
```

## Who can reach the server

Whoever reaches the editor can run code on the server. So without access
protection Go-RED does not serve the network:

| Access protection | `host` | What happens |
|---|---|---|
| a user, `adminAuth` or `authToken` | – | listens on all addresses, a login is needed |
| none | – or `localhost` | listens on this computer only, without a login. Requests under another name than `localhost`, or passed on by a proxy, get `403` |
| none | `0.0.0.0` or another address | listens there but is **locked** until the first user exists. The log shows a setup code; the editor asks for it and for a name and a password |
| `noAuth: true` | – | listens on all addresses, open to everybody |

**The first user** is created in the editor: with *Set up access* in the
status bar of a server that only answers this computer, or in the dialog of a
locked one. It may do everything, and from that moment a login is needed. If
`host` is not set, the next start opens the server to the network. Without a
browser: `echo 'a long password' | go-red -data-dir data -set-admin ada`.
These users are in `<dataDir>/.users.json` (mode 0600, bcrypt hashes);
`adminAuth` in the config file takes their place.

**More users** are added by an administrator in the main menu, *Users…*:

- An **administrator** may do everything.
- An **editor** sees all flows. Two rights are given apart: *edit* changes
  drafts, *deploy* decides what runs. Give one person the first and another the
  second, and nothing runs that only one has seen. The deploy
  button refuses a draft that changed after it was shown.
- **Dashboards only** opens no editor.

Both rights can be limited to **areas**: names such as `press` or `office` that
an administrator gives to flows in the same dialog. Flows without an area, and
what all flows share (subflows, shared config nodes, dashboards, existing data points),
need the right for all flows. The areas divide work; they are no wall between
tenants, because all flows run in one server with what `flows` releases.

Everybody changes their own password in the main menu. A changed right or
password signs that user out everywhere. `PROTOCOL.md` (*Rights for flows*) has the
whole table, and what to write in `permissions`.

**Coming from an older version**: `*` and `read` mean what they did.

The Docker image sets `GORED_HOST=0.0.0.0`, because nothing outside reaches
`localhost` of a container. `docker logs <container>` shows the setup code; it
changes with every start.

**HTTPS**: with `-tls-cert` and `-tls-key` renewed files are picked up within
a minute, and a file that cannot be read leaves the old certificate in use.
`-tls-self-signed` keeps its certificate in `<dataDir>/.tls-cert.pem` and
renews it at the start or while running, 30 days before it ends. Browsers warn
about it; compare the fingerprint with the one in the log of the first start,
or install the file as trusted. TLS 1.2 is the minimum. This is about the
editor's port; endpoints of flows have their own settings (below).

**Coming from an older version**: a server without token and users was open to
the network. It now only answers on its own computer, or is locked in Docker.
Create a user, or set `noAuth` if a proxy in front asks for a login.

With `adminAuth` the editor asks for a user name and password and the API
accepts the tokens of `POST /auth/token`; `PROTOCOL.md` (*Users*,
*OpenID Connect*) has the details.

Nodes pick a context store per access: `flow.get("count", "file")` in a
Function node, `#:(file)::count` as a flow/global key in Change, Switch and
other typed inputs. `localfilesystem` keeps its files under
`<dataDir>/context/<store>/`.

## Endpoints of flows

`http in` and `websocket-listener` nodes listen on their own port,
`GORED_HTTP_NODE_PORT` (default 1880), or where an `http-listener` node says.
Who may call an endpoint is set per endpoint with an `http-auth` node. The
server's configuration holds what no flow can loosen:

```yaml
httpNodes:
  allowAnonymous: ["/health", "/public/*"]   # default: none
  minTLS: "1.2"                              # or "1.3"
  maxBodyBytes: 10485760                     # a listener can only go lower
```

**An endpoint without a profile, or with one that asks nothing, is closed**
(`403`, red in the editor) unless `allowAnonymous` covers its path; the rest
of its flow runs. The paths are written like those of `http in`: literal,
`:param` for one segment, `*` at the end for the rest, `*` alone for
everything. The base path of a listener is part of the path. An entry must
cover every request the endpoint would take: `/health` does not open an
endpoint `/:page`.

`-http-allow-anonymous` and `GORED_HTTP_ALLOW_ANONYMOUS` take the list
separated by commas. Before this setting existed every endpoint was open;
`-http-allow-anonymous '*'` brings that back until the endpoints have
profiles.

## What flows may use

Whoever can edit flows, or send them messages, could otherwise reach
everything the server's user can. So flows get nothing of the server's
computer but what the configuration releases:

```yaml
flows:
  files: [/srv/plant, /mnt/reports]     # default: <dataDir>/files
  env: [PLANT_*, MQTT_HOST]             # default: none
  commands: [uptime, /opt/plant/bin/*]  # default: none
  denyNodes: [exec, "tcp*"]             # default: none
  secrets: /run/secrets                 # default: none, see the next section
  network: [10.20.0.0/16]               # default: "*", see below
  denyNetwork: [10.20.0.1]              # default: none
```

| Setting | Applies to | Written as |
|---|---|---|
| `files` | `file`, `file in`, `watch`, SQLite databases, certificate and PKCS#12 files of `tls-config` | directories with all they contain, or single files. A relative name in a flow starts at the first entry. Links are followed: what they point to must be released as well. `[]` releases nothing |
| `env` | the value type `env`, `env.get`, certificates from variables, commands of `exec` | names, with `*` at the end for any rest |
| `commands` | `exec` | a name looked up in `PATH`, a path, or a directory with `/*` for the programs in it |
| `denyNodes` | every node type, of extensions too | types as in the flow file, with `*` at the end for any rest. They leave the palette; nodes already in a flow are marked and drop their messages, the rest of the flow runs |

`"*"` in `files`, `env` or `commands` releases everything of its kind.

- What is not released fails with an error that names the setting, and the
  node shows it in red. **A variable that is not released reads as unset**; the
  log has a warning with its name.
- `PATH`, `HOME`, `USER`, `HOSTNAME`, `TZ`, `LANG` and the like are always
  released.
- Never released, not even with `"*"`: `GORED_*` variables, the config file,
  `credentials.json`, `.credential-secret`, files named by `GORED_*_FILE`, `.sessions.json`, `.devices.json`,
  `.users.json`, the private keys of the editor's port, and `environ` and
  `cmdline` below `/proc`.
- SQL cannot open other databases (`ATTACH`, `VACUUM INTO`) unless `files` is
  `"*"`.
- A released command does whatever it can do as the server's user, with the
  arguments the flow gives it: `cat` reads every file, a shell or `python` runs
  everything. Release programs made for the purpose. The server refuses to
  start with a command in a directory that `files` lets flows write to.
- Do not release the data directory itself: flows could then rewrite the files
  of other flows.
- Extensions are programs you install; these limits do not apply to them.

**Coming from an older version**: flows reached every file and variable. Add
the directories and variables they use, or set `files: ["*"]` and
`env: ["*"]` to have it as before. Relative file names started at the
server's working directory. `GORED_ENABLE_EXEC=1` still releases every
command, unless there is a list.

## Variants

There are two builds of every release. They read the same data directory and
the same configuration.

| Variant | Download, image | Nodes |
|---|---|---|
| `industrial` | `go-red_…`, `ghcr.io/grimbixcode/go-red:latest` | all |
| `core` | `go-red-core_…`, `ghcr.io/grimbixcode/go-red:core` | without SQL servers (SQLite stays), InfluxDB, Kafka, SFTP and S3, Modbus, OPC UA, Siemens S7, Allen-Bradley Logix, BACnet, KNX and serial ports |

`core` has less third-party code to keep track of and a shorter palette. It is
only about a tenth smaller. If in doubt, take the full one.

From source you choose the packs yourself: `make build TAGS=core`, or
`make build TAGS=core,with_modbus` for `core` plus one pack (`with_bacnet`, `with_files`, `with_influx`, `with_kafka`, `with_knx`,
`with_logix`, `with_modbus`, `with_opcua`, `with_s7`, `with_serial`, `with_sql`). The same goes for
`docker build --build-arg TAGS=core .`. `go-red -version` and `GET /api/version`
say what you have.

A flow with nodes that the build lacks still runs: these nodes drop their
messages and show *not in this build*. Their settings and passwords are kept
for the other variant.

## Several servers

A name and labels tell servers apart:

```yaml
instance:
  name: Press line 1
  labels: { plant: berlin, line: "1" }
```

- The editor shows the name at the top and in the browser tab, and every line
  of the server's log has it.
- `/metrics` has `gored_instance_info` with the ID, the name and the labels.
- Flows get them from the `instance` node, or as environment variables:
  `GR_INSTANCE_ID`, `GR_INSTANCE_NAME`, and `GR_LABEL_LINE` for the label `line`. They
  work where a field offers *env*, and as `env.get("GR_LABEL_LINE")` in a
  Function node. So the same flow can run on every machine and use a topic of
  its own. These names always mean the instance, whatever a flow or the computer
  sets. Node-RED does not have them.

Labels have letters, digits and `_`, begin with a letter, and are not `id` or `name`.

The ID is made at the first start and kept in `<dataDir>/instance.json`. A copy
of the data directory has the same ID; delete that file in the copy if both are
to run. The certificate the server shows to machines (OPC UA) belongs to the ID and is
in `<dataDir>/certificate/`; a server with a new ID makes a new one, which the machines
have to accept.

**Fleet**: servers can report to one of them, the hub, how they are: which flows run,
faults, waiting and failed messages, version, or that they are gone. The hub
can look at more and roll out flows only where a server allows it.

1. The hub needs logins and https (`-tls-cert`, `-tls-self-signed`, or a proxy in
   front that passes WebSockets on). In its editor: *Fleet…*, *Add a server*. That shows a code for
   one server, good for a day.
2. On the other server: *Fleet…*, *Hub of this server*. Enter the address and the
   code. For a certificate of your own CA paste the CA's certificate as well; for a self-signed one
   the content of the hub's `<dataDir>/.tls-cert.pem`.

A self-signed certificate only fits the computer's own name and the addresses it had when
the certificate was made; in Docker those are the container's.

To look for the cause of a fault from the hub, the server has to allow it: *Fleet…*,
*Hub of this server*, *See the log of this server* and *See the debug output of the flows*. Both are
off at first. Administrators of the hub then find *Show log* and *Show debug
output* in the details of the server. Debug output has parts of messages, and the
log can have some in its errors. Both audit logs say who looked.

**Rollouts** bring flows from the hub to the other servers, a few at a time. Each server
has to allow it once: *Fleet…*, *Hub of this server*, *Roll out flows to this server*.
Whoever administrates the hub can then run on that server whatever flows may do there. On the
hub: *Fleet…*, *Rollouts*, *New rollout*. Choose flows, as they are in the editor or in
a saved version, servers and stages: `1, 10 %` means first one server, then a
tenth of them, then all.

- Each server installs the flows on trial and watches itself. If a flow does not
  start or stops, a `health` node reports a new fault or there are more errors than allowed, it
  puts back what ran before and the rollout stops. It also does so if the
  server crashes during the trial, or cannot reach the hub for 10 min after it.
- A `health` node in the flows makes this much better: a flow without one can only tell
  that it does not run, or that its nodes have errors.
- Passwords do not go along. A server keeps those it has; for new nodes enter them
  there, or use parameters and secrets from files, which every server has under
  the same name.
- What differs from server to server, such as the address of a machine, belongs in parameters.
- A server where somebody changed the flows refuses, unless the rollout may replace them.
- Going back restores flows, not what they did: sent messages stay sent, and
  values in the context stay as they are.
- With `-fleet-approval` a second administrator has to approve every rollout.

**Standby groups** are for flows that must not stop for long: two to five servers have the
same flows, one runs them, and if it fails another takes over, by default after
45 s at most.

1. On each server: *Fleet…*, *Hub of this server*, *Decide whether the flows run here or on
   another server*.
2. On the hub: *Fleet…*, *Standby*, *New standby group*. On all but the active server the
   flows stop at once.
3. Bring the flows to all of them with a rollout. The hub warns if the servers do not run the
   same. Test a rollout on the active server: on a reserve no flow can go wrong.

- **The group needs the hub.** If the active server hears nothing from it for the chosen
  time (30 s), it stops its flows, since another one may take over. So run the hub on a
  computer of its own that is always on, and choose a longer time if it is restarted often:
  the takeover then takes longer too.
- If the hub is gone for good: on **one** server *Fleet…*, *Hub of this server*, *Run the
  flows here anyway*. Make sure that no other one runs them.
- A flow with *Also run on the reserve* in its settings runs on all servers, so it knows the
  current values when its server takes over. Put a *Leader gate* node in front of
  everything that acts, such as commands, database entries and notifications. Such flows receive
  every message on each server: do not let them take messages from a broker that gives
  each one only to a single client.
- Values in the context, queues and data points are not shared. A flow that has
  to know them after a takeover needs a database or broker for it.
- Both servers need their own passwords, or secrets from files. Give MQTT brokers no fixed
  client ID that both use, if the broker keeps sessions for it.
- For HTTP endpoints put a load balancer in front that asks `/api/active`, or a virtual address.
- It is no safety function: what protects people belongs in the controller of the machine.

The servers connect to the hub, so only the hub has to be reachable. If it is
away, flows run on, except in a standby group. A `fleet status` node in a flow of the hub tells when a server is away, has
a fault or an old version; connect it to `notify` or `escalate`. To watch the fleet from
outside, alert on `gored_fleet_server_online` in the hub's `/metrics`. A self-signed
certificate is replaced 30 days before it ends; the servers then need the new one
(leave the hub, remove the server there, join again). For a fleet, a certificate of a CA is less work.

**Parameters** are the values that differ from server to server: *Parameters…* in the main
menu of the editor. Give the address of the machine a name there, say
`PLC_HOST`, and choose that name in the node: hover over the field and click `${ }`. The
flow then holds only `${PLC_HOST}` and can be copied, or shared through Git, as it is.
In a field with a type in front of it, choose *env* there and enter `PLC_HOST`.

- There are texts, numbers, yes/no and secrets. Secrets only go into password
  fields; flows cannot read them. Whoever may edit flows can still use them,
  for example send them to a server of their own.
- The dialog lists names that flows use and that have no value here yet. That
  is all there is to do on a new server.
- A new value does not touch what runs. The dialog says which flows still run with
  the old one, and restarts them as they were deployed.
- A variable of a flow with the same name is the default; one of a group or subflow
  comes first.

They are kept in `parameters.json` in the data directory, secrets encrypted in
`credentials.json`. Back up both.

## Who did what

The main menu of the editor has *Audit log…* for users who may do everything: who
changed, deployed, triggered or operated something, and who signed in. It exports
to CSV. `PROTOCOL.md` (*Audit log*) says what an entry holds. Without logins there
is no name, only the address; behind a proxy that is the address of the proxy.

The log is about people, so tell them, and set `-audit-days` to what your rules
allow. `audit.db` belongs into the backup of the data directory.

## Earlier deploys

The server keeps the last 50 deploys of every flow in `deploys.db` in the data
directory, and *Earlier deploys…* in the Deploy menu goes back to one of them.
After a restart it runs what was deployed last; earlier versions of Go-RED ran the
draft, with edits nobody had deployed. Back up `deploys.db` together with
`credentials.json`, which holds the secrets for it.

## Secrets from files

Docker and Kubernetes hand secrets to a container as files. Both the server
and the nodes can take them from there, so that no password is in a flow, a
variable or an image.

**The server's own**: `GORED_AUTH_TOKEN_FILE`, `GORED_CREDENTIAL_SECRET_FILE`,
`GORED_OIDC_CLIENT_SECRET_FILE` and `GORED_TRACING_HEADERS_FILE` name a file with the value. Setting a variable
with and without `_FILE` is an error.

**Those of nodes**: with `flows.secrets` (`-flow-secrets`, `GORED_FLOW_SECRETS`) set
to a directory, every credential field of a node offers the files in it under
*Source*. The flow then holds only the name, as `${secret:mqtt-password}`: it can
be kept in Git and run elsewhere with other passwords.

```yaml
# docker-compose.yml
services:
  go-red:
    image: go-red
    environment:
      GORED_CREDENTIAL_SECRET_FILE: /run/secrets/go-red-key
      GORED_FLOW_SECRETS: /run/secrets
    secrets: [go-red-key, mqtt-password]
secrets:
  go-red-key: { file: ./secrets/go-red-key }
  mqtt-password: { file: ./secrets/mqtt-password }
```

In Kubernetes, mount the `Secret` as a volume and set `GORED_FLOW_SECRETS` to its
`mountPath`.

- The server's user must be able to read the files. One line break at the end is
  left out. Names begin with a letter or digit and have only these, `.`, `_` and `-`; other files are not
  offered.
- A secret is read when its node starts. After a change deploy the flow with
  *Restart every node*, or restart the server; deploying only modified nodes does not
  notice it. For config nodes of all flows, restart the server or send
  `{"mode": "full"}` to `POST /api/deploy`.
- If a secret is missing, the flow does not start, and the error names it.
- Flows cannot read the files in this directory in any other way, not even with
  `files: ["*"]`; released commands can. The server's own secrets are never
  offered, even if they are in the same directory.
- **Whoever may edit flows can use every secret in the directory**, for example
  send it to a server of their own. Give Go-RED a directory with only what its
  flows need.

## Where flows may connect to

`flows.network` lists the targets flows may connect to, `flows.denyNetwork`
takes some away again. By default flows reach everything but two kinds of
targets: the metadata services of cloud providers, which hand out credentials
of the computer (`169.254.169.254` and the like), and the port of the editor
on this computer. To close the network down to what a plant needs:

```yaml
flows:
  network:
    - 10.20.0.0/16:502          # Modbus in the machine network
    - 10.20.0.0/16:4840         # OPC UA
    - 10.20.0.10:102            # a Siemens S7 controller
    - 10.20.0.11:44818          # an Allen-Bradley Logix controller
    - 10.30.0.0/16:47808        # BACnet devices
    - 255.255.255.255:47808     # finding BACnet devices by broadcast
    - 10.30.0.5:3671            # a KNX gateway
    - 224.0.23.12:3671          # KNX routers (multicast)
    - broker.plant.example:8883
    - "*.example.com:443"
  denyNetwork:
    - 10.20.0.1                 # the router
```

| Written as | Releases |
|---|---|
| `10.20.0.5`, `fd00::5` | one address |
| `10.20.0.0/16`, `fd00::/8` | a range of addresses |
| `broker.plant.example` | the name, whatever address it has |
| `*.example.com` | every name below `example.com`, but not `example.com` itself |
| `*` | everything but the two exceptions |
| `…:502`, `…:4840-4850`, `[fd00::/8]:502` | the same for one port or a range of ports only |

- `denyNetwork` always wins, and `network: []` lets flows connect to nothing.
- A name is resolved first and every address it has is checked when it is
  used, those of redirects too. So an address range also covers names that lead
  into it. A name in `denyNetwork` only closes that name; deny the address to
  close the target.
- The exceptions need an entry of their own: a metadata service its exact
  address, the editor's port an entry with that port, such as
  `127.0.0.1:8080`, next to `"*"`.
- What goes through a proxy (`http proxy`, or `HTTP_PROXY` and `ALL_PROXY` of
  the server) needs both the proxy and the target released. The proxy resolves
  the name, so only an entry for the name, or `"*"`, releases it.
- A refused connection is an error of the node that names the settings. Nodes
  with a fixed target that can never work show it in red after the deploy.
- This holds for all built-in nodes that connect to others: HTTP, MQTT,
  WebSocket, TCP, UDP, e-mail, feeds, the keys of `http-auth` and the tokens of `http-login`. It does not hold
  for released commands, extensions, the sign-in provider and the Git remote.
  Ports that flows open themselves (`tcp in`, `udp in`, `http-listener`) are not
  covered either; `denyNodes` turns such nodes off.
- An MQTT broker given as a socket file (`unix://`) needs its path in `files`.

**Coming from an older version**: flows that read cloud metadata, or that call
the API of their own server, need the entries above.

## Traces of messages

A trace shows the way of one message through the flows: every node it went
through, how long each took, and where it failed. It goes on through HTTP, MQTT 5,
Kafka and remote links, so an order can be followed over several servers. Go-RED
sends traces to anything that takes OpenTelemetry (OTLP over HTTP), such as the
OpenTelemetry Collector, Jaeger or Grafana Tempo:

```yaml
tracing:
  endpoint: http://collector:4318    # /v1/traces is added
  sample: 0.1                        # one trace in ten; default 1, all
  headers: {Authorization: "Basic ..."}   # if it wants a login
  ca: /etc/ssl/plant-ca.pem          # if its certificate is from your own authority
  service: press-line-1              # default go-red
```

`GORED_TRACING_HEADERS` is `name=value`, comma-separated;
`GORED_TRACING_HEADERS_FILE` names a file with it.

- Without an endpoint nothing is recorded, and nothing changes in the messages.
- What a trace contains, and how other systems take part, is in
  [`PROTOCOL.md`](PROTOCOL.md#traces). Names of flows and nodes, routes, topics, host
  names and texts of errors are in it, payloads are not. A text a flow puts into an
  error is.
- `http request` sends the ID of the trace to every server it calls. It is random and
  says nothing else.
- A caller decides whether its request is recorded, also one without a login.
- With all traces, a flow can handle clearly fewer messages (numbers in
  [`PERFORMANCE.md`](PERFORMANCE.md)). Use a smaller `sample` for flows with thousands
  of messages a second.
- The flows never wait for the collector. While it is away, up to 8192 steps wait in
  memory; further ones are given up (`gored_trace_spans_total{result="dropped"}`).
- The log line of a failed message has the ID of its trace (`trace=`).

## Other sites and probes

Cross-site browser requests are refused unless their origin is allowed.
`GET /api/health`, `GET /api/ready`, `GET /api/active` and `GET /api/version` never need the token.
The REST and WebSocket API is documented in [`PROTOCOL.md`](PROTOCOL.md).

| Probe | Answers 200 while | For |
|---|---|---|
| `/api/health` | the process runs | restarting it (liveness) |
| `/api/ready` | every flow that should run does, and no `health` node reports a fault that counts | taking it out of service, telling somebody (readiness) |
| `/api/active` | flows run here, so not on the reserve of a standby group | sending requests to the right server |

Do not restart on `/api/ready`: a meter that is switched off does not get
better by it.
