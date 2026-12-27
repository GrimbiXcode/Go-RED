# Go-RED

Wire nodes together in the browser, press **Deploy**, and messages flow.
Go-RED works like Node-RED, but is a single Go binary with no Node.js at run
time.

<table>
  <tr>
    <td><img src="docs/screenshots/editor-light.png" alt="Go-RED editor, light theme: a deployed flow with the debug sidebar" width="100%"></td>
    <td><img src="docs/screenshots/editor-dark.png" alt="Go-RED editor, dark theme" width="100%"></td>
  </tr>
</table>

## Start

Download a program for your system from the
[releases](https://github.com/GrimbiXcode/Go-RED/releases) and start `./go-red`; their notes also say how to
run the image. Or build it yourself, with Docker:

```bash
git clone https://github.com/GrimbiXcode/Go-RED.git && cd Go-RED
make docker-build && make docker-run
```

Or with Go 1.26+ and Node 22: `make start`.

Open <http://localhost:8080>. In Docker the editor first asks for a setup code
from the log (`docker logs`) and creates your user; started directly, Go-RED
only answers on your own computer until you
[set up access](docs/CONFIGURATION.md#who-can-reach-the-server). Then wire an **Inject** to a **Debug** node, press
**Deploy** and click the button on the inject node.

## What you get

- **Editor** with 135 built-in nodes, subflows, undo, search and Git projects (branches, sync, merging by node), in
  English and German.
- **Dashboards** for phone, tablet and desktop: right-click a node and choose
  *Show on dashboard*.
- **Node-RED compatible**: imports and exports `flows.json`, runs JavaScript
  functions and JSONata, and offers the same admin API.
- **Safe to run**: closed to the network until there is a login, HTTPS, encrypted credentials, users and rights, a log of who did what, automatic
  backups, Prometheus metrics with [Grafana dashboards](grafana/README.md).

Not included: installing npm nodes from the editor. Some of them run through
an [extension](docs/EXTENSIONS.md). Dashboards from Node-RED are not converted.

## More

| | |
|---|---|
| [Configuration](docs/CONFIGURATION.md) | port, HTTPS, users, access token, storage |
| [Writing a node](docs/NODE_DEVELOPMENT.md) | in Go, or in any language as an [extension](docs/EXTENSIONS.md) |
| [API](docs/PROTOCOL.md) | REST and WebSocket |
| [Architecture](docs/ARCHITECTURE.md) | how it works inside |
| [Performance](docs/PERFORMANCE.md) | measured, and how |
| [Contributing](AGENTS.md) | layout and rules; `make dev` to work on it, `make check` before a pull request |
| [Changes](CHANGELOG.md) | what is new, and what to know before you rely on it |
| [Security](SECURITY.md) | how to report a weakness |

The nodes for Siemens S7, Allen-Bradley, BACnet and KNX were not tested on real
devices yet; [tell us](https://github.com/GrimbiXcode/Go-RED/issues) how they do on yours.

MIT, see [LICENSE](LICENSE).
