package remotelink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/msgcodec"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// version is the one of the form of the envelope.
const version = 1

const (
	// KeyInfo is the property that tells where a message came from.
	KeyInfo = "remote"
	// KeyCall is the property that leads the answer to the server that called.
	KeyCall = "_remoteCall"
)

// Envelope is a message on the broker.
type Envelope struct {
	Version int    `json:"v"`
	ID      string `json:"id"` // the same if the message is sent again
	From    Server `json:"from"`
	Run     string `json:"run"` // of the process that sent it
	At      int64  `json:"at"`  // when the message came to the sender, Unix time in ms
	// Call is set if the sender waits for an answer, Answer if this is one: the
	// ID of the call.
	Call   *Call           `json:"call,omitempty"`
	Answer string          `json:"answer,omitempty"`
	Msg    json.RawMessage `json:"msg"`
}

// Call is where the answer goes, together with the server that calls.
type Call struct {
	Flow string `json:"flow"`
	Node string `json:"node"`
	// TimeoutMs is how long the caller waits.
	TimeoutMs int64 `json:"timeoutMs"`
}

// New returns the envelope for msg, and the properties that cannot be sent.
func New(ctx context.Context, rt *registry.NodeRuntime, msg registry.Msg) (*Envelope, []string, error) {
	e := &Envelope{Version: version, ID: uuid.NewString(), From: Self(), Run: run, At: time.Now().UnixMilli()}
	if entry, ok := registry.EntryOf(ctx); ok {
		// From a buffer or a queue, which may send the message again.
		e.ID = uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "%s\n%s\n%s\n%d\n%d", e.From.ID, rt.FlowID, rt.NodeID, entry.ID, entry.At.UnixNano())).String()
		e.At = entry.At.UnixMilli()
	}
	var here []string
	for key, value := range msg {
		if staysHere(key, value) {
			here = append(here, key)
		}
	}
	data, left, err := msgcodec.Encode(msg, here...)
	e.Msg = data
	return e, left, err
}

// Renew gives the envelope an ID of its own, also if the message was sent
// before: a call that is repeated wants a new answer.
func (e *Envelope) Renew() { e.ID, e.At = uuid.NewString(), time.Now().UnixMilli() }

// staysHere reports whether a property only means something on the server it
// is on: what nodes note for themselves, connections, and requests with their
// headers.
func staysHere(key string, value any) bool {
	switch key {
	case "_msgid", registry.KeyTrace:
		return false
	case "req", "res", KeyInfo:
		return true
	case "queue":
		m, ok := value.(map[string]any)
		return ok && m["at"] != nil
	}
	return strings.HasPrefix(key, "_")
}

// Restore gives the answer to a call what stayed here of the message that
// called, and what could not be sent.
func Restore(answer, called registry.Msg, left []string) {
	delete(answer, registry.KeyTrace) // the trace goes on behind the call
	for key, value := range called {
		if key != KeyInfo && staysHere(key, value) || key == registry.KeyTrace {
			answer[key] = value
		}
	}
	for _, key := range left {
		if _, ok := answer[key]; !ok {
			answer[key] = called[key]
		}
	}
}

// Open reads an envelope. msg has KeyInfo, and nothing that only means
// something where it came from.
func Open(payload []byte, link string) (*Envelope, registry.Msg, error) {
	var e Envelope
	if err := json.Unmarshal(payload, &e); err != nil || e.Version == 0 {
		return nil, nil, errors.New("this is not a message of a remote link")
	}
	if e.Version != version {
		return nil, nil, fmt.Errorf("the message is from a newer version of Go-RED (form %d)", e.Version)
	}
	if e.ID == "" || e.From.ID == "" {
		return nil, nil, errors.New("the message does not say where it is from")
	}
	msg, err := msgcodec.Decode(e.Msg)
	if err != nil {
		return nil, nil, fmt.Errorf("the message is damaged: %w", err)
	}
	for key, value := range msg {
		if staysHere(key, value) {
			delete(msg, key)
		}
	}
	msg[KeyInfo] = map[string]any{"id": e.From.ID, "name": e.From.Name, "link": link, "at": float64(e.At)}
	return &e, msg, nil
}

// Own reports whether self, this server, sent the message. twin says that
// another server must have the same ID.
func (e *Envelope) Own(self Server) (own, twin bool) {
	if e.From.ID != self.ID {
		return false, false
	}
	// What this server sent before a restart can still come back from the
	// broker.
	twin = e.Run != run && e.At > started.UnixMilli()
	return !twin, twin
}

// Late says that the caller does not wait for an answer any more, nil if it
// does. Its clock counts, so a second is let pass.
func (e *Envelope) Late() error {
	if e.Call == nil || e.Call.TimeoutMs <= 0 {
		return nil
	}
	age, limit := time.Since(time.UnixMilli(e.At)), time.Duration(e.Call.TimeoutMs)*time.Millisecond
	if age <= limit+time.Second {
		return nil
	}
	return fmt.Errorf("the call from %s is %s old, but it only waits %s for the answer; if it was not under way for that long, the clocks of the servers differ", e.From, age.Round(time.Second), limit)
}

// Note keeps in msg where the answer goes. It is plain data, so that a queue
// can store it.
func (e *Envelope) Note(msg registry.Msg) {
	if e.Call != nil {
		msg[KeyCall] = map[string]any{"server": e.From.ID, "flow": e.Call.Flow, "node": e.Call.Node, "id": e.ID}
	}
}

// Noted reads what Note kept: the topic of the answer and the call it is for.
func Noted(t Topics, msg registry.Msg) (topic, id string, ok bool) {
	m, _ := msg[KeyCall].(map[string]any)
	server, _ := m["server"].(string)
	flow, _ := m["flow"].(string)
	node, _ := m["node"].(string)
	id, _ = m["id"].(string)
	if server == "" || node == "" || id == "" {
		return "", "", false
	}
	return t.Answer(server, flow, node), id, true
}
