// Package httplistener provides the "http-listener" config node: the port,
// address, TLS settings and limits of endpoints ("http in",
// "websocket-listener"). It opens nothing itself; the port opens with the
// first endpoint that uses it (internal/nodes/httpserver) and is shared with
// the listeners of other flows on the same address.
package httplistener

import (
	"crypto/tls"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// TLSProvider is implemented by tls-config.
type TLSProvider interface {
	TLSConfig() (*tls.Config, error)
	// Identity is equal for nodes that load the same certificates.
	Identity() string
}

// Node holds a listener's configuration.
type Node struct {
	listener    httpserver.Listener
	tls         string // ID of a tls-config node, empty for plain HTTP
	clientCerts string
}

// HTTPListener implements httpserver.ListenerProvider.
func (n *Node) HTTPListener(getNode func(id string) (registry.Node, bool)) (*httpserver.Listener, error) {
	l := n.listener
	if n.tls == "" {
		return &l, nil
	}
	node, _ := getNode(n.tls)
	material, ok := node.(TLSProvider)
	if !ok {
		return nil, fmt.Errorf("http-listener: the TLS configuration %q does not exist or is disabled", n.tls)
	}
	l.TLS = &httpserver.TLS{Load: material.TLSConfig, Identity: material.Identity(), ClientCerts: n.clientCerts}
	return &l, nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	l := httpserver.Listener{
		Address:      strings.TrimSpace(c.String("address", "")),
		Port:         c.Int("port", 0),
		MaxBodyBytes: int64(c.Float("maxBodyMB", 0) * (1 << 20)),
		ReadTimeout:  time.Duration(c.Float("readTimeout", 0) * float64(time.Second)),
	}
	if l.Port < 1 || l.Port > 65535 {
		return fmt.Errorf("http-listener: port must be between 1 and 65535")
	}
	if l.MaxBodyBytes < 0 || l.ReadTimeout < 0 {
		return fmt.Errorf("http-listener: limits must not be negative")
	}
	if path := strings.Trim(c.String("basePath", ""), "/ "); path != "" {
		l.BasePath = "/" + path
		if err := httpserver.CheckPath(l.BasePath); err != nil || strings.Contains(path, "*") {
			return fmt.Errorf("http-listener: base path %q is not possible", l.BasePath)
		}
	}
	for _, origin := range base.TrimmedList(c.StringSlice("origins")) {
		if u, err := url.Parse(origin); origin != "*" && (err != nil || u.Scheme == "" || u.Host == "" || u.Path != "") {
			return fmt.Errorf("http-listener: website %q must look like https://host[:port]", origin)
		}
		l.AllowedOrigins = append(l.AllowedOrigins, origin)
	}
	var err error
	if l.TrustedProxies, err = base.Prefixes(c.StringSlice("trustedProxies")); err != nil {
		return fmt.Errorf("http-listener: trusted proxy: %w", err)
	}
	n.tls = c.String("tls", "")
	n.clientCerts = c.String("clientCerts", "off")
	switch n.clientCerts {
	case "off":
		n.clientCerts = httpserver.ClientCertsOff
	case httpserver.ClientCertsOptional, httpserver.ClientCertsRequired:
		if n.tls == "" {
			return fmt.Errorf("http-listener: client certificates need a TLS configuration")
		}
	default:
		return fmt.Errorf("http-listener: unknown client certificate mode %q", n.clientCerts)
	}
	if _, err := netip.ParseAddr(l.Address); err != nil && strings.ContainsAny(l.Address, ":/ ") {
		return fmt.Errorf("http-listener: address %q is neither an IP address nor a host name", l.Address)
	}
	n.listener = l
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("http-listener", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "http-listener",
		Type:        "http-listener",
		Name:        "HTTP Listener",
		Description: "Port, TLS and limits for HTTP and WebSocket endpoints",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"port":    {Type: "number", Default: float64(8443), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 1, Widget: registry.WidgetNumber},
				"address": {Type: "string", Default: "", Label: "Address", Placeholder: "every address of this host", Order: 2, Widget: registry.WidgetText},
				"basePath": {Type: "string", Default: "", Label: "Base path", Placeholder: "/api", Order: 3, Widget: registry.WidgetText,
					Description: "Put before the path of every endpoint"},
				"tls": {Type: "string", Default: "", Label: "TLS configuration", Group: "TLS", Order: 4, Widget: registry.WidgetNodeSelect,
					NodeTypes: []string{"tls-config"}, Description: "Empty: not encrypted"},
				"clientCerts": {Type: "string", Default: "off", Label: "Client certificates", Group: "TLS", Order: 5, Widget: registry.WidgetSelect,
					Options:     []registry.Option{{Value: "off", Label: "Not asked for"}, {Value: "optional", Label: "Checked if sent"}, {Value: "required", Label: "Required"}},
					Description: "Checked with the CA of the TLS configuration"},
				"origins": {Type: "array", Default: []interface{}{}, Label: "Websites that may call", Placeholder: "https://intranet.example", Group: "Access", Order: 6, Widget: registry.WidgetStringList},
				"trustedProxies": {Type: "array", Default: []interface{}{}, Label: "Trusted proxies", Placeholder: "10.0.0.5 or 10.0.0.0/24", Group: "Access", Order: 7, Widget: registry.WidgetStringList,
					Description: "Their X-Forwarded-For names the client"},
				"maxBodyMB": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Largest body (MiB)", Group: "Limits", Order: 8, Widget: registry.WidgetNumber,
					Description: "0 = the server's limit"},
				"readTimeout": {Type: "number", Default: float64(60), Min: base.FloatPtr(0), Label: "Time to send the body", Group: "Limits", Order: 9, Widget: registry.WidgetDuration, Unit: "s"},
			},
			Required: []string{"port"},
		},
		Help: "**Where endpoints listen.** `http in` and `websocket-listener` nodes choose a listener; without one they use the server's own port (1880, not encrypted).\n\n" +
			"Listeners of several flows can use the same port as long as their address, TLS configuration and client certificate setting are the same. The certificate is read again every minute, so a renewed one needs no deploy.\n\n" +
			"*Websites that may call*: pages of other sites, `https://host[:port]`, may only send requests if they are named here (`*`: all of them).\n\n*Trusted proxies*: name your reverse proxy here, otherwise address lists and rate limits see the proxy instead of the client. The server's administrator can set a lower limit for the body and a higher TLS version, and decides which paths may do without an access profile (`http-auth`).",
		Icon: "server",
		Tags: []string{"config", "http", "https", "tls", "port", "server", "cors"},
	})
	if err != nil {
		panic(err)
	}
}
