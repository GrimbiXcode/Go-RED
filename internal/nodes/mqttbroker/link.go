package mqttbroker

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Properties go with a message in MQTT 5.
type Properties struct {
	ContentType     string
	ResponseTopic   string
	CorrelationData []byte
	Expiry          *uint32 // seconds the message is worth something
	User            []UserProperty
}

// UserProperty is a pair of texts; a name can occur more than once.
type UserProperty struct{ Name, Value string }

// UserObject is the form user properties have in a message: a name that
// occurs more than once has a list.
func UserObject(list []UserProperty) map[string]any {
	out := map[string]any{}
	for _, p := range list {
		switch before := out[p.Name].(type) {
		case nil:
			out[p.Name] = p.Value
		case []any:
			out[p.Name] = append(before, p.Value)
		default:
			out[p.Name] = []any{before, p.Value}
		}
	}
	return out
}

// UserProperties is the reverse of UserObject, by name.
func UserProperties(object map[string]any) []UserProperty {
	var list []UserProperty
	for _, name := range slices.Sorted(maps.Keys(object)) {
		values, ok := object[name].([]any)
		if !ok {
			values = []any{object[name]}
		}
		for _, v := range values {
			list = append(list, UserProperty{name, fmt.Sprint(v)})
		}
	}
	return list
}

// Publication is a message on its way to the broker or from it.
type Publication struct {
	Topic   string
	Payload []byte
	QoS     byte
	Retain  bool
	// Properties is nil if there are none; MQTT 3.1.1 does not send them.
	Properties *Properties
	// AtOnce makes Publish fail without a connection instead of waiting for it.
	AtOnce bool
}

// Message is a Publication from the broker. Its receiver calls either Ack or
// Return, once; more calls do nothing.
type Message struct {
	Publication
	settle func(taken bool) (kept bool)
	once   sync.Once
}

// NewMessage returns a message with what Ack (taken) and Return do.
func NewMessage(p Publication, settle func(taken bool) (kept bool)) *Message {
	return &Message{Publication: p, settle: settle}
}

// Ack confirms the message to the broker: it is taken.
func (m *Message) Ack() { m.end(true) }

// Return gives the message back, because the flow stopped before it was
// taken. It reports whether the flow can get it again: only if the broker
// keeps the session, and not with QoS 0. Otherwise it is lost.
func (m *Message) Return() (kept bool) { return m.end(false) }

func (m *Message) end(taken bool) (kept bool) {
	m.once.Do(func() {
		if m.settle != nil {
			kept = m.settle(taken)
		}
	})
	return kept
}

// arrival is a message as a link hands it over.
type arrival struct {
	Publication
	// ack confirms it, on the connection it came by.
	ack func()
}

// token is the result of a request to the broker, once Done is closed.
type token interface {
	Done() <-chan struct{}
	Error() error
}

// link is the connection to a broker, one for each version of MQTT.
type link interface {
	// connect starts to connect in the background and does so again whenever
	// the connection is lost, until disconnect. What happens goes to the
	// methods up, lost and notConnected of the node.
	connect()
	// disconnect ends it in an orderly way.
	disconnect()
	isOpen() bool
	// These hand a request over before they return, so that requests reach
	// the broker in the order of the calls.
	publish(ctx context.Context, p Publication) token
	subscribe(filter string, qos byte) token
	unsubscribe(filter string) token
}

// result is a token somebody else completes.
type result struct {
	done chan struct{}
	err  error
}

func newResult() *result { return &result{done: make(chan struct{})} }

func failed(err error) token {
	r := newResult()
	r.finish(err)
	return r
}

func (r *result) finish(err error) {
	r.err = err
	close(r.done)
}

func (r *result) Done() <-chan struct{} { return r.done }

func (r *result) Error() error {
	select {
	case <-r.done:
		return r.err
	default:
		return nil
	}
}
