package registry

import (
	"context"
	"errors"
	"fmt"
)

// What ExploreQuery.Kind asks for.
const (
	// ExplorePeer asks who the other side is and how it can be reached.
	ExplorePeer = "peer"
	// ExploreItems asks for what is directly below ExploreQuery.Parent.
	ExploreItems = "items"
)

// Explorer is a config node that can look around at the other side while
// somebody configures nodes: what a machine offers, so that nobody has to
// copy it from a manual. The engine calls it on an instance of its own that
// runs in no flow and has been opened (Opener), several times one after the
// other or at once, and closes that instance some time after the last call.
type Explorer interface {
	Explore(ctx context.Context, query ExploreQuery) (*ExploreResult, error)
}

// ExploreQuery is a question to an Explorer.
type ExploreQuery struct {
	Kind string `json:"kind"`
	// Parent is the ID of an item, "" for the top.
	Parent string `json:"parent,omitempty"`
}

// ExploreResult is the answer: Items, or the other fields for ExplorePeer.
type ExploreResult struct {
	Items []ExploreItem `json:"items,omitempty"`
	// More reports that there are more items than these.
	More bool `json:"more,omitempty"`

	// Offers are the ways to connect, in words.
	Offers []string `json:"offers,omitempty"`
	// Peer is the certificate of the other side, Own the one that it has to
	// accept.
	Peer *PeerCertificate `json:"peer,omitempty"`
	Own  *PeerCertificate `json:"own,omitempty"`
}

// ExploreItem is something that a setting can name.
type ExploreItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind says which settings can name it (ExploreHint.Kind).
	Kind string `json:"kind"`
	// Type is the type of its value, for people.
	Type     string `json:"type,omitempty"`
	Writable bool   `json:"writable,omitempty"`
}

// PeerCertificate is what people compare before they accept a certificate.
type PeerCertificate struct {
	Subject string `json:"subject"`
	Issuer  string `json:"issuer"`
	// NotBefore and NotAfter are RFC 3339.
	NotBefore string `json:"notBefore"`
	NotAfter  string `json:"notAfter"`
	SHA256    string `json:"sha256"`
	SHA1      string `json:"sha1"`
	// PEM is the certificate itself, for the own one.
	PEM string `json:"pem,omitempty"`
}

// ExploreHint lets a property be filled in with what an Explorer finds: a
// text with an ID, a WidgetStringList with IDs, or a WidgetList whose items
// have a "name" and the property ID.
type ExploreHint struct {
	// Kind is the ExploreItem.Kind to choose from, or ExplorePeer to add the
	// SHA-256 of the certificate of the other side.
	Kind string `json:"kind"`
	// Via is the property that names the Explorer, "" for the node itself.
	Via string `json:"via,omitempty"`
	// ID is the property of a list's items that gets the ID.
	ID string `json:"id,omitempty"`
}

func (h ExploreHint) check(p Property, parent Schema) error {
	if h.Kind == "" {
		return errors.New("a kind is missing")
	}
	if _, ok := parent.Properties[h.Via]; h.Via != "" && !ok {
		return fmt.Errorf("unknown property %q", h.Via)
	}
	if p.Widget != WidgetList {
		return nil
	}
	if p.Items == nil {
		return errors.New("the list has no items")
	}
	for _, name := range []string{"name", h.ID} {
		if _, ok := p.Items.Properties[name]; !ok {
			return fmt.Errorf("items have no property %q", name)
		}
	}
	return nil
}
