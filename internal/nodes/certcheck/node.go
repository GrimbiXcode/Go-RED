// Package certcheck provides the node that tells before certificates end:
// those of the tls-config nodes, of the server and of other hosts.
package certcheck

import (
	"context"
	"crypto/tls"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The outputs.
const (
	outExpiring = iota
	outRenewed
	outEvery
)

// The states, msg.certificate.state.
const (
	stateOK       = "ok"
	stateExpiring = "expiring"
	stateExpired  = "expired"
)

const (
	maxHosts = 200
	// parallel is how many hosts are asked at once.
	parallel = 8
	stateKey = "certificates"
)

// A test shortens these.
var (
	// firstCheck gives the other flows time to start.
	firstCheck  = 10 * time.Second
	hostTimeout = 10 * time.Second
)

// certificate is one that was found.
type certificate struct {
	key  string // stays the same over a renewal
	name string
	kind string // tlsconfig.Expiry.Kind, or "host"
	flow string
	node string
	host string
	ends time.Time
}

// told is what was reported, kept in the node's context.
type told struct {
	State string    `json:"state"`
	At    time.Time `json:"at"`
}

// Node looks at certificates every Every and when a message comes.
type Node struct {
	Within time.Duration
	Every  time.Duration
	Repeat time.Duration
	Own    bool
	Hosts  []string
	Store  string

	mu   sync.Mutex // one check at a time
	rt   *registry.NodeRuntime
	told map[string]told
	now  func() time.Time
}

// Open implements registry.Opener.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	base.LoadState(rt.Context(registry.ContextScopeNode, n.Store), stateKey, &n.told)
	if n.told == nil {
		n.told = map[string]told{}
	}
	return nil
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	timer := time.NewTimer(firstCheck)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		messages, err := n.check(ctx)
		if ctx.Err() != nil {
			return nil
		}
		for _, m := range messages {
			_ = registry.SendWait(ctx, out, m.port, m.msg) // a loss is counted, otherwise the flow stops
		}
		if err != nil {
			n.rt.Error(err, nil)
		}
		timer.Reset(n.Every)
	}
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration {
	rounds := (len(n.Hosts) + parallel - 1) / parallel
	return time.Duration(rounds+1) * hostTimeout
}

// Receive implements registry.InputNode: any message starts a check.
func (n *Node) Receive(ctx context.Context, _ registry.Msg, out registry.Output) error {
	messages, err := n.check(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, m := range messages {
		out.Send(m.port, m.msg)
	}
	return err
}

type outgoing struct {
	port int
	msg  registry.Msg
}

// check looks at every certificate. The error names the hosts that did not
// answer; the messages are for the others.
func (n *Node) check(ctx context.Context) ([]outgoing, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	found, err := n.find(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	now := n.now()
	failed := map[string]bool{}
	if e, ok := err.(hostErrors); ok {
		for _, f := range e {
			failed["host/"+f.host] = true
		}
	}

	var send []outgoing
	next := map[string]told{}
	var first *certificate
	for i := range found {
		c := &found[i]
		if first == nil || c.ends.Before(first.ends) {
			first = c
		}
		state := n.state(c, now)
		before := n.told[c.key]
		msg := message(c, state, now)
		switch {
		case state == stateOK:
			if before.State != "" {
				send = append(send, outgoing{outRenewed, registry.CloneMsg(msg)})
			}
		case before.State != state || n.Repeat > 0 && now.Sub(before.At) >= n.Repeat:
			send = append(send, outgoing{outExpiring, registry.CloneMsg(msg)})
			next[c.key] = told{state, now}
		default:
			next[c.key] = before
		}
		msg["payload"] = msg["certificate"].(map[string]any)["days"]
		send = append(send, outgoing{outEvery, msg})
	}
	for key, t := range n.told { // no answer says nothing about the certificate
		if failed[key] {
			next[key] = t
		}
	}
	n.told = next
	base.KeepState(n.rt.Context(registry.ContextScopeNode, n.Store), stateKey, next)
	n.report(first, len(failed), now)
	return send, err
}

func (n *Node) state(c *certificate, now time.Time) string {
	switch left := c.ends.Sub(now); {
	case left <= 0:
		return stateExpired
	case left < n.Within:
		return stateExpiring
	}
	return stateOK
}

func message(c *certificate, state string, now time.Time) registry.Msg {
	days := math.Floor(c.ends.Sub(now).Hours() / 24)
	day := c.ends.UTC().Format(time.DateOnly)
	info := map[string]any{"name": c.name, "kind": c.kind, "state": state, "days": days, "ends": c.ends.UTC().Format(time.RFC3339)}
	for key, v := range map[string]string{"flow": c.flow, "node": c.node, "host": c.host} {
		if v != "" {
			info[key] = v
		}
	}
	text := fmt.Sprintf("%s: valid until %s", c.name, day)
	switch {
	case state == stateExpired:
		text = fmt.Sprintf("%s: expired on %s", c.name, day)
	case state == stateExpiring && days == 1:
		text = fmt.Sprintf("%s: expires in 1 day, on %s", c.name, day)
	case state == stateExpiring:
		text = fmt.Sprintf("%s: expires in %d days, on %s", c.name, int(days), day)
	}
	return registry.Msg{"topic": c.name, "payload": text, "certificate": info}
}

// report shows the certificate that ends first.
func (n *Node) report(first *certificate, failed int, now time.Time) {
	switch {
	case failed > 0:
		n.rt.Status(registry.Status{Fill: "yellow", Shape: "ring", Text: fmt.Sprintf("%d of %d hosts did not answer", failed, len(n.Hosts))})
	case first == nil:
		n.rt.Status(registry.Status{Fill: "grey", Shape: "ring", Text: "no certificates"})
	default:
		fill := map[string]string{stateOK: "green", stateExpiring: "yellow", stateExpired: "red"}[n.state(first, now)]
		n.rt.Status(registry.Status{Fill: fill, Shape: "dot", Text: message(first, n.state(first, now), now)["payload"].(string)})
	}
}

// find lists the certificates, with a name of its own for each.
func (n *Node) find(ctx context.Context) ([]certificate, error) {
	var found []certificate
	if n.Own {
		tlsconfig.Recheck()
		for _, e := range tlsconfig.Expiries() {
			name := e.Name
			if name == "" {
				name = e.NodeID
			}
			if e.Kind == "ca" {
				name += " (CA)"
			}
			found = append(found, certificate{key: strings.Join([]string{e.Kind, e.FlowID, e.NodeID}, "/"), name: name, kind: e.Kind, flow: e.FlowID, node: e.NodeID, ends: e.Ends})
		}
		names := map[string]int{}
		for _, c := range found {
			names[c.name]++
		}
		for i := range found {
			if c := &found[i]; names[c.name] > 1 {
				c.name += " " + c.flow + "/" + c.node
			}
		}
	}

	ends, errs := make([]time.Time, len(n.Hosts)), make([]error, len(n.Hosts))
	var wg sync.WaitGroup
	free := make(chan struct{}, parallel)
	for i, host := range n.Hosts {
		wg.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			ends[i], errs[i] = ask(ctx, host)
		})
	}
	wg.Wait()
	var failed hostErrors
	for i, host := range n.Hosts {
		if errs[i] != nil {
			failed = append(failed, hostError{host, errs[i]})
			continue
		}
		found = append(found, certificate{key: "host/" + host, name: host, kind: "host", host: host, ends: ends[i]})
	}
	if failed != nil {
		return found, failed
	}
	return found, nil
}

type hostError struct {
	host string
	err  error
}

type hostErrors []hostError

func (e hostErrors) Error() string {
	texts := make([]string, len(e))
	for i, f := range e {
		texts[i] = f.host + ": " + f.err.Error()
	}
	return "certificate check: " + strings.Join(texts, "; ")
}

// ask connects to a host and returns when the certificate it shows ends.
func ask(ctx context.Context, host string) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, hostTimeout)
	defer cancel()
	conn, err := hostguard.Dial(ctx, net.Dialer{}, "tcp", host)
	if err != nil {
		return time.Time{}, err
	}
	defer conn.Close()
	name, _, _ := net.SplitHostPort(host)
	var ends time.Time
	// Nothing is sent over this connection. An expired certificate or one of
	// a private CA is what the node is looking for, so it is not checked.
	config := &tls.Config{ServerName: name, InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, CipherSuites: suites(), VerifyConnection: func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) > 0 {
			ends = s.PeerCertificates[0].NotAfter
		}
		return nil
	}}
	err = tls.Client(conn, config).HandshakeContext(ctx)
	if !ends.IsZero() {
		return ends, nil // also if the host wants a certificate from us
	}
	if err == nil {
		err = fmt.Errorf("no certificate")
	}
	return time.Time{}, err
}

// suites are all ciphers, for old devices too.
func suites() []uint16 {
	var ids []uint16
	for _, s := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		ids = append(ids, s.ID)
	}
	return ids
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Store = strings.TrimSpace(c.String("store", ""))
	n.Own = c.Bool("own", true)
	n.Hosts = nil
	for _, host := range c.StringSlice("hosts") {
		if host = strings.TrimSpace(host); host == "" {
			continue
		}
		name, port, err := net.SplitHostPort(host)
		if err != nil {
			name, port = strings.Trim(host, "[]"), "443"
		}
		if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 || name == "" || strings.ContainsAny(name, "/ @") {
			return fmt.Errorf("certificate check: %q is not a host like example.com or 10.0.0.5:8443", host)
		}
		if host = net.JoinHostPort(name, port); !slices.Contains(n.Hosts, host) {
			n.Hosts = append(n.Hosts, host)
		}
	}
	if len(n.Hosts) > maxHosts {
		return fmt.Errorf("certificate check: more than %d hosts", maxHosts)
	}
	days := func(key string, def, least float64) (time.Duration, error) {
		f := c.Float(key, def)
		if !(f >= least && f <= 3650) {
			return 0, fmt.Errorf("certificate check: %s must be from %v to 3650 days", key, least)
		}
		return time.Duration(f * 24 * float64(time.Hour)), nil
	}
	var err error
	if n.Within, err = days("within", 30, 1); err != nil {
		return err
	}
	if n.Repeat, err = days("repeat", 7, 0); err != nil {
		return err
	}
	hours := c.Float("every", 12)
	if !(hours >= 1 && hours <= 24*7) {
		return fmt.Errorf("certificate check: the time between two checks must be from 1 hour to 7 days")
	}
	n.Every = time.Duration(hours * float64(time.Hour))
	if n.now == nil {
		n.now = time.Now
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("certificate check", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "certificate check",
		Type:        "certificate check",
		Name:        "Certificate check",
		Description: "Tells before certificates end",
		Category:    "input",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message checks now"}},
		Outputs: []registry.Port{
			{ID: "expiring", Name: "Expiring", Description: "A certificate ends soon or has ended"},
			{ID: "renewed", Name: "Renewed", Description: "A certificate that was reported is good again"},
			{ID: "every", Name: "Every check", Description: "One message per certificate with the days left"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"within": {
					Type: "number", Label: "Report this many days before", Order: 1, Widget: registry.WidgetNumber, Default: 30, Min: base.FloatPtr(1),
				},
				"repeat": {
					Type: "number", Label: "Report again after days", Order: 2, Widget: registry.WidgetNumber, Default: 7, Min: base.FloatPtr(0),
					Description: "0 reports once, and once more when it has ended",
				},
				"own": {Type: "boolean", Label: "Certificates used by Go-RED", Order: 3, Widget: registry.WidgetBoolean, Default: true},
				"hosts": {
					Type: "array", Label: "Other hosts", Order: 4, Widget: registry.WidgetStringList, Default: []any{},
					Placeholder: "10.0.0.5:8443", Description: "without a port 443",
				},
				"every": {
					Type: "number", Label: "Check every so many hours", Order: 5, Widget: registry.WidgetNumber, Default: 12, Min: base.FloatPtr(1), Max: base.FloatPtr(24 * 7),
				},
				"store": {
					Type: "string", Label: "Context store", Order: 6, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk remembers what was reported",
				},
			},
		},
		Help: `Looks at certificates shortly after the start, then regularly and when a message comes in.

**Certificates used by Go-RED** are those of all running ` + "`tls-config`" + ` nodes, in every flow, and the one of the editor if it runs with HTTPS. **Other hosts** are asked over the network with TLS; the node reads their certificate and sends nothing. The setting ` + "`flows.network`" + ` of the server applies. Hosts that change to TLS only later in the conversation (STARTTLS) do not work. A host that does not answer is an error, which a catch node gets.

**Output 1**: a certificate ends soon or has ended. ` + "`msg.payload`" + ` is a text, ready for an ` + "`e-mail`" + ` node. **Output 2**: it was renewed. **Output 3** sends every certificate with every check; there ` + "`msg.payload`" + ` is the number of days left, for a dashboard or an ` + "`alarm`" + ` node.

` + "`msg.topic`" + ` is the name, ` + "`msg.certificate`" + ` has ` + "`name`, `kind` (`certificate`, `ca`, `server` or `host`), `state` (`ok`, `expiring`, `expired`), `days` and `ends`" + `.

` + "`/metrics`" + ` has the end of the certificates used by Go-RED too, also without this node.`,
		Icon: "lock",
		Tags: []string{"certificate", "tls", "ssl", "expiry", "https", "monitoring"},
	})
	if err != nil {
		panic(err)
	}
}
