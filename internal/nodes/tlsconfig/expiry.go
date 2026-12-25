package tlsconfig

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	// expiryNotice is how long before its end a certificate is reported.
	expiryNotice = 30 * 24 * time.Hour
	// expiryCheck is how often the certificates are read again: those in
	// files are renewed there.
	expiryCheck = 12 * time.Hour
)

// Expiry is when the certificates of a running tls-config node end.
type Expiry struct {
	FlowID, NodeID, Name string
	// Kind is "certificate" or "ca", or "server" for the certificate of the
	// editor's own port, which belongs to no node.
	Kind string
	Ends time.Time
}

var (
	watchedMu sync.Mutex
	watched   = map[*Node][]Expiry{}
	server    func() (time.Time, error)
)

// WatchServer adds the certificate of the server itself: ends says when the
// one in use now ends.
func WatchServer(ends func() (time.Time, error)) {
	watchedMu.Lock()
	defer watchedMu.Unlock()
	server = ends
}

// Recheck reads the certificates of all running nodes again.
func Recheck() {
	watchedMu.Lock()
	nodes := slices.Collect(maps.Keys(watched))
	watchedMu.Unlock()
	now := time.Now()
	for _, n := range nodes {
		n.check(n.rt, now)
	}
}

// Expiries lists the certificates of all running tls-config nodes and of the
// server.
func Expiries() []Expiry {
	watchedMu.Lock()
	ends := server
	watchedMu.Unlock()
	var all []Expiry
	if ends != nil {
		if at, err := ends(); err == nil {
			all = append(all, Expiry{Name: "Go-RED server", Kind: "server", Ends: at})
		}
	}
	watchedMu.Lock()
	defer watchedMu.Unlock()
	for _, list := range watched {
		all = append(all, list...)
	}
	slices.SortFunc(all, func(a, b Expiry) int {
		return strings.Compare(a.FlowID+"\x00"+a.NodeID+"\x00"+a.Kind, b.FlowID+"\x00"+b.NodeID+"\x00"+b.Kind)
	})
	return all
}

// Open implements registry.Opener: from now on the node shows when its
// certificates end.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.stop, n.rt = make(chan struct{}), rt
	n.check(rt, time.Now())
	go func() {
		ticker := time.NewTicker(expiryCheck)
		defer ticker.Stop()
		for {
			select {
			case <-n.stop:
				return
			case now := <-ticker.C:
				n.check(rt, now)
			}
		}
	}()
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.stopOnce.Do(func() {
		if n.stop != nil {
			close(n.stop)
		}
		watchedMu.Lock()
		delete(watched, n)
		n.closed = true
		watchedMu.Unlock()
	})
	return nil
}

// check reads the certificates and shows what it finds. A node without any
// shows nothing.
func (n *Node) check(rt *registry.NodeRuntime, now time.Time) {
	m, err := n.load()
	var ends []Expiry
	if err == nil {
		ends = m.ends()
	}
	if rt != nil {
		for i := range ends {
			ends[i].FlowID, ends[i].NodeID, ends[i].Name = rt.FlowID, rt.NodeID, rt.NodeName
		}
	}
	watchedMu.Lock()
	if n.closed {
		watchedMu.Unlock()
		return
	}
	watched[n] = ends
	watchedMu.Unlock()
	if err != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "certificates cannot be read"})
		slog.Warn("tls-config: certificates cannot be read", "node", nodeName(rt), "err", err)
		return
	}
	if len(ends) == 0 {
		return
	}
	first := slices.MinFunc(ends, func(a, b Expiry) int { return a.Ends.Compare(b.Ends) })
	what := map[string]string{"certificate": "certificate", "ca": "CA"}[first.Kind]
	day := first.Ends.UTC().Format(time.DateOnly)
	switch left := first.Ends.Sub(now); {
	case left <= 0:
		rt.Status(registry.Status{Fill: "red", Shape: "dot", Text: fmt.Sprintf("%s expired on %s", what, day)})
		slog.Warn("tls-config: "+what+" has expired", "node", nodeName(rt), "on", day)
	case left < expiryNotice:
		rt.Status(registry.Status{Fill: "yellow", Shape: "dot", Text: fmt.Sprintf("%s expires on %s", what, day)})
		slog.Warn("tls-config: "+what+" expires soon", "node", nodeName(rt), "on", day)
	default:
		rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("%s valid until %s", what, day)})
	}
}

func nodeName(rt *registry.NodeRuntime) string {
	if rt == nil {
		return ""
	}
	return rt.FlowID + "/" + rt.NodeID
}

// ends finds the end of the own certificate, whose chain is only as good as
// its shortest part, and of the CA. Of several CAs the last one counts: a
// list may still hold old ones.
func (m *material) ends() []Expiry {
	var out []Expiry
	if own := parseAll(m.cert); len(own) > 0 {
		end := slices.MinFunc(own, func(a, b *x509.Certificate) int { return a.NotAfter.Compare(b.NotAfter) }).NotAfter
		out = append(out, Expiry{Kind: "certificate", Ends: end})
	}
	if ca := parseAll(m.ca); len(ca) > 0 {
		end := slices.MaxFunc(ca, func(a, b *x509.Certificate) int { return a.NotAfter.Compare(b.NotAfter) }).NotAfter
		out = append(out, Expiry{Kind: "ca", Ends: end})
	}
	return out
}

func parseAll(data []byte) []*x509.Certificate {
	var out []*x509.Certificate
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			return out
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
			out = append(out, cert)
		}
	}
}
