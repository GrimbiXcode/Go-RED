// Package httpclient is what nodes that send HTTP requests share: the
// transport with its TLS and proxy settings, and how a request proves who
// sends it. It registers no node; "http request" and the "http-login" config
// node use it.
package httpclient

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpproxy"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Connection is how to reach a server.
type Connection struct {
	// TLS and Proxy are IDs of a tls-config and an "http proxy" node, or "".
	TLS   string
	Proxy string
	// Insecure accepts every certificate; a tls-config decides itself.
	Insecure bool
}

// Transport makes a transport that connects only to what the server
// releases to flows. The caller closes its idle connections. Not for
// SetConfig: the config nodes are looked up in rt.
func (c Connection) Transport(rt *registry.NodeRuntime) (*http.Transport, error) {
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return hostguard.Dial(ctx, net.Dialer{}, network, address)
	}}
	if c.TLS != "" {
		provider, err := lookup[tlsconfig.Provider](rt, c.TLS, "tls-config")
		if err != nil {
			return nil, err
		}
		if transport.TLSClientConfig, err = provider.TLSConfig(); err != nil {
			return nil, err
		}
	} else if c.Insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	if c.Proxy != "" {
		provider, err := lookup[httpproxy.Provider](rt, c.Proxy, "http proxy")
		if err != nil {
			return nil, err
		}
		transport.Proxy = hostguard.Proxy(provider.ProxyFunc())
	}
	return transport, nil
}

func lookup[T any](rt *registry.NodeRuntime, id, kind string) (found T, err error) {
	node, ok := rt.GetNode(id)
	if !ok {
		return found, fmt.Errorf("the %s node %q does not exist or is disabled", kind, id)
	}
	if found, ok = node.(T); !ok {
		return found, fmt.Errorf("node %q is not a %s", id, kind)
	}
	return found, nil
}
