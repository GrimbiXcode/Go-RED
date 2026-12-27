package hostguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// ErrTargetNotReleased is returned for an address flows may not connect to.
var ErrTargetNotReleased = errors.New("this server does not let flows connect to this address (settings flows.network and flows.denyNetwork)")

// metadata are the addresses where cloud providers hand credentials of the
// computer to whoever asks from it.
var metadata = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"),
	netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd00:ec2::23"),
}

var (
	ownPortsMu sync.RWMutex
	ownPorts   = map[uint16]bool{}
)

// ProtectPort keeps flows away from a TCP port of the server itself, unless
// the policy names it: a request of a flow comes from this computer, which
// may be let in where others are not. The server calls it at startup.
func ProtectPort(port int) {
	ownPortsMu.Lock()
	defer ownPortsMu.Unlock()
	ownPorts[uint16(port)] = true
}

// target is one entry of Policy.Network or Policy.DenyNetwork.
type target struct {
	all    bool
	prefix netip.Prefix // valid for an address or a range
	name   string       // else a name, or ".example.com" for all below it
	// The ports, both 0 for every port.
	from, to uint16
}

// parseTarget reads "*", an address, a CIDR range, a name or "*.name", each
// with an optional ":port" or ":from-to". IPv6 needs brackets with a port.
func parseTarget(entry string) (target, error) {
	var t target
	host, ports := entry, ""
	if rest, ok := strings.CutPrefix(entry, "["); ok {
		inside, after, ok := strings.Cut(rest, "]")
		if !ok || after != "" && !strings.HasPrefix(after, ":") || after == ":" {
			return t, fmt.Errorf("%q is not an address, range or name", entry)
		}
		host, ports = inside, strings.TrimPrefix(after, ":")
	} else if strings.Count(entry, ":") == 1 {
		host, ports, _ = strings.Cut(entry, ":")
		if ports == "" {
			return t, fmt.Errorf("%q has no port after the colon", entry)
		}
	}
	if ports != "" {
		from, to, isRange := strings.Cut(ports, "-")
		if !isRange {
			to = from
		}
		a, errA := strconv.ParseUint(from, 10, 16)
		b, errB := strconv.ParseUint(to, 10, 16)
		if errA != nil || errB != nil || a == 0 || b < a {
			return t, fmt.Errorf("%q has no valid port or range of ports", entry)
		}
		t.from, t.to = uint16(a), uint16(b)
	}
	if host == Everything {
		t.all = true
		return t, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		addr = plainAddr(addr)
		t.prefix = netip.PrefixFrom(addr, addr.BitLen())
		return t, nil
	}
	if strings.ContainsAny(host, ":/") {
		prefix, err := netip.ParsePrefix(host)
		if err != nil || prefix.Addr().Is4In6() {
			return t, fmt.Errorf("%q is not an address, range or name", entry)
		}
		t.prefix = prefix.Masked()
		return t, nil
	}
	name := plainName(host)
	rest, below := strings.CutPrefix(name, "*.")
	if rest == "" || strings.ContainsAny(rest, "*[]% \t") || strings.Trim(rest, "0123456789.") == "" {
		return t, fmt.Errorf("%q is not an address, range or name", entry)
	}
	if t.name = rest; below {
		t.name = "." + rest
	}
	return t, nil
}

func parseTargets(kind string, entries []string) ([]target, error) {
	list := make([]target, 0, len(entries))
	for _, entry := range entries {
		t, err := parseTarget(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", kind, err)
		}
		list = append(list, t)
	}
	return list, nil
}

func (t target) hasPort(port uint16) bool { return t.to == 0 || t.from <= port && port <= t.to }

func (t target) hasName(name string) bool {
	if strings.HasPrefix(t.name, ".") {
		return strings.HasSuffix(name, t.name)
	}
	return t.name != "" && t.name == name
}

func (t target) hasAddr(addr netip.Addr) bool { return t.prefix.IsValid() && t.prefix.Contains(addr) }

func plainName(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// plainAddr is the address a connection to addr really goes to: IPv4 inside
// IPv6 is IPv4, and the unspecified address is this computer.
func plainAddr(addr netip.Addr) netip.Addr {
	addr = addr.Unmap().WithZone("")
	switch addr {
	case netip.IPv4Unspecified():
		return netip.AddrFrom4([4]byte{127, 0, 0, 1})
	case netip.IPv6Unspecified():
		return netip.IPv6Loopback()
	}
	return addr
}

// checkAddr decides about a resolved address. name is the name it was found
// by, empty if the flow gave the address itself.
func (p *Policy) checkAddr(name string, addr netip.Addr, port uint16) error {
	addr = plainAddr(addr)
	if slices.ContainsFunc(p.deny, func(t target) bool {
		return t.hasPort(port) && (t.all || t.hasAddr(addr) || name != "" && t.hasName(name))
	}) {
		return ErrTargetNotReleased
	}
	isMetadata, isOwn := slices.Contains(metadata, addr), isOwnPort(addr, port)
	if slices.ContainsFunc(p.allow, func(t target) bool {
		switch {
		case !t.hasPort(port):
			return false
		case isMetadata:
			// Not by a name either: who runs a name server decides where it leads.
			return t.hasAddr(addr) && t.prefix.IsSingleIP()
		case isOwn:
			return t.to != 0 && (t.hasAddr(addr) || name != "" && t.hasName(name))
		}
		return t.all || t.hasAddr(addr) || name != "" && t.hasName(name)
	}) {
		return nil
	}
	return ErrTargetNotReleased
}

// checkName decides about a name before it is resolved. sure reports whether
// the answer holds for whatever address it has.
func (p *Policy) checkName(name string, port uint16) (sure bool, err error) {
	byAddr := false
	if slices.ContainsFunc(p.deny, func(t target) bool { return t.hasPort(port) && (t.all || t.hasName(name)) }) {
		return true, ErrTargetNotReleased
	}
	for _, t := range p.allow {
		if !t.hasPort(port) {
			continue
		}
		if t.all || t.hasName(name) {
			return true, nil
		}
		byAddr = byAddr || t.prefix.IsValid()
	}
	return !byAddr, ErrTargetNotReleased
}

// isOwnPort reports whether addr and port are the server itself.
func isOwnPort(addr netip.Addr, port uint16) bool {
	ownPortsMu.RLock()
	own := ownPorts[port]
	ownPortsMu.RUnlock()
	if !own {
		return false
	}
	if addr.IsLoopback() {
		return true
	}
	found, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(found, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		if !ok {
			return false
		}
		mine, ok := netip.AddrFromSlice(n.IP)
		return ok && mine.Unmap() == addr
	})
}

func splitTarget(address string) (name string, addr netip.Addr, port uint16, err error) {
	host, p, err := net.SplitHostPort(address)
	if err != nil {
		return "", addr, 0, err
	}
	n, err := net.LookupPort("tcp", p)
	if err != nil {
		return "", addr, 0, err
	}
	if host == "" { // dials this computer
		host = "127.0.0.1"
	}
	if addr, err = netip.ParseAddr(host); err != nil {
		return plainName(host), addr, uint16(n), nil
	}
	return "", addr, uint16(n), nil
}

// CheckTarget returns ErrTargetNotReleased for a host:port that flows can
// never connect to. That is decided without asking a name server, so a name
// may still turn out to have a forbidden address when Dial connects.
func CheckTarget(address string) error {
	name, addr, port, err := splitTarget(address)
	if err != nil {
		return err
	}
	p := active.Load()
	if name == "" {
		return p.checkAddr("", addr, port)
	}
	if sure, err := p.checkName(name, port); sure {
		return err
	}
	return nil
}

// checkProxied is CheckTarget for a target another computer connects to. It
// is that one which resolves a name, so only a rule for the name, or for
// everything, releases it.
func checkProxied(address string) error {
	name, addr, port, err := splitTarget(address)
	if err != nil {
		return err
	}
	if p := active.Load(); name == "" {
		return p.checkAddr("", addr, port)
	} else {
		_, err = p.checkName(name, port)
		return err
	}
}

// Dial is dialer.DialContext for flows, for the networks tcp and udp. Every
// address a name resolves to is checked when it is about to be used, so the
// answer of a name server cannot get past the policy.
func Dial(ctx context.Context, dialer net.Dialer, network, address string) (net.Conn, error) {
	if !strings.HasPrefix(network, "tcp") && !strings.HasPrefix(network, "udp") {
		return nil, fmt.Errorf("%w: %s", ErrTargetNotReleased, network)
	}
	if err := guard(&dialer, address); err != nil {
		return nil, err
	}
	return dialer.DialContext(ctx, network, address)
}

// Resolve returns an IPv4 address of a host:port that flows may send to, for
// protocols whose packets do not go through Dial.
func Resolve(ctx context.Context, address string) (netip.AddrPort, error) {
	if err := CheckTarget(address); err != nil {
		return netip.AddrPort{}, fmt.Errorf("%s: %w", address, err)
	}
	name, addr, port, err := splitTarget(address)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if name == "" {
		if addr = addr.Unmap(); !addr.Is4() {
			return netip.AddrPort{}, fmt.Errorf("%s is not an IPv4 address", address)
		}
		return netip.AddrPortFrom(addr, port), nil
	}
	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
	if err != nil {
		return netip.AddrPort{}, err
	}
	for _, a := range found {
		if err = active.Load().checkAddr(name, a, port); err == nil {
			return netip.AddrPortFrom(a.Unmap(), port), nil
		}
	}
	return netip.AddrPort{}, fmt.Errorf("%s: %w", address, err)
}

// Dialer returns a dialer that flows may use for this address, for libraries
// that want one instead of a function. It checks like Dial, always against
// the name in address: use it for no other.
func Dialer(address string) (*net.Dialer, error) {
	dialer := &net.Dialer{}
	return dialer, guard(dialer, address)
}

func guard(dialer *net.Dialer, address string) error {
	if err := CheckTarget(address); err != nil {
		return fmt.Errorf("dial %s: %w", address, err)
	}
	name, _, _, err := splitTarget(address)
	if err != nil {
		return err
	}
	dialer.Control = nil
	dialer.ControlContext = func(_ context.Context, network, resolved string, _ syscall.RawConn) error {
		if !strings.HasPrefix(network, "tcp") && !strings.HasPrefix(network, "udp") {
			return fmt.Errorf("%w: %s", ErrTargetNotReleased, network)
		}
		to, err := netip.ParseAddrPort(resolved)
		if err != nil {
			return err
		}
		return active.Load().checkAddr(name, to.Addr(), to.Port())
	}
	return nil
}

// Proxy makes a function for http.Transport.Proxy fit for flows: what goes
// through a proxy is checked as well.
func Proxy(choose func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(r *http.Request) (*url.URL, error) {
		proxy, err := choose(r)
		if err != nil || proxy == nil {
			return proxy, err
		}
		port := r.URL.Port()
		if port == "" {
			port = "80"
			if r.URL.Scheme == "https" || r.URL.Scheme == "wss" {
				port = "443"
			}
		}
		if err := checkProxied(net.JoinHostPort(r.URL.Hostname(), port)); err != nil {
			return nil, err
		}
		return proxy, nil
	}
}

// Transport returns http.DefaultTransport for flows, the proxy of the
// environment included. Redirects are checked like the first request.
var Transport = sync.OnceValue(func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = Proxy(http.ProxyFromEnvironment)
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return Dial(ctx, net.Dialer{}, network, address)
	}
	return t
})
