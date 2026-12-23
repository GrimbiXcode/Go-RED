package httpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// segment is one part of an endpoint's path: a literal, a parameter
// (":name") or, only as the last one, a wildcard ("*").
type segment struct {
	kind segmentKind
	text string // the literal, or the parameter's name
}

type segmentKind byte

// In order of precedence: a literal beats a parameter beats a wildcard.
const (
	wildcard segmentKind = iota
	parameter
	literal
)

type pattern []segment

func parsePattern(path string) (pattern, error) {
	var p pattern
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		switch {
		case part == "":
			continue
		case part == "*":
			if i != len(parts)-1 {
				return nil, fmt.Errorf("path %q: * is only possible at the end", path)
			}
			p = append(p, segment{kind: wildcard})
		case strings.HasPrefix(part, ":"):
			if len(part) == 1 {
				return nil, fmt.Errorf("path %q: a parameter needs a name after the colon", path)
			}
			p = append(p, segment{kind: parameter, text: part[1:]})
		default:
			p = append(p, segment{kind: literal, text: part})
		}
	}
	return p, nil
}

// match returns the parameters of a request path; the part a wildcard
// stands for is the parameter "0", as in Node-RED.
func (p pattern) match(parts []string) (map[string]string, bool) {
	params := map[string]string{}
	for i, seg := range p {
		if seg.kind == wildcard {
			params["0"] = strings.Join(parts[min(i, len(parts)):], "/")
			return params, true
		}
		if i >= len(parts) {
			return nil, false
		}
		switch {
		case seg.kind == literal && seg.text != parts[i], parts[i] == "":
			return nil, false
		case seg.kind == parameter:
			params[seg.text] = parts[i]
		}
	}
	return params, len(p) == len(parts)
}

// covers reports whether p, a path of the policy, matches everything other
// matches. Parameters of p stand for exactly one segment.
func (p pattern) covers(other pattern) bool {
	for i, seg := range p {
		if seg.kind == wildcard {
			return true
		}
		if i >= len(other) || other[i].kind == wildcard {
			return false
		}
		if seg.kind == literal && other[i] != seg {
			return false
		}
	}
	return len(p) == len(other)
}

// shape is the same for two patterns that match the same requests.
func (p pattern) shape() string {
	var b strings.Builder
	for _, seg := range p {
		switch seg.kind {
		case literal:
			b.WriteString("/2" + url.PathEscape(seg.text))
		case parameter:
			b.WriteString("/1")
		case wildcard:
			b.WriteString("/0")
		}
	}
	return b.String()
}

func (p pattern) hasParameter(name string) bool {
	for _, seg := range p {
		if seg.kind == parameter && seg.text == name {
			return true
		}
	}
	return false
}

// moreSpecific reports whether p goes before other for a request that both
// match.
func (p pattern) moreSpecific(other pattern) bool {
	for i := 0; i < len(p) && i < len(other); i++ {
		if p[i].kind != other[i].kind {
			return p[i].kind > other[i].kind
		}
	}
	// The longer one ends with a wildcard that stands for nothing here.
	return len(p) < len(other)
}

// routes finds the endpoint of a request by method and path.
type routes struct {
	mu   sync.RWMutex
	list []*Mounted
}

// add refuses an endpoint whose requests another one already gets: which of
// the two would answer was a matter of deploy order.
func (rt *routes) add(m *Mounted) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, other := range rt.list {
		if other.ep.Method == m.ep.Method && other.path.shape() == m.path.shape() {
			return fmt.Errorf("%s %s is already served by node %s in flow %s", m.ep.Method, m.fullPath, other.ep.NodeID, other.ep.FlowID)
		}
	}
	rt.list = append(rt.list, m)
	return nil
}

func (rt *routes) remove(m *Mounted) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for i, other := range rt.list {
		if other == m {
			rt.list = append(rt.list[:i:i], rt.list[i+1:]...)
			return
		}
	}
}

func (rt *routes) find(method string, parts []string) (*Mounted, map[string]string) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	var best *Mounted
	var params map[string]string
	for _, m := range rt.list {
		if m.ep.Method != method || (best != nil && !m.path.moreSpecific(best.path)) {
			continue
		}
		if p, ok := m.path.match(parts); ok {
			best, params = m, p
		}
	}
	return best, params
}

// pathParts splits the path as the client wrote it, so that an encoded
// slash stays inside its segment.
func pathParts(u *url.URL) ([]string, bool) {
	path := strings.Trim(u.EscapedPath(), "/")
	if path == "" {
		return nil, true
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		plain, err := url.PathUnescape(part)
		if err != nil {
			return nil, false
		}
		parts[i] = plain
	}
	return parts, true
}

// ServeHTTP hands the request to its endpoint.
func (rt *routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil && r.Body != http.NoBody {
		// net/http reads what is left of a body before it answers; Body
		// gives those that are wanted their own time.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(unreadTimeout))
	}
	parts, ok := pathParts(r.URL)
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	m, params := rt.find(r.Method, parts)
	if m == nil && r.Method == http.MethodHead {
		m, params = rt.find(http.MethodGet, parts) // net/http drops the body
	}
	if m == nil && r.Method == http.MethodOptions {
		if asked, _ := rt.find(r.Header.Get("Access-Control-Request-Method"), parts); asked != nil && asked.preflight(w, r) {
			return
		}
	}
	if m == nil {
		http.NotFound(w, r)
		return
	}
	m.serve(w, r, params)
}
