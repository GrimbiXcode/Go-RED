// Package influxconnection provides the "influxdb-connection" config node: a
// database of InfluxDB 1, 2 or 3. "influxdb write" and "influxdb query" use
// it and share its connections.
package influxconnection

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// version3Name is what version 3 takes as the name of a database. It refuses
// others like bad values, and a buffer would give the messages up.
var version3Name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Node holds the configuration and the connections.
type Node struct {
	client     influx.Client
	connection httpclient.Connection
	rt         *registry.NodeRuntime

	mu        sync.Mutex
	transport *http.Transport // nil until it is needed
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.client = influx.Client{Version: influx.Version(c.String("version", string(influx.V2))), Database: strings.TrimSpace(c.String("database", ""))}
	n.connection = httpclient.Connection{TLS: c.String("tls", ""), Proxy: c.String("proxy", "")}
	address, err := url.Parse(strings.TrimSpace(c.String("url", "")))
	switch {
	case err != nil:
		return errors.New("influxdb-connection: the address is not valid")
	case address.Scheme != "http" && address.Scheme != "https" || address.Hostname() == "":
		return errors.New("influxdb-connection: an address with http:// or https:// is required")
	case address.User != nil || address.RawQuery != "" || address.Fragment != "":
		return errors.New("influxdb-connection: the address must be without a login and without parameters")
	case n.client.Database == "":
		return errors.New("influxdb-connection: a database or bucket is required")
	}
	n.client.URL = address
	switch n.client.Version {
	case influx.V1:
		n.client.User, n.client.Password, n.client.Retention = c.String("user", ""), c.String("password", ""), strings.TrimSpace(c.String("retention", ""))
	case influx.V2:
		n.client.Org, n.client.Token = strings.TrimSpace(c.String("org", "")), strings.TrimSpace(c.String("token", ""))
		if n.client.Org == "" {
			return errors.New("influxdb-connection: an organization is required")
		}
	case influx.V3:
		n.client.Token = strings.TrimSpace(c.String("token", ""))
		if !version3Name.MatchString(n.client.Database) {
			return errors.New("influxdb-connection: the name of a database of InfluxDB 3 has only letters, digits, - and _")
		}
	default:
		return fmt.Errorf("influxdb-connection: unknown version %q", n.client.Version)
	}
	return nil
}

// Open implements registry.Opener. The first request connects.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.forget()
	return nil
}

func (n *Node) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.transport != nil {
		n.transport.CloseIdleConnections()
		n.transport = nil
	}
}

func (n *Node) http() (*http.Client, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.transport == nil {
		transport, err := n.connection.Transport(n.rt)
		if err != nil {
			return nil, err
		}
		n.transport = transport
	}
	return &http.Client{Transport: n.transport}, nil
}

// done looks at the error of a request. After one about certificates the
// next request reads them again: somebody may have renewed them.
func (n *Node) done(err error) error {
	if tlsconfig.Failed(err) {
		n.forget()
	}
	return err
}

// Version is the version of InfluxDB.
func (n *Node) Version() influx.Version { return n.client.Version }

// Write stores lines of the line protocol.
func (n *Node) Write(ctx context.Context, lines string) error {
	via, err := n.http()
	if err != nil {
		return err
	}
	return n.done(n.client.Write(ctx, via, lines))
}

// Query runs a query.
func (n *Node) Query(ctx context.Context, q influx.Query) ([]any, error) {
	via, err := n.http()
	if err != nil {
		return nil, err
	}
	rows, err := n.client.Query(ctx, via, q)
	return rows, n.done(err)
}
