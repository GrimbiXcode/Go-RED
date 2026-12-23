package base

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// NetworkHelp is the paragraph about targets in the help of nodes that
// connect to others.
const NetworkHelp = "The server can limit which addresses flows connect to (settings `flows.network` and `flows.denyNetwork`)."

// NotReleased is the status of a node whose target the server does not
// release to flows.
var NotReleased = registry.Status{Fill: "red", Shape: "ring", Text: "address not released on the server"}

// WarnTarget shows NotReleased on the node if flows can never connect to
// address, a host:port, so nobody has to wait for the first message to find
// out. Call it from Start. It reports whether it did.
func WarnTarget(ctx context.Context, address string) bool {
	if !errors.Is(hostguard.CheckTarget(address), hostguard.ErrTargetNotReleased) {
		return false
	}
	if rt, ok := Runtime(ctx); ok {
		rt.Status(NotReleased)
	}
	return true
}

// Address is the host:port of a node's host and port.
func Address(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// URLAddress is the host:port a URL points to, "" if it has no host.
func URLAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" || u.Scheme == "wss" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}
