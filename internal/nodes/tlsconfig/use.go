package tlsconfig

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Property is the "tls" property of a node that connects to others.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "TLS configuration", Order: order, Widget: registry.WidgetNodeSelect,
		NodeTypes: []string{"tls-config"}, Description: "Empty: not encrypted"}
}

// Find returns the tls-config node id.
func Find(rt *registry.NodeRuntime, id string) (Provider, error) {
	node, ok := rt.GetNode(id)
	if !ok {
		return nil, fmt.Errorf("the tls-config node %q does not exist or is disabled", id)
	}
	p, ok := node.(Provider)
	if !ok {
		return nil, fmt.Errorf("node %q is not a tls-config", id)
	}
	return p, nil
}

// Load returns the configuration of the tls-config node id. It reads the
// certificates; call it for every connection, so that renewed ones need no
// deploy.
func Load(rt *registry.NodeRuntime, id string) (*tls.Config, error) {
	provider, err := Find(rt, id)
	if err != nil {
		return nil, setupError{err}
	}
	config, err := provider.TLSConfig()
	if err != nil {
		return nil, setupError{err}
	}
	return config, nil
}

// setupError is a tls-config node that cannot be used.
type setupError struct{ error }

func (e setupError) Unwrap() error { return e.error }

// Conn is an encrypted connection made by Dial.
type Conn struct {
	*tls.Conn
	certificateAsked bool
}

// RefusalWait bounds how long Confirm waits for the peer. A peer that says
// nothing and stays connected costs every message this long.
const RefusalWait = 500 * time.Millisecond

// Confirm finds out whether the peer accepted this side's certificate, after
// everything was written. With TLS 1.3 the handshake is over before the peer
// has checked it, so what is written to a peer that then refuses would seem
// to have arrived. It ends the writing side.
func (c *Conn) Confirm() error {
	if !c.Unconfirmed() {
		return nil
	}
	_ = c.CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(RefusalWait))
	_, err := io.Copy(io.Discard, io.LimitReader(c, 1<<20))
	if Failed(err) {
		return err
	}
	return nil // silence, or an end without a complaint
}

// Unconfirmed reports whether the peer may still refuse this side's
// certificate, as described at Confirm. A reader of the connection learns of
// it.
func (c *Conn) Unconfirmed() bool {
	return c.certificateAsked && c.ConnectionState().Version >= tls.VersionTLS13
}

// Dial connects to address, encrypted if id names a tls-config node. Only
// what the server releases to flows can be reached.
func Dial(ctx context.Context, rt *registry.NodeRuntime, id string, dialer net.Dialer, address string) (net.Conn, error) {
	if id == "" {
		return hostguard.Dial(ctx, dialer, "tcp", address)
	}
	config, err := Load(rt, id)
	if err != nil {
		return nil, err
	}
	if config.ServerName == "" {
		config.ServerName, _, _ = net.SplitHostPort(address)
	}
	c := &Conn{}
	own := config.Certificates
	config.GetClientCertificate = func(asked *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		c.certificateAsked = true
		for i := range own {
			if asked.SupportsCertificate(&own[i]) == nil {
				return &own[i], nil
			}
		}
		return &tls.Certificate{}, nil // none, as crypto/tls does it
	}
	if dialer.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dialer.Timeout)
		defer cancel()
	}
	if !dialer.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dialer.Deadline)
		defer cancel()
	}
	conn, err := hostguard.Dial(ctx, dialer, "tcp", address)
	if err != nil {
		return nil, err
	}
	if c.Conn, err = Handshake(ctx, conn, config); err != nil {
		return nil, fmt.Errorf("TLS with %s: %w", address, err)
	}
	return c, nil
}

// errHungUp is what a port that expects no TLS often does.
var errHungUp = errors.New("the other end hung up during the TLS handshake; it may not use TLS on this port")

// Handshake encrypts conn, which it closes if that fails.
func Handshake(ctx context.Context, conn net.Conn, config *tls.Config) (*tls.Conn, error) {
	secure := tls.Client(conn, config)
	err := secure.HandshakeContext(ctx)
	if err == nil {
		return secure, nil
	}
	_ = conn.Close()
	if ctx.Err() == nil && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)) {
		err = errHungUp
	}
	return nil, err
}

// Failed reports whether err says that the tls-config node cannot be used or
// the two sides do not agree on TLS: a certificate one does not accept, no common version, or a peer
// that does not speak TLS. Trying again does not help until somebody
// changes something.
func Failed(err error) bool {
	var setup setupError
	var certificate *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var op *net.OpError
	return errors.Is(err, errHungUp) || errors.As(err, &setup) || errors.As(err, &certificate) || errors.As(err, &record) ||
		errors.As(err, &op) && (op.Op == "remote error" || op.Op == "local error")
}
