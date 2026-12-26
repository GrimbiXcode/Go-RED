// Package httpresponse provides the "http response" node implementation -
// answers the in-flight HTTP request an upstream "http in" node
// (internal/nodes/httpin) paired with the message via a *httpin.ResponseHandle
// stored under httpin.KeyResponseHandle: with the payload, a file, a stream
// of pieces or a stream of events.
package httpresponse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// What the node answers with (Node.Send).
const (
	SendPayload = "payload"
	SendFile    = "file"
	SendStream  = "stream"
	SendEvents  = "events"
)

// Node holds an HTTP-response node's configuration.
type Node struct {
	// StatusCode overrides msg.statusCode; 0 means use msg.statusCode (or
	// 200 if that's unset too).
	StatusCode int
	// Send is one of the Send constants, empty means SendPayload.
	Send string
	// Headers win over msg.headers, these over what the node sets itself.
	Headers map[string]string
	Cookies []Cookie
	// Protection is one of the Protect constants, empty means
	// ProtectStandard.
	Protection string
	// SaveAs is the name under which browsers store the answer; empty: they
	// show it.
	SaveAs typedvalue.Value

	// File is the name of the file for SendFile. With Folder it is a path
	// below it and cannot leave it.
	File   typedvalue.Value
	Folder string

	// SendFirst sends the payload of the message that opens an event stream.
	SendFirst bool

	events streams
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	if n.Send == SendFile {
		if n.Folder != "" {
			base.WarnFile(ctx, typedvalue.Value{Type: typedvalue.TypeString, Value: n.Folder})
		} else {
			base.WarnFile(ctx, n.File)
		}
	}
	return nil
}

// Receive answers the pending HTTP request carried by msg and then sends msg
// on. The status is StatusCode if set, else msg.statusCode, else 200.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if err := n.answer(ctx, msg, out); err != nil {
		return fmt.Errorf("http response: %w", err)
	}
	return nil
}

func (n *Node) answer(ctx context.Context, msg registry.Msg, out registry.Output) error {
	raw, ok := msg[httpin.KeyResponseHandle]
	if !ok && n.Send == SendEvents {
		return n.broadcast(ctx, msg, out)
	}
	if !ok {
		return fmt.Errorf("message has no pending HTTP request (missing %s - is there an http in node upstream?)", httpin.KeyResponseHandle)
	}
	handle, ok := raw.(*httpin.ResponseHandle)
	if !ok {
		return fmt.Errorf("unexpected type for %s", httpin.KeyResponseHandle)
	}
	switch n.Send {
	case SendStream:
		return n.sendPiece(ctx, handle, msg, out)
	case SendEvents:
		return n.sendEvent(ctx, handle, msg, out)
	}

	reply, err := n.head(ctx, handle, msg)
	if err != nil {
		return err
	}
	if n.Send == SendFile {
		file, err := n.open(ctx, msg)
		switch {
		case errors.Is(err, errNoSuchFile):
			msg["statusCode"] = float64(http.StatusNotFound)
			reply = refusal(http.StatusNotFound)
		case err != nil:
			handle.Put(refusal(http.StatusInternalServerError))
			return err
		default:
			reply.File = file
		}
	} else {
		body, contentType, err := encodeBody(msg["payload"])
		if err != nil {
			return err
		}
		reply.Body = body
		if contentType != "" && reply.Header.Get("Content-Type") == "" {
			reply.Header.Set("Content-Type", contentType)
		}
	}

	written, _ := handle.Put(reply)
	registry.AllowNext(ctx) // a slow client must not hold up the other answers
	await(ctx, written)
	out.Send(0, msg)
	return nil
}

func refusal(status int) httpin.Reply {
	return httpin.Reply{Status: status, Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}}, Body: []byte(http.StatusText(status))}
}

// await waits until the client has got a reply, or ctx ends.
func await(ctx context.Context, written <-chan struct{}) {
	if written == nil {
		return
	}
	select {
	case <-written:
	case <-ctx.Done():
	}
}

// head makes a reply with status, headers and cookies.
func (n *Node) head(ctx context.Context, handle *httpin.ResponseHandle, msg registry.Msg) (httpin.Reply, error) {
	status, err := n.status(msg)
	if err != nil {
		return httpin.Reply{}, err
	}
	header := protection(n.Protection)
	if n.SaveAs.Type != "" {
		name, err := base.ResolveText(n.SaveAs, base.Resolver(ctx, msg))
		if err != nil {
			return httpin.Reply{}, fmt.Errorf("the name to save as: %w", err)
		}
		if name != "" {
			header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		}
	}
	if err := addMessageHeaders(header, msg["headers"]); err != nil {
		return httpin.Reply{}, err
	}
	for key, value := range n.Headers {
		if err := setHeader(header, key, value); err != nil {
			return httpin.Reply{}, err
		}
	}
	if err := n.addCookies(ctx, header, msg, handle.Encrypted()); err != nil {
		return httpin.Reply{}, err
	}
	return httpin.Reply{Status: status, Header: header}, nil
}

func (n *Node) status(msg registry.Msg) (int, error) {
	if n.StatusCode != 0 {
		return n.StatusCode, nil
	}
	v, ok := msg["statusCode"]
	if !ok || v == nil || v == "" {
		return http.StatusOK, nil
	}
	f, ok := base.ToReading(v)
	code := int(f)
	if ok && f == 0 {
		return http.StatusOK, nil
	}
	if !ok || float64(code) != f || !validStatus(code) {
		return 0, fmt.Errorf("msg.statusCode is %s, not a status from 200 to 599", base.Quoted(v))
	}
	return code, nil
}

func validStatus(code int) bool { return code >= 200 && code <= 599 }

func encodeBody(payload interface{}) ([]byte, string, error) {
	switch v := payload.(type) {
	case nil:
		return []byte{}, "", nil
	case string:
		return []byte(v), "text/plain; charset=utf-8", nil
	case []byte:
		return v, "", nil
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, "", fmt.Errorf("payload cannot be encoded as JSON: %w", err)
		}
		return encoded, "application/json", nil
	}
}
