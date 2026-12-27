// Package bacnetnetwork provides the "bacnet-network" config node: how this
// computer takes part in BACnet/IP. Nodes with the same settings share the
// UDP port, also across flows, because only one can have it.
package bacnetnetwork

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const maxRetries = 10

// defaults are the settings of nodes without a network.
var defaults = bacnet.Settings{Port: bacnet.DefaultPort, Timeout: 3 * time.Second, Retries: 2}

// shared is a client with the number of nodes that use it.
type shared struct {
	*bacnet.Client
	users int
}

var (
	sharedMu sync.Mutex
	clients  = map[bacnet.Settings]*shared{}
)

// acquire returns the client for settings. Call release once.
func acquire(s bacnet.Settings) (client *bacnet.Client, release func()) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	c := clients[s]
	if c == nil {
		c = &shared{Client: bacnet.NewClient(s, bacnet.Guard{Check: hostguard.CheckTarget, Resolve: hostguard.Resolve})}
		clients[s] = c
	}
	c.users++
	return c.Client, sync.OnceFunc(func() {
		sharedMu.Lock()
		c.users--
		last := c.users == 0
		if last {
			delete(clients, s)
		}
		sharedMu.Unlock()
		if last {
			c.Close()
		}
	})
}

// Node is the config node.
type Node struct {
	settings bacnet.Settings
	client   *bacnet.Client
	release  func()
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.settings = bacnet.Settings{Port: c.Int("port", defaults.Port), Interface: strings.TrimSpace(c.String("interface", "")),
		Timeout: c.Duration("timeoutMs", defaults.Timeout), Retries: c.Int("retries", defaults.Retries)}
	if host := strings.TrimSpace(c.String("bbmd", "")); host != "" {
		n.settings.BBMD = base.Address(host, c.Int("bbmdPort", bacnet.DefaultPort))
	}
	switch {
	case n.settings.Port < 0 || n.settings.Port > 65535:
		return fmt.Errorf("bacnet-network: port %d is not valid", n.settings.Port)
	case n.settings.Timeout <= 0:
		return errors.New("bacnet-network: the time to wait for an answer must be positive")
	case n.settings.Retries < 0 || n.settings.Retries > maxRetries:
		return fmt.Errorf("bacnet-network: a read can be repeated up to %d times", maxRetries)
	}
	return nil
}

// Open implements registry.Opener. The port is opened for the first request.
func (n *Node) Open(*registry.NodeRuntime) error {
	n.client, n.release = acquire(n.settings)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.release != nil {
		n.release()
		n.release = nil
	}
	return nil
}

// Use is the network of another node: a config node or, without one, the
// usual settings.
type Use struct {
	ID      string
	client  *bacnet.Client
	release func()
}

// Open has to be called in the Open of the other node.
func (u *Use) Open() {
	if u.ID == "" {
		u.client, u.release = acquire(defaults)
	}
}

// Close has to be called in the Close of the other node.
func (u *Use) Close() {
	if u.release != nil {
		u.release()
		u.release = nil
	}
}

// Get returns the client, and the host:port that has to be released for
// finding devices.
func (u *Use) Get(rt *registry.NodeRuntime) (client *bacnet.Client, broadcast string, err error) {
	if u.client != nil {
		return u.client, defaults.Broadcast(), nil
	}
	node, _ := rt.GetNode(u.ID)
	n, ok := node.(*Node)
	if !ok || n.client == nil {
		return nil, "", fmt.Errorf("the BACnet network %q does not exist, is disabled or could not be set up", u.ID)
	}
	return n.client, n.settings.Broadcast(), nil
}

// Property is the property of a node that uses a network.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "BACnet network", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"bacnet-network"},
		Description: "Empty: UDP port 47808 on all interfaces"}
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet-network", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet-network",
		Type:        "bacnet-network",
		Name:        "BACnet network",
		Description: "How this server takes part in BACnet/IP",
		Category:    "config",
		Icon:        "network",
		Tags:        []string{"config", "bacnet", "bacnet/ip", "bbmd", "building", "hvac"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"port":      {Type: "number", Default: float64(bacnet.DefaultPort), Min: base.FloatPtr(0), Max: base.FloatPtr(65535), Label: "UDP port", Order: 1, Widget: registry.WidgetNumber, Description: "0: any free one"},
				"interface": {Type: "string", Default: "", Label: "Network interface", Order: 2, Widget: registry.WidgetText, Placeholder: "eth1", Description: "For broadcasts; empty: all"},
				"bbmd":      {Type: "string", Default: "", Label: "BBMD", Order: 3, Widget: registry.WidgetText, Placeholder: "10.20.0.1", Description: "To find devices in other networks"},
				"bbmdPort":  {Type: "number", Default: float64(bacnet.DefaultPort), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port of the BBMD", Order: 4, Widget: registry.WidgetNumber},
				"timeoutMs": {Type: "number", Default: float64(3000), Min: base.FloatPtr(1), Label: "Wait for an answer", Order: 5, Widget: registry.WidgetDuration, Unit: "ms"},
				"retries":   {Type: "number", Default: float64(2), Min: base.FloatPtr(0), Max: base.FloatPtr(maxRetries), Label: "Repeat reads", Order: 6, Widget: registry.WidgetNumber, Description: "So many times after the first try"},
			},
		},
		Help: `**How this server takes part in BACnet/IP.** BACnet devices work without it if the usual settings fit: UDP port 47808 (BAC0) on all interfaces.

- **UDP port**: only one program of a computer can have it. If another BACnet program runs here, take ` + "`0`" + `. Devices that answer broadcasts with broadcasts are not found then, so give their addresses.
- **BBMD**: broadcasts stay in one IP network. A BBMD in another one passes them on; this server registers with it as a foreign device.
- **Repeat reads**: writes are never repeated.

In Docker, broadcasts need the network of the host (` + "`--network host`" + `).

If the server limits where flows may connect to, finding devices needs ` + "`255.255.255.255:47808`" + ` or the BBMD in ` + "`flows.network`" + `, besides the devices.`,
	})
	if err != nil {
		panic(err)
	}
}
