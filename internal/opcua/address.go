// Package opcua is a client for OPC UA servers on top of gopcua: it finds the
// endpoint to use, checks whom it talks to, keeps the connection and its
// subscriptions, and turns values into those of messages and back.
package opcua

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gopcua/opcua/ua"
)

// Address is a node ID as people write it: "ns=2;s=Line1.Speed", "i=2258", or
// with the URI of the namespace, "nsu=http://example.com/line;s=Speed". The
// number of a namespace may be another one after the server has restarted, its
// URI is not.
type Address struct {
	uri string // of nsu=, "" without one
	id  string // the rest, for ua.ParseNodeID
}

// The identifier needs its type: "Speed" alone would be a valid ID in
// namespace 0 for the library, and a typing error for everybody else.
var idPattern = regexp.MustCompile(`(?s)^(ns=(\d{1,5});)?[isgb]=.`)

// ParseAddress reads a node ID.
func ParseAddress(text string) (Address, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Address{}, fmt.Errorf("a node ID is missing")
	}
	a := Address{id: text}
	if rest, ok := strings.CutPrefix(text, "nsu="); ok {
		uri, id, ok := strings.Cut(rest, ";")
		if uri, err := url.PathUnescape(uri); err == nil && ok && uri != "" && !strings.HasPrefix(id, "ns=") {
			a = Address{uri: uri, id: id}
		} else {
			return Address{}, invalidAddress(text)
		}
	}
	match := idPattern.FindStringSubmatch(a.id)
	if match == nil {
		return Address{}, invalidAddress(text)
	}
	if n, err := strconv.Atoi(match[2]); err == nil && n > 1<<16-1 {
		return Address{}, invalidAddress(text)
	}
	if _, err := ua.ParseNodeID(a.id); err != nil {
		return Address{}, invalidAddress(text)
	}
	return a, nil
}

func invalidAddress(text string) error {
	return fmt.Errorf(`%.200q is no node ID, which looks like "ns=2;s=Line1.Speed" or "ns=3;i=1001"`, text)
}

// IsZero reports whether a names nothing.
func (a Address) IsZero() bool { return a.id == "" }

var uriEscape = strings.NewReplacer("%", "%25", ";", "%3B")

func (a Address) String() string {
	if a.uri == "" {
		return a.id
	}
	return "nsu=" + uriEscape.Replace(a.uri) + ";" + a.id
}

// resolve returns the ID for a server with these namespaces.
func (a Address) resolve(namespaces []string) (*ua.NodeID, error) {
	if a.uri == "" {
		return ua.ParseNodeID(a.id)
	}
	index := slices.Index(namespaces, a.uri)
	if index < 0 {
		return nil, fmt.Errorf("the server has no namespace %q", a.uri)
	}
	return ua.ParseNodeID("ns=" + strconv.Itoa(index) + ";" + a.id)
}

// addressOf is the way back: with the URI, unless the ID belongs to OPC UA
// itself or the namespace is not known.
func addressOf(id *ua.NodeID, namespaces []string) Address {
	text, ns := id.String(), int(id.Namespace())
	if ns == 0 || ns >= len(namespaces) || namespaces[ns] == "" {
		return Address{id: text}
	}
	return Address{uri: namespaces[ns], id: strings.TrimPrefix(text, "ns="+strconv.Itoa(ns)+";")}
}

// local is the ID that a reference points to. It is nil for a node of another
// server.
func local(id *ua.ExpandedNodeID, namespaces []string) *ua.NodeID {
	if id == nil || id.NodeID == nil || id.ServerIndex != 0 {
		return nil
	}
	node := ua.NewNodeIDFromExpandedNodeID(id)
	if id.NamespaceURI == "" {
		return node
	}
	index := slices.Index(namespaces, id.NamespaceURI)
	if index < 0 {
		return nil
	}
	resolved, err := Address{uri: id.NamespaceURI, id: strings.TrimPrefix(node.String(), "ns="+strconv.Itoa(int(node.Namespace()))+";")}.resolve(namespaces)
	if err != nil {
		return nil
	}
	return resolved
}
