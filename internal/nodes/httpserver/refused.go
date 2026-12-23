package httpserver

import (
	"log/slog"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reason says why a request was refused.
type Reason string

// The reasons, also the values of the metric's label.
const (
	ReasonClosed      Reason = "closed"      // no access profile, and the policy wants one
	ReasonAddress     Reason = "address"     // the client's address is not allowed
	ReasonCredentials Reason = "credentials" // missing or wrong
	ReasonRole        Reason = "role"        // known, but may not call this endpoint
	ReasonRate        Reason = "rate"        // too many requests
	ReasonBody        Reason = "body"        // too large, too slow, or not what the endpoint takes
	ReasonOrigin      Reason = "origin"      // a web page of another site, not allowed by the listener
	ReasonUnavailable Reason = "unavailable" // the login service cannot be reached
)

// maxDetail bounds what a refusal logs; parts of it come from the client.
const maxDetail = 200

// logEvery is how often a refusal of the same kind is logged.
const logEvery = time.Minute

type refusalKey struct {
	flow, node, nodeType string
	reason               Reason
}

type refusalCount struct {
	total    uint64
	unlogged uint64
	loggedAt time.Time
}

var refusals = struct {
	sync.Mutex
	counts map[refusalKey]*refusalCount
}{counts: map[refusalKey]*refusalCount{}}

// refused counts a refusal and logs it, once a minute per endpoint and
// reason so that an attack cannot flood the log.
func (m *Mounted) refused(reason Reason, client netip.Addr, detail string) {
	key := refusalKey{flow: m.ep.FlowID, node: m.ep.NodeID, nodeType: m.ep.NodeType, reason: reason}
	refusals.Lock()
	c := refusals.counts[key]
	if c == nil {
		c = &refusalCount{}
		refusals.counts[key] = c
	}
	c.total++
	c.unlogged++
	now := time.Now()
	count := c.unlogged
	show := now.Sub(c.loggedAt) >= logEvery
	if show {
		c.loggedAt, c.unlogged = now, 0
	}
	refusals.Unlock()
	if show {
		if len(detail) > maxDetail {
			detail = strings.ToValidUTF8(detail[:maxDetail], "") + "..."
		}
		slog.Warn("http endpoint refused a request", "flow", key.flow, "node", key.node, "endpoint", m.ep.Method+" "+m.fullPath,
			"reason", string(reason), "detail", detail, "client", client.String(), "count", count)
	}
}

// Refusals is the number of requests an endpoint refused for one reason
// since the server started.
type Refusals struct {
	FlowID, NodeID, NodeType string
	Reason                   Reason
	Count                    uint64
}

// RefusedRequests returns the counts of every endpoint, in a stable order.
func RefusedRequests() []Refusals {
	refusals.Lock()
	defer refusals.Unlock()
	list := make([]Refusals, 0, len(refusals.counts))
	for k, c := range refusals.counts {
		list = append(list, Refusals{FlowID: k.flow, NodeID: k.node, NodeType: k.nodeType, Reason: k.reason, Count: c.total})
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.FlowID != b.FlowID {
			return a.FlowID < b.FlowID
		}
		if a.NodeID != b.NodeID {
			return a.NodeID < b.NodeID
		}
		return a.Reason < b.Reason
	})
	return list
}
