// Package idempotency provides the node that carries out an HTTP request
// once, however often it comes: a repetition gets the answer of the first.
//
// It stands behind an "http in" node. The first request with a key goes
// through; the node listens on its httpin.ResponseHandle for the answer and
// keeps it, also if the client did not wait for it, since that client is the
// one that asks again.
package idempotency

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	portNew = iota
	portRepeated
)

const (
	stateKey      = "answers"
	defaultHeader = "Idempotency-Key"
	replayHeader  = "Idempotent-Replayed"
	maxLimit      = 100000
	maxKey        = 255
	// maxBody is the largest answer that is kept, maxBytes all together.
	maxBody  = 256 << 10
	maxBytes = 64 << 20
)

// saveEvery is how often changes are kept. A test shortens it.
var saveEvery = 2 * time.Second

// answer is what became of a key. Only those with an answer are kept in the
// context.
type answer struct {
	Key     string      `json:"k"`
	Content string      `json:"c"` // fingerprint of the request
	At      int64       `json:"t"` // ms since the epoch
	Status  int         `json:"s"`
	Header  http.Header `json:"h,omitempty"`
	Body    []byte      `json:"b,omitempty"`
	// Lost says that the answer was too large or not in one piece.
	Lost bool `json:"l,omitempty"`

	open    bool                   // no answer yet
	first   *httpin.ResponseHandle // of the request that is carried out
	waiting []*httpin.ResponseHandle
}

// Node is an idempotency node; the exported fields are its configuration.
type Node struct {
	Header   string
	Required bool
	// Window is how long an answer is kept, Work how long a request without
	// an answer counts as under way.
	Window, Work time.Duration
	Limit        int
	Store        string

	now func() time.Time

	mu      sync.Mutex
	rt      *registry.NodeRuntime
	order   *list.List // of *answer, the oldest first
	keys    map[string]*list.Element
	bytes   int
	changed bool
	stopped bool // nobody saves any more but the last answers
	repeats int
	shown   int
}

// Open implements registry.Opener: it goes on with the answers of before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt = rt
	n.clearLocked()
	var kept []*answer
	base.LoadState(n.store(), stateKey, &kept)
	for _, a := range kept {
		if a != nil && n.keys[a.Key] == nil {
			n.keys[a.Key] = n.order.PushBack(a)
			n.bytes += len(a.Body)
		}
	}
	n.changed = false
	return nil
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

func (n *Node) clearLocked() {
	n.order, n.keys, n.bytes, n.changed = list.New(), map[string]*list.Element{}, 0, true
}

// Start implements registry.Starter: it keeps the answers in the context.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	ticker := time.NewTicker(saveEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			n.mu.Lock()
			n.stopped = true
			n.saveLocked()
			n.mu.Unlock()
			return nil
		case <-ticker.C:
			n.mu.Lock()
			n.expireLocked()
			if n.repeats != n.shown {
				n.shown = n.repeats
				n.rt.Status(registry.Status{Fill: "grey", Shape: "dot", Text: fmt.Sprintf("%d repeated", n.repeats)})
			}
			n.saveLocked()
			n.mu.Unlock()
		}
	}
}

func (n *Node) saveLocked() {
	if !n.changed {
		return
	}
	n.changed = false
	all := []*answer{}
	for e := n.order.Front(); e != nil; e = e.Next() {
		if a := e.Value.(*answer); !a.open {
			all = append(all, a)
		}
	}
	base.KeepState(n.store(), stateKey, all)
}

func (n *Node) forgetLocked(e *list.Element) {
	a := e.Value.(*answer)
	n.order.Remove(e)
	if n.keys[a.Key] == e {
		delete(n.keys, a.Key)
	}
	n.bytes -= len(a.Body)
	n.changed = true
}

// expireLocked forgets what is too old, and the oldest if there is too much.
func (n *Node) expireLocked() {
	now := n.now().UnixMilli()
	for e := n.order.Front(); e != nil; {
		next := e.Next()
		a := e.Value.(*answer)
		window := n.Window
		if a.open {
			window = n.Work
		}
		// A negative age means that the clock was set back.
		if age := now - a.At; age < 0 || age >= window.Milliseconds() || n.order.Len() > n.Limit || n.bytes > maxBytes {
			n.forgetLocked(e)
		}
		e = next
	}
}

// Receive implements registry.InputNode.
func (n *Node) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	handle, _ := msg[httpin.KeyResponseHandle].(*httpin.ResponseHandle)
	if handle == nil {
		if reset, _ := msg["reset"].(bool); reset {
			n.mu.Lock()
			n.clearLocked()
			n.mu.Unlock()
			return nil
		}
		return registry.Permanent(errors.New("idempotency: the message belongs to no HTTP request; the node goes behind an http in node"))
	}
	req, _ := msg["req"].(map[string]any)
	headers, _ := req["headers"].(map[string]any)
	name, _ := headers[strings.ToLower(n.Header)].(string)
	if name = strings.TrimSpace(name); name == "" {
		if n.Required {
			handle.Put(refusal(http.StatusBadRequest, "the header "+n.Header+" is missing"))
			return nil
		}
		n.rt.Send(portNew, msg)
		return nil
	}
	if len(name) > maxKey {
		handle.Put(refusal(http.StatusBadRequest, fmt.Sprintf("the header %s is longer than %d characters", n.Header, maxKey)))
		return nil
	}
	key, content, err := identify(name, msg, req)
	if err != nil {
		return fmt.Errorf("idempotency: %w", err)
	}

	n.mu.Lock()
	n.expireLocked()
	e := n.keys[key]
	if e == nil {
		a := &answer{Key: key, Content: content, At: n.now().UnixMilli(), open: true, first: handle}
		e = n.order.PushBack(a)
		n.keys[key] = e
		n.expireLocked() // the limit
		n.mu.Unlock()
		handle.OnReply(func(r httpin.Reply) { n.answered(e, r) })
		n.rt.Send(portNew, msg)
		return nil
	}
	a := e.Value.(*answer)
	if a.first == handle { // a retry node before sent it again
		n.mu.Unlock()
		n.rt.Send(portNew, msg)
		return nil
	}
	if a.Content != content {
		n.mu.Unlock()
		handle.Put(refusal(http.StatusUnprocessableEntity, "the "+n.Header+" was used for another request"))
		return nil
	}
	n.repeats++
	if a.open {
		a.waiting = append(a.waiting, handle)
		n.mu.Unlock()
	} else {
		reply := a.replay()
		n.mu.Unlock()
		handle.Put(reply)
	}
	n.rt.Send(portRepeated, msg)
	return nil
}

// identify returns what a repetition has in common with the first request,
// and what it must not change. A caller cannot get the answers of another.
func identify(name string, msg registry.Msg, req map[string]any) (key, content string, err error) {
	auth, _ := msg["auth"].(map[string]any)
	address, _ := req["url"].(string)
	path := address
	if u, err := url.Parse(address); err == nil {
		path = u.Path
	}
	if key, err = base.Fingerprint(name, req["method"], path, auth["method"], auth["subject"]); err != nil {
		return "", "", err
	}
	content, err = base.Fingerprint(address, msg["payload"], req["files"])
	return key, content, err
}

// answered keeps the answer to the first request and gives it to those that
// asked again meanwhile.
func (n *Node) answered(e *list.Element, r httpin.Reply) {
	n.mu.Lock()
	a := e.Value.(*answer)
	waiting := a.waiting
	a.open, a.waiting, a.first = false, nil, nil
	a.At, a.Status = n.now().UnixMilli(), r.Status
	if r.File != nil || r.More || r.Events || len(r.Body) > maxBody {
		a.Lost = true
	} else {
		a.Header, a.Body = r.Header.Clone(), r.Body
	}
	reply := a.replay()
	if n.keys[a.Key] == e {
		n.bytes += len(a.Body)
		n.changed = true
		if r.Status >= http.StatusInternalServerError {
			n.forgetLocked(e) // it may work the next time
		} else {
			n.order.MoveToBack(e)
			n.expireLocked()
		}
		if n.stopped {
			n.saveLocked()
		}
	}
	n.mu.Unlock()
	for _, handle := range waiting {
		handle.Put(reply)
	}
}

func (a *answer) replay() httpin.Reply {
	if a.Lost {
		return refusal(http.StatusConflict, "the request was carried out already; its answer is not available any more")
	}
	header := a.Header.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set(replayHeader, "true")
	return httpin.Reply{Status: a.Status, Header: header, Body: a.Body}
}

func refusal(status int, text string) httpin.Reply {
	return httpin.Reply{Status: status, Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}}, Body: []byte(text)}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Header = strings.TrimSpace(c.String("header", defaultHeader))
	if n.Header == "" {
		n.Header = defaultHeader
	}
	n.Required = c.Bool("required", false)
	n.Window = time.Duration(c.Int64("windowMs", 24*3600*1000)) * time.Millisecond
	n.Work = time.Duration(c.Int64("workMs", 60000)) * time.Millisecond
	n.Limit, n.Store = c.Int("limit", 1000), strings.TrimSpace(c.String("store", ""))
	switch {
	case strings.ContainsAny(n.Header, " \t\r\n:"):
		return fmt.Errorf("idempotency: %q is not the name of a header", n.Header)
	case n.Window < time.Second:
		return fmt.Errorf("idempotency: answers must be kept a second at least")
	case n.Work < time.Second:
		return fmt.Errorf("idempotency: the time for the work must be a second at least")
	case n.Limit < 1 || n.Limit > maxLimit:
		return fmt.Errorf("idempotency: between 1 and %d answers are possible", maxLimit)
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("idempotency", func() registry.Node { return &Node{now: time.Now} }, registry.NodeMetadata{
		ID:          "idempotency",
		Type:        "idempotency",
		Name:        "Idempotency",
		Description: "Carries out an HTTP request once, however often it comes",
		Category:    "network",
		Icon:        "copy-check",
		Tags:        []string{"network", "http", "repeat", "once", "duplicate"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Requests of an http in node; msg.reset = true forgets all answers", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "New", Description: "Requests to carry out", Required: true},
			{ID: "repeated", Name: "Repeated", Description: "Repetitions, for information; the node answers them"},
		},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"header": {Type: "string", Default: defaultHeader, Label: "Header with the key", Order: 1, Widget: registry.WidgetText},
			"required": {Type: "boolean", Default: false, Label: "Refuse requests without a key", Order: 2, Widget: registry.WidgetBoolean,
				Description: "Otherwise they pass each time"},
			"windowMs": {Type: "number", Default: 86400000.0, Min: base.FloatPtr(1000), Label: "Keep answers for", Order: 3, Widget: registry.WidgetDuration, Unit: "ms"},
			"workMs": {Type: "number", Default: 60000.0, Min: base.FloatPtr(1000), Label: "Time for the work", Order: 4, Widget: registry.WidgetDuration, Unit: "ms",
				Description: "Without an answer until then, a repetition passes"},
			"limit": {Type: "number", Default: 1000.0, Min: base.FloatPtr(1), Max: base.FloatPtr(maxLimit), Label: "Answers at most", Order: 5, Widget: registry.WidgetNumber,
				Description: "Then the oldest is forgotten"},
			"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Order: 6, Widget: registry.WidgetText,
				Description: "one on disk keeps the answers over a restart"},
		}},
		Help: "**An order that is sent twice is booked once.** If a client gets no answer, it does not know whether its request arrived, and sends it again. With this node between `http in` and the work, the repetition gets the answer of the first request and nothing happens a second time.\n\n" +
			"The client makes up a key for each order, for example a UUID, and sends it in the header `Idempotency-Key`, the same one with each repetition.\n\n" +
			"- A repetition while the first is still under way waits for its answer.\n- The same key with another content is answered with 422.\n- After an answer from 500 on the key is forgotten, so that the client can try again. Answers such as 404 are kept.\n- Repeated answers have the header `Idempotent-Replayed`.\n\n" +
			"A key counts for one method, path and caller (`msg.auth`). Without an access profile all callers are the same: whoever knows the key and the content gets the answer.\n\n" +
			"**Large answers.** Answers over 256 KB, files and streams are not kept. A repetition is then answered with 409: carried out already.\n\n" +
			"**Limits.** Choose a context store on disk so that a restart does not forget the answers. A crash loses those since the store last wrote to disk (every 30 seconds as standard), and what was under way then passes again. Two servers do not know the keys of each other. If a second booking would be serious, let the target check the key, too.",
	})
	if err != nil {
		panic(err)
	}
}
