package httpresponse

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// streams are the requests this node answers piece by piece.
type streams struct {
	mu   sync.Mutex
	open map[*httpin.ResponseHandle]int // pieces so far
}

// count adds a piece to the stream of h, and says how many there are and
// whether it is the first. changed is called when the stream is over.
func (s *streams) count(h *httpin.ResponseHandle, changed func()) (pieces int, first bool) {
	s.mu.Lock()
	if s.open == nil {
		s.open = map[*httpin.ResponseHandle]int{}
	}
	_, known := s.open[h]
	s.open[h]++
	pieces = s.open[h]
	s.mu.Unlock()
	if !known {
		h.OnDone(func() {
			s.mu.Lock()
			delete(s.open, h)
			s.mu.Unlock()
			if changed != nil {
				changed()
			}
		})
	}
	return pieces, !known
}

func (s *streams) all() []*httpin.ResponseHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*httpin.ResponseHandle, 0, len(s.open))
	for h := range s.open {
		out = append(out, h)
	}
	return out
}

// sendPiece answers with msg.payload and keeps the answer open for more. It
// ends with msg.complete or the last of msg.parts.
func (n *Node) sendPiece(ctx context.Context, handle *httpin.ResponseHandle, msg registry.Msg, out registry.Output) error {
	select {
	case <-handle.Done():
		return nil // the client is gone, and with it whom msg is for
	default:
	}
	body, contentType, err := encodeBody(msg["payload"])
	if err != nil {
		return err
	}
	if contentType == "application/json" {
		body, contentType = append(body, '\n'), "application/x-ndjson"
	}
	reply := httpin.Reply{Status: http.StatusOK}
	if !handle.Started() {
		if reply, err = n.head(ctx, handle, msg); err != nil {
			return err
		}
		if contentType != "" && reply.Header.Get("Content-Type") == "" {
			reply.Header.Set("Content-Type", contentType)
		}
	}
	pieces, _ := n.events.count(handle, nil)
	reply.Body, reply.More = body, !complete(msg)
	if parts, ok := msg["parts"].(map[string]any); ok {
		if total, ok := base.ToInt(parts["count"]); ok && total > 0 && pieces >= total {
			reply.More = false
		}
	}
	written, ok := handle.Put(reply)
	registry.AllowNext(ctx) // Put has kept the order
	if !ok {
		return nil
	}
	await(ctx, written)
	out.Send(0, msg)
	return nil
}

func complete(msg registry.Msg) bool {
	v, ok := msg["complete"]
	return ok && v != nil && v != false
}

// sendEvent opens an event stream for a request, or sends an event to the
// one client of a stream that is open.
func (n *Node) sendEvent(ctx context.Context, handle *httpin.ResponseHandle, msg registry.Msg, out registry.Output) error {
	first := !handle.Started()
	reply := httpin.Reply{Events: true, More: true}
	var err error
	if first {
		if reply, err = n.head(ctx, handle, msg); err != nil {
			return err
		}
		reply.Events, reply.More = true, true
		reply.Header.Set("Content-Type", "text/event-stream")
		reply.Header.Set("Cache-Control", "no-cache")
		reply.Header.Set("X-Accel-Buffering", "no") // nginx would collect them
	} else {
		reply.More = !complete(msg)
	}
	if !first || n.SendFirst {
		if reply.Body, err = encodeEvent(msg); err != nil {
			return err
		}
	}
	if _, ok := handle.Put(reply); !ok {
		return nil
	}
	if first {
		rt, _ := registry.RuntimeFromContext(ctx)
		n.events.count(handle, func() { n.show(rt) })
		n.show(rt)
	}
	out.Send(0, msg)
	return nil
}

// broadcast sends an event to every client that is connected.
func (n *Node) broadcast(_ context.Context, msg registry.Msg, out registry.Output) error {
	event, err := encodeEvent(msg)
	if err != nil {
		return err
	}
	for _, handle := range n.events.all() {
		handle.Put(httpin.Reply{Events: true, More: true, Body: event})
	}
	out.Send(0, msg)
	return nil
}

func (n *Node) show(rt *registry.NodeRuntime) {
	if rt == nil {
		return
	}
	count := len(n.events.all())
	status := registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("%d connected", count)}
	if count == 0 {
		status.Fill, status.Shape = "grey", "ring"
	}
	rt.Status(status)
}

// encodeEvent writes msg as a server-sent event: msg.payload is the data,
// msg.event its name and msg.eventId its ID.
func encodeEvent(msg registry.Msg) ([]byte, error) {
	data, _, err := encodeBody(msg["payload"])
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	for _, field := range []struct{ name, property string }{{"event", "event"}, {"id", "eventId"}} {
		value := base.ToString(msg[field.property])
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("msg.%s must be one line", field.property)
		}
		if value != "" {
			fmt.Fprintf(&out, "%s: %s\n", field.name, value)
		}
	}
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	for line := range bytes.SplitSeq(bytes.ReplaceAll(data, []byte("\r"), []byte("\n")), []byte("\n")) {
		fmt.Fprintf(&out, "data: %s\n", bytes.ToValidUTF8(line, []byte("\uFFFD")))
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
