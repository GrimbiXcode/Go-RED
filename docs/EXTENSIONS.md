# Extensions

An extension is a process that provides node types. Go-RED starts it, talks
to it over standard input and output, and treats its nodes like built-in
ones: palette, edit tray, deploy, Catch nodes, credentials. It can be
written in any language. Status: prototype; the protocol is version 1 and
may still change.

`extensions/example/upper.js` is a complete extension in some 60 lines.

## Configuration

Only the YAML file (`-config`) can set extensions, since they are programs
the server runs with its own rights:

```yaml
extensions:
  - name: upper
    command: [node, /opt/go-red/extensions/example/upper.js]
    dir: /var/lib/upper        # working directory, optional
    env: { LOG_LEVEL: debug }  # added to the environment, optional
```

The command runs without a shell. The process gets the server's
environment without the `GORED_*` variables. All extensions start before
the flows are loaded, and each has 15 seconds to name its node types. One
that fails is logged and left out; its nodes then run as placeholders (see
unknown types in `docs/PROTOCOL.md`) until the server is restarted.

An extension is not sandboxed. Install only what you would run yourself.

## Protocol

One JSON object per line, UTF-8, at most 64 MiB. Standard output belongs to
the protocol (a line that is not a message is logged and skipped); standard
error goes to the server's log. When standard input ends, the extension
must exit; after 3 seconds it is killed.

Server to extension:

| Message | Meaning |
|---|---|
| `{type: "init", protocol: 1}` | first message; answer with `hello` |
| `{type: "open", node, nodeType, id, flow, name, config}` | a node was deployed. `node` is a number that names this instance in every later message; `id` and `flow` are the IDs in the editor. Secrets in `config` are in clear text. Nodes of a flow, config nodes included, are opened in any order |
| `{type: "input", node, seq, msg}` | a message arrived; answer with one `done` |
| `{type: "close", node}` | the node was undeployed; release what it holds and answer with `closed` (the server waits up to 5 seconds) |

Extension to server:

| Message | Meaning |
|---|---|
| `{type: "hello", protocol: 1, nodes: [...]}` | the node types, as in `GET /api/nodes` (`docs/PROTOCOL.md`, "Node schemas"). `type` is required; port IDs are set by the server (`input`; `output`, `1`, `2`, …). A type that is invalid or already exists is skipped |
| `{type: "send", node, port, msg}` | send `msg` from output `port` (from 0, which may be left out), at any time |
| `{type: "done", node, seq, error?}` | the message `seq` is handled, or failed with `error` (Catch nodes, error counter) |
| `{type: "error", node, error, msg?}` | an error that belongs to no `seq` |
| `{type: "status", node, fill, shape, text}` | the node's status |
| `{type: "log", node, level, text}` | an entry in the debug sidebar (`debug`, `warn`, `error`) |
| `{type: "closed", node}` | answer to `close` |

Two kinds of values need a special form inside `msg`: binary data is
`{"$buffer": "<base64>"}`, and something only the server can hold (the
open request of an `http in` node) is `{"$ref": "<id>"}`. Send a `$ref`
back unchanged and the server puts the original in its place; each node
keeps the last 1024.

A message occupies one of its flow's execution slots until `done`, and
fails after the node timeout (30 seconds) without it.

When the process ends, messages in progress fail, its nodes show `extension
stopped`, and it is started again after 1 second (doubling up to 30) with an
`open` for every deployed node. What it kept in memory is gone.

## Node-RED contrib nodes

`extensions/node-red-host/host.js` is an extension that loads Node-RED
modules from npm. It needs Node.js and nothing else:

```bash
mkdir nodes && cd nodes && npm init -y && npm install node-red-contrib-moment
```

```yaml
extensions:
  - name: contrib
    command: [node, extensions/node-red-host/host.js, nodes, node-red-contrib-moment]
```

It reads the type definitions from each node's HTML file (defaults become
form fields, `type: "x"` a choice of config nodes, `credentials` secrets),
and gives the code a `RED` object with `nodes`, `util`, `log`, `events` and
contexts. The Node-RED import takes over properties and credentials of these
types under their own names.

Tried with real modules: `node-red-contrib-moment`, `node-red-node-random`
and `node-red-node-feedparser` ran in a flow. `node-red-node-smooth`,
`node-red-node-email` and `node-red-contrib-influxdb` load, but were not run.

What is missing in the prototype:

- The node's own edit dialog; the generated form shows every property as a
  plain field, numbers as text.
- `RED.httpNode` and `RED.httpAdmin` (dashboards, nodes with own endpoints).
- Context is the host's own and in memory, not the flow's in Go-RED.
- Config nodes that are built into Go-RED (`tls-config`, `mqtt-broker`).
- Config nodes inside a subflow that is used several times in one flow.
- Output counts that depend on the configuration.
