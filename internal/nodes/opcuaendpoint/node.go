// Package opcuaendpoint provides the "opcua-endpoint" config node: an OPC UA
// server with the named values it has. The nodes "opcua read", "opcua write",
// "opcua subscribe", "opcua method" and "opcua browse" use its connection.
package opcuaendpoint

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What flows may write.
const (
	WriteNothing = "off"
	WriteValues  = "values"
	WriteAll     = "all"
)

// Whom the node trusts.
const (
	trustListed = "listed"
	trustCA     = "ca"
	trustAny    = "any"
)

const defaultPort = "4840"

// ErrReadOnly is returned for a write the configuration does not allow.
var ErrReadOnly = errors.New(`writing is switched off in the OPC UA endpoint ("Flows may write")`)

// Value is a value with a name.
type Value struct {
	Name, Unit string
	Address    opcua.Address
}

// Node holds the configuration and the connection.
type Node struct {
	settings            opcua.Settings
	address             string // host:port
	trust, ca, own, usr string
	fingerprints        []string
	writes              string
	methods             bool
	values              []Value
	byName              map[string]Value
	client              *opcua.Client
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	if err := n.configure(base.Config(config)); err != nil {
		return fmt.Errorf("opcua-endpoint: %w", err)
	}
	return nil
}

func (n *Node) configure(c base.Config) error {
	target, err := url.Parse(strings.TrimSpace(c.String("url", "")))
	if err != nil || target.Scheme != "opc.tcp" || target.Hostname() == "" || target.User != nil {
		return fmt.Errorf("the address must look like opc.tcp://192.168.0.10:4840")
	}
	if target.Port() == "" {
		target.Host = net.JoinHostPort(target.Hostname(), defaultPort)
	}
	n.address = target.Host
	n.settings = opcua.Settings{
		URL: target.String(), Mode: c.String("security", opcua.ModeEncrypt), Policy: c.String("policy", opcua.PolicyBest),
		Login: c.String("login", opcua.LoginNone), User: c.String("user", ""), Password: c.String("password", ""),
		Timeout: c.Duration("timeoutMs", 5*time.Second),
	}
	n.trust, n.ca = c.String("trust", trustListed), c.String("ca", "")
	n.own, n.usr = c.String("certificate", ""), c.String("userCertificate", "")
	n.writes, n.methods = c.String("writes", WriteNothing), c.Bool("methods", false)
	switch {
	case !opcua.IsMode(n.settings.Mode):
		return fmt.Errorf("unknown security %q", n.settings.Mode)
	case !opcua.IsPolicy(n.settings.Policy):
		return fmt.Errorf("unknown security policy %q", n.settings.Policy)
	case !opcua.IsLogin(n.settings.Login):
		return fmt.Errorf("unknown login %q", n.settings.Login)
	case n.settings.Login == opcua.LoginUser && n.settings.User == "":
		return fmt.Errorf("a user name is required")
	case n.settings.Login == opcua.LoginCertificate && n.usr == "":
		return fmt.Errorf("a certificate to log in with is required")
	case n.trust != trustListed && n.trust != trustCA && n.trust != trustAny:
		return fmt.Errorf("unknown trust %q", n.trust)
	case n.settings.Mode != opcua.ModeNone && n.trust == trustCA && n.ca == "":
		return fmt.Errorf("a TLS configuration with the certificate authority is required")
	case n.settings.Timeout <= 0:
		return fmt.Errorf("the time to wait for an answer must be positive")
	case n.writes != WriteNothing && n.writes != WriteValues && n.writes != WriteAll:
		return fmt.Errorf("unknown permission %q", n.writes)
	}
	for _, text := range base.TrimmedList(c.StringSlice("fingerprints")) {
		fingerprint, err := opcua.ParseFingerprint(text)
		if err != nil {
			return err
		}
		n.fingerprints = append(n.fingerprints, fingerprint)
	}
	return n.setValues(c)
}

func (n *Node) setValues(c base.Config) error {
	n.byName = map[string]Value{}
	for _, item := range c.Slice("values") {
		fields, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("a value must be an object")
		}
		f := base.Config(fields)
		v := Value{Name: strings.TrimSpace(f.String("name", "")), Unit: strings.TrimSpace(f.String("unit", ""))}
		if v.Name == "" {
			return fmt.Errorf("a value has no name")
		}
		if _, twice := n.byName[v.Name]; twice {
			return fmt.Errorf("there are two values with the name %q", v.Name)
		}
		var err error
		if v.Address, err = opcua.ParseAddress(f.String("nodeId", "")); err != nil {
			return fmt.Errorf("%s: %w", v.Name, err)
		}
		n.byName[v.Name] = v
		n.values = append(n.values, v)
	}
	return nil
}

// Open implements registry.Opener. It does not connect yet; the first
// request does.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	set, address := n.settings, n.address
	set.Name = appcert.Name()
	set.Dialer = func() (*net.Dialer, error) { return hostguard.Dialer(address) }
	set.Own = func() (*tls.Certificate, error) { return n.certificate(rt, n.own) }
	set.UserCertificate = func() (*tls.Certificate, error) { return loadCertificate(rt, n.usr) }
	set.Trust = opcua.Trust{Any: n.trust == trustAny}
	switch n.trust {
	case trustListed:
		set.Trust.Fingerprints = n.fingerprints
	case trustCA:
		set.Trust.Roots = func() (*x509.CertPool, error) {
			config, err := tlsconfig.Load(rt, n.ca)
			if err != nil {
				return nil, err
			}
			if config.RootCAs == nil {
				return nil, errors.New("the TLS configuration has no certificate authority")
			}
			return config.RootCAs, nil
		}
	}
	n.client = opcua.New(set)
	return nil
}

// certificate is the one in a tls-config, or that of this server.
func (n *Node) certificate(rt *registry.NodeRuntime, id string) (*tls.Certificate, error) {
	if id == "" {
		return appcert.Get()
	}
	return loadCertificate(rt, id)
}

func loadCertificate(rt *registry.NodeRuntime, id string) (*tls.Certificate, error) {
	config, err := tlsconfig.Load(rt, id)
	if err != nil {
		return nil, err
	}
	if len(config.Certificates) == 0 {
		return nil, errors.New("the TLS configuration has no certificate with a key")
	}
	cert := config.Certificates[0]
	if cert.Leaf == nil {
		if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return nil, err
		}
	}
	return &cert, nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.client != nil {
		n.client.Close()
	}
	return nil
}

// Find returns the config node id of a node's runtime.
func Find(ctx context.Context, id string) (*Node, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, fmt.Errorf("no runtime available")
	}
	node, _ := rt.GetNode(id)
	n, ok := node.(*Node)
	if !ok || n.client == nil {
		return nil, nil, fmt.Errorf("the OPC UA endpoint %q does not exist, is disabled or could not be set up", id)
	}
	return n, rt, nil
}

// Client is the connection.
func (n *Node) Client() *opcua.Client { return n.client }

// Target is the host:port of the server.
func (n *Node) Target() string { return n.address }

// Values returns the values with these names, all for none.
func (n *Node) Values(names []string) ([]Value, error) {
	if len(names) == 0 {
		if len(n.values) == 0 {
			return nil, fmt.Errorf("the OPC UA endpoint has no values")
		}
		return n.values, nil
	}
	values := make([]Value, 0, len(names))
	for _, name := range names {
		v, ok := n.byName[name]
		if !ok {
			return nil, fmt.Errorf("the OPC UA endpoint has no value %q", name)
		}
		values = append(values, v)
	}
	return values, nil
}

// MayWrite returns an error if flows may not write the values, or
// everything.
func (n *Node) MayWrite(everything bool) error {
	switch {
	case n.writes == WriteAll, n.writes == WriteValues && !everything:
		return nil
	case n.writes == WriteValues:
		return fmt.Errorf("the OPC UA endpoint lets flows write its named values only")
	}
	return ErrReadOnly
}

// MayCall returns an error if flows may not call methods.
func (n *Node) MayCall() error {
	if !n.methods {
		return errors.New(`calling methods is switched off in the OPC UA endpoint ("Flows may call methods")`)
	}
	return nil
}

// Explore implements registry.Explorer.
func (n *Node) Explore(ctx context.Context, query registry.ExploreQuery) (*registry.ExploreResult, error) {
	switch query.Kind {
	case registry.ExplorePeer:
		return n.peer(ctx)
	case registry.ExploreItems:
		parent := opcua.RootAddress
		if query.Parent != "" {
			var err error
			if parent, err = opcua.ParseAddress(query.Parent); err != nil {
				return nil, err
			}
		}
		nodes, more, err := n.client.Browse(ctx, parent)
		if err != nil {
			return nil, err
		}
		out := &registry.ExploreResult{Items: make([]registry.ExploreItem, len(nodes)), More: more}
		for i, node := range nodes {
			out.Items[i] = registry.ExploreItem{ID: node.Address.String(), Name: node.Name, Kind: node.Class, Type: node.Type, Writable: node.Writable}
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown question %q", query.Kind)
}

func (n *Node) peer(ctx context.Context) (*registry.ExploreResult, error) {
	offers, cert, err := n.client.Discover(ctx)
	if err != nil {
		return nil, err
	}
	out := &registry.ExploreResult{Peer: forPeople(cert)}
	for _, o := range offers {
		out.Offers = append(out.Offers, o.String())
	}
	own, err := n.client.Own()
	if err != nil {
		return nil, fmt.Errorf("the certificate of Go-RED: %w", err)
	}
	described, err := opcua.Describe(own.Leaf.Raw)
	if err != nil {
		return nil, err
	}
	out.Own = forPeople(&described)
	out.Own.PEM = string(appcert.PEM(own))
	return out, nil
}

func forPeople(c *opcua.Certificate) *registry.PeerCertificate {
	if c == nil {
		return nil
	}
	return &registry.PeerCertificate{Subject: c.Subject, Issuer: c.Issuer, SHA256: c.SHA256, SHA1: c.SHA1,
		NotBefore: c.NotBefore.UTC().Format(time.RFC3339), NotAfter: c.NotAfter.UTC().Format(time.RFC3339)}
}
