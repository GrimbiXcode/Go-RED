# Configuration

Every setting can be given as a flag, as a `GORED_*` environment variable or
as a key in a YAML file (`-config go-red.yaml` or `GORED_CONFIG`). Flags win
over the environment, the environment wins over the file; unknown keys in
the file are an error.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `-port` | `GORED_PORT` | `8080` | HTTP port of the editor and the API |
| `-data-dir` | `GORED_DATA_DIR` | `data` | where flows, backups and quarantined files are kept |
| `-auth-token` | `GORED_AUTH_TOKEN` | – | bearer token for the API, the WebSocket and `/metrics` (at least 16 characters from `A-Z a-z 0-9 . _ ~ -`); the editor asks for it once |
| `-allowed-origins` | `GORED_ALLOWED_ORIGINS` | – | additional browser origins (`scheme://host[:port]`, comma-separated, or `*`); the editor's own origin is always allowed |
| `-rate-limit` | `GORED_RATE_LIMIT` | `60` | import and deploy requests per client and minute (`0` turns it off) |
| `-max-inflight` | `GORED_MAX_INFLIGHT` | `1024` | concurrent node executions per flow (a flow's `maxConcurrency` overrides it) |
| `-max-messages` | `GORED_MAX_MESSAGES` | `1000` | messages that may wait in a flow before its sources wait, or lose messages if the flow is set to that |
| `-backup-keep`, `-backup-interval` | `GORED_BACKUP_KEEP`, `GORED_BACKUP_INTERVAL` | `5`, `10m` | backups kept per flow and the minimum time between two |
| `-credential-secret` | `GORED_CREDENTIAL_SECRET` | generated | key that encrypts node credentials in `<dataDir>/credentials.json`; without it a random key is kept in `<dataDir>/.credential-secret` (with a warning) |
| `-context-storage` | `GORED_CONTEXT_STORAGE` | `default=memory` | named context stores as `name=module` (`memory`, `localfilesystem`), e.g. `default=memory,file=localfilesystem`; `default=<name>` makes another store the default (YAML: `contextStorage`, see below) |
| `-context-flush-interval` | `GORED_CONTEXT_FLUSH_INTERVAL` | `30s` | how often `localfilesystem` stores write changed context (also on undeploy and shutdown) |
| `-import-context <dir>` | – | – | one-off: copy a Node-RED `localfilesystem` context directory (`<userDir>/context`) into a `localfilesystem` store (`-import-context-store`, default `default`) and exit; run it with the server stopped, after importing the flows. Flows are matched by their node IDs, using the installation's `flows.json` next to the directory (or `-import-context-flows`) |
| `-hash-password` | – | – | one-off: read a password from standard input, print its bcrypt hash for `adminAuth` and exit |
| `-web-dir` | `GORED_WEB_DIR` | embedded | serve the editor from a directory (development) |
| `-log-level` | `GORED_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

```yaml
# go-red.yaml
port: 8080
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
      permissions: "*"       # or read, or a list such as [dashboard:home:operate]
```

With `adminAuth` the editor asks for a user name and password and the API
accepts the tokens of `POST /auth/token`; `PROTOCOL.md` (*Users*) has
the details.

Nodes pick a context store per access: `flow.get("count", "file")` in a
Function node, `#:(file)::count` as a flow/global key in Change, Switch and
other typed inputs. `localfilesystem` keeps its files under
`<dataDir>/context/<store>/`.

The `exec` node is off unless `GORED_ENABLE_EXEC` is set.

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

Flows do not get at the server's secrets: `GORED_*` variables read as unset
in every node, a command of the `exec` node does not inherit them, and the
file nodes refuse the config file, `credentials.json`,
`.credential-secret`, `.sessions.json` and `.devices.json` as well as
`environ` and `cmdline` below `/proc`. A flow that needs a value of its own
gets a variable with another name, or one of its flow's environment. This is
no sandbox: flows reach every other file the server's user can read, and with
`GORED_ENABLE_EXEC` a command can do whatever that user can.

Cross-site browser requests are refused unless their origin is allowed.
`GET /api/health` and `GET /api/version` never need the token. The REST and
WebSocket API is documented in [`PROTOCOL.md`](PROTOCOL.md).
