// Package httpclientnode provides the "http-client" config node: a server
// that many "http request" nodes use together, with one base address, one
// login and the same connections. The work is done by httpclient.Shared.
package httpclientnode

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	defaultParallel = 10
	defaultFailures = 5
	defaultPause    = 30 * time.Second
	maxPause        = 24 * time.Hour
)

// Node holds the client.
type Node struct{ shared *httpclient.Shared }

// HTTPClient implements httpclient.SharedProvider.
func (n *Node) HTTPClient() *httpclient.Shared { return n.shared }

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	address, err := url.Parse(strings.TrimSpace(c.String("url", "")))
	if err != nil {
		return errors.New("http-client: the address is not valid")
	}
	if err := httpclient.CheckBase(address); err != nil {
		return fmt.Errorf("http-client: %w", err)
	}
	s := &httpclient.Shared{
		Base: address, Headers: map[string]string{}, LoginID: c.String("login", ""),
		Connection: httpclient.Connection{TLS: c.String("tls", ""), Proxy: c.String("proxy", "")},
		Parallel:   c.Int("parallel", defaultParallel), Failures: c.Int("failures", defaultFailures),
		Pause: time.Duration(c.Int64("pauseMs", defaultPause.Milliseconds())) * time.Millisecond,
		CSRF:  c.Bool("csrf", false), CSRFPath: strings.TrimSpace(c.String("csrfPath", "")),
	}
	for name, value := range c.Map("headers") {
		s.Headers[name] = base.ToString(value)
	}
	switch {
	case s.Parallel < 0:
		return errors.New("http-client: the requests at a time cannot be negative")
	case s.Failures < 0:
		return errors.New("http-client: the failures cannot be negative")
	case s.Failures > 0 && (s.Pause <= 0 || s.Pause > maxPause):
		return errors.New("http-client: the pause must be longer than 0 and at most a day")
	}
	if s.CSRF {
		if _, err := s.TokenAddress(); err != nil {
			return fmt.Errorf("http-client: address for the CSRF token: %w", err)
		}
	}
	n.shared = s
	return nil
}

// Open implements registry.Opener. The first request connects.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.shared.Changed = func(paused *httpclient.PausedError) {
		if paused == nil {
			rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "answers again"})
			rt.Debug(registry.DebugOutput{Payload: "http-client: " + n.shared.Base.Host + " answers again", Level: "info"})
			return
		}
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "paused: " + paused.Reason})
		rt.Warn(fmt.Sprintf("http-client: %s: %d requests in a row have failed (%s); one is tried every %s", n.shared.Base.Host, paused.Failed, paused.Reason, base.DurationText(n.shared.Pause)))
	}
	n.shared.Open(rt)
	if rt != nil {
		base.WarnTarget(registry.WithRuntime(context.Background(), rt), base.URLAddress(n.shared.Base.String()))
	}
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.shared != nil {
		n.shared.Close()
	}
	return nil
}

func init() {
	const connection, outage, writing = "Connection", "If the server is down", "SAP"
	err := registry.GetGlobalRegistry().RegisterFactory("http-client", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "http-client",
		Type:        "http-client",
		Name:        "HTTP Client",
		Description: "A server that many HTTP request nodes use together",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"url": {Type: "string", Default: "", Label: "Base address", Placeholder: "https://erp.example.com/api/v2", Order: 1, Widget: registry.WidgetText,
					Description: "The nodes enter only the rest, for example /orders"},
				"login": {Type: "string", Default: "", Label: "Login profile", Order: 2, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http-login"},
					Description: "Empty: no login"},
				"headers": {Type: "object", Default: map[string]any{}, Label: "Headers", Order: 3, Widget: registry.WidgetKeyValue,
					Description: "Sent with every request"},
				"tls":   {Type: "string", Default: "", Label: "TLS configuration", Group: connection, Order: 4, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"tls-config"}},
				"proxy": {Type: "string", Default: "", Label: "Proxy", Group: connection, Order: 5, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http proxy"}},
				"parallel": {Type: "number", Default: float64(defaultParallel), Min: base.FloatPtr(0), Label: "Requests at a time", Group: connection, Order: 6, Widget: registry.WidgetNumber,
					Description: "Of all nodes together; 0: no limit"},
				"failures": {Type: "number", Default: float64(defaultFailures), Min: base.FloatPtr(0), Label: "Pause after failed requests", Group: outage, Order: 7, Widget: registry.WidgetNumber,
					Description: "In a row, of all nodes together; 0: never pause"},
				"pauseMs": {Type: "number", Default: float64(defaultPause.Milliseconds()), Min: base.FloatPtr(1), Label: "Pause", Group: outage, Order: 8, Widget: registry.WidgetDuration, Unit: "ms",
					Description: "Then one request tries whether the server is back"},
				"csrf": {Type: "boolean", Default: false, Label: "Fetch a CSRF token before writing", Group: writing, Order: 9, Widget: registry.WidgetBoolean,
					Description: "SAP servers want one"},
				"csrfPath": {Type: "string", Default: "", Label: "Fetch it from", Placeholder: "/API_PRODUCTION_ORDER_2_SRV/", Group: writing, Order: 10, Widget: registry.WidgetText,
					VisibleWhen: &registry.Condition{Property: "csrf", Values: []string{"true"}}, Description: "Empty: the base address"},
			},
			Required: []string{"url"},
		},
		Help: "**A server that many `http request` nodes use together.** Choose it in those nodes under *Server*: they then enter only the rest of the address, and a new address, password or certificate is changed in one place.\n\n" +
			"**Base address.** No request of these nodes leaves it, not even with an address from a message: `../admin` and other servers are refused.\n\n" +
			"**Connections** stay open and are used again, which saves the setup of an encrypted connection for each request. If more requests come than may be sent at a time, they wait.\n\n" +
			"**If the server is down.** Requests that get no answer in time, or 502, 503 or 504, have failed. After enough of them in a row, requests fail at once instead of each waiting for its timeout, and the server is left alone. After the pause a single request is sent; if it is answered, all others follow. With a buffer in the `http request` node, or a `queue` in front, nothing is lost meanwhile.\n\n" +
			"**CSRF token.** SAP servers (OData) take POST, PUT, PATCH and DELETE only with a token that was fetched before, and with the cookies that came with it. The node fetches it when it is needed, uses it for all requests and gets a new one when the server no longer takes it. Ask the address of a service that exists; the token is good for the others, too.\n\n" +
			"How long a request may take and how often it is repeated is set in the `http request` node.\n\n" + base.NetworkHelp,
		Icon: "server",
		Tags: []string{"config", "http", "client", "server", "base url", "api", "rest", "connection pool", "circuit breaker"},
	})
	if err != nil {
		panic(err)
	}
}
