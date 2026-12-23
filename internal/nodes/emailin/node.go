// Package emailin provides the "e-mail in" node: it reads mail from an IMAP
// or POP3 server, at an interval or when a message arrives, and sends one
// message per mail. The messages have the shape of node-red-node-email's.
package emailin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mailutil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	minRepeat   = 1500 * time.Millisecond
	maxMailSize = 50 << 20
)

// Node holds the configuration.
type Node struct {
	account     mailutil.Account
	pop3        bool
	implicitTLS bool
	startTLS    string // never, always (if offered), required
	box         string
	disposition string // None, Read, Delete
	criteria    string
	repeat      time.Duration // 0: only when a message arrives
	idle        bool

	// checking is held while mail is fetched and marked, so that a mail is
	// not sent twice by an interval and a message at the same time.
	checking chan struct{}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	account, err := mailutil.ReadAccount(c, "verifyCerts", 993)
	if err != nil {
		return fmt.Errorf("e-mail in: %w", err)
	}
	n.account = account
	switch p := c.String("protocol", "IMAP"); p {
	case "IMAP", "POP3":
		n.pop3 = p == "POP3"
	default:
		return fmt.Errorf("e-mail in: unknown protocol %q", p)
	}
	n.implicitTLS = c.Bool("useSSL", true)
	n.startTLS = c.String("autotls", "never")
	n.box = c.String("box", "INBOX")
	n.disposition = c.String("disposition", "Read")
	n.criteria = c.String("criteria", "UNSEEN")
	n.idle = c.String("fetch", "auto") == "auto"
	n.repeat = 0
	// A token comes with a message, so OAuth cannot check on its own.
	if c.String("checkOn", "interval") == "interval" && account.Auth != mailutil.AuthOAuth {
		n.repeat = max(minRepeat, time.Duration(min(c.Float("repeat", 300), 1e8)*float64(time.Second)))
	}
	n.checking = make(chan struct{}, 1)
	return nil
}

// Start implements registry.Starter: it checks at the interval, until ctx
// ends. With IMAP and "auto" it stays connected and is told about new mail.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	if n.repeat == 0 {
		<-ctx.Done()
		return nil
	}
	rt := runtime(ctx)
	for {
		if err := n.check(ctx, rt, registry.Msg{}, out, true); err != nil && ctx.Err() == nil {
			rt.Error(err, nil)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(n.repeat):
		}
	}
}

// Receive implements registry.InputNode: a message checks for mail now.
// Its properties are kept in the messages that are sent.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	return n.check(ctx, runtime(ctx), msg, out, false)
}

func runtime(ctx context.Context) *registry.NodeRuntime {
	if rt, ok := base.Runtime(ctx); ok {
		return rt
	}
	return registry.NewNodeRuntime(registry.RuntimeOptions{})
}

// check connects and fetches the mail. source is set for the checks of
// Start; with "auto" these return only when the connection ends or the
// server cannot announce mail.
func (n *Node) check(ctx context.Context, rt *registry.NodeRuntime, msg registry.Msg, out registry.Output, source bool) error {
	stay := source && n.idle && !n.pop3
	rt.Status(registry.Status{Fill: "yellow", Shape: "dot", Text: "connecting"})
	conn, release, err := n.account.Dial(ctx, n.implicitTLS)
	if err == nil {
		defer release()
		s := &session{Node: n, ctx: ctx, rt: rt, msg: msg, out: out, source: source}
		if n.pop3 {
			err = s.pop3(conn)
		} else {
			err = s.imap(conn, stay)
		}
	}
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("e-mail in: %w", ctx.Err())
	case err != nil:
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "failed"})
		return fmt.Errorf("e-mail in: %w", err)
	}
	rt.Status(registry.Status{})
	return nil
}

// session is one connection to the server.
type session struct {
	*Node
	ctx context.Context
	rt  *registry.NodeRuntime
	msg registry.Msg
	out registry.Output
	// source is set for a session of Start, which may wait for the flow.
	source bool
}

// exclusively runs fetch while no other session of this node fetches.
func (s *session) exclusively(fetch func() error) error {
	select {
	case s.checking <- struct{}{}:
		defer func() { <-s.checking }()
		return fetch()
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// deliver parses a mail and sends it.
func (s *session) deliver(raw []byte) error {
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	mail, err := ParseMail(raw)
	if err != nil {
		return err
	}
	msg := registry.CloneMsg(s.msg)
	delete(msg, "_msgid") // every mail is a message of its own
	maps.Copy(msg, mail)
	if !s.source {
		s.out.Send(0, msg)
		return nil
	}
	return registry.SendWait(s.ctx, s.out, 0, msg)
}

var errNoStartTLS = errors.New("the server does not offer STARTTLS, which is required")

// wantStartTLS reports whether to encrypt a connection that began in the
// clear.
func (s *session) wantStartTLS(offered bool) (bool, error) {
	if s.implicitTLS || s.startTLS == "never" {
		return false, nil
	}
	if !offered && s.startTLS == "required" {
		return false, errNoStartTLS
	}
	return offered, nil
}

func init() {
	imap := &registry.Condition{Property: "protocol", Values: []string{"IMAP"}}
	properties := map[string]registry.Property{
		"checkOn": {
			Type: "string", Label: "Check for mail", Order: 1, Widget: registry.WidgetSelect, Default: "interval",
			Options: []registry.Option{{Value: "interval", Label: "At an interval"}, {Value: "input", Label: "When a message arrives"}},
		},
		"repeat": {
			Type: "number", Label: "Interval", Order: 2, Widget: registry.WidgetDuration, Unit: "s", Default: 300.0, Min: base.FloatPtr(0),
			VisibleWhen: &registry.Condition{Property: "checkOn", Values: []string{"interval"}},
		},
		"protocol": {
			Type: "string", Label: "Protocol", Group: "Server", Order: 3, Widget: registry.WidgetSelect, Default: "IMAP",
			Options: []registry.Option{{Value: "IMAP", Label: "IMAP"}, {Value: "POP3", Label: "POP3 (deletes fetched mail)"}},
		},
		"server": {Type: "string", Label: "Server", Group: "Server", Order: 4, Widget: registry.WidgetText, Default: "", Placeholder: "imap.example.org"},
		"port":   {Type: "number", Label: "Port", Group: "Server", Order: 5, Widget: registry.WidgetNumber, Default: 993.0, Min: base.FloatPtr(1), Max: base.FloatPtr(65535)},
		"useSSL": {Type: "boolean", Label: "TLS from the start", Group: "Server", Order: 6, Widget: registry.WidgetBoolean, Default: true},
		"autotls": {
			Type: "string", Label: "STARTTLS", Group: "Server", Order: 7, Widget: registry.WidgetSelect, Default: "never",
			Options:     []registry.Option{{Value: "never", Label: "Never"}, {Value: "always", Label: "If the server offers it"}, {Value: "required", Label: "Required"}},
			VisibleWhen: &registry.Condition{Property: "useSSL", Values: []string{"false"}},
		},
		"verifyCerts": {Type: "boolean", Label: "Check the server's certificate", Group: "Server", Order: 8, Widget: registry.WidgetBoolean, Default: true},
		"box":         {Type: "string", Label: "Folder", Group: "Mail", Order: 14, Widget: registry.WidgetText, Default: "INBOX", VisibleWhen: imap},
		"criteria": {
			Type: "string", Label: "Fetch", Group: "Mail", Order: 15, Widget: registry.WidgetSelect, Default: "UNSEEN", VisibleWhen: imap,
			Options: []registry.Option{
				{Value: "UNSEEN", Label: "Unread"}, {Value: "SEEN", Label: "Read"}, {Value: "ALL", Label: "All"},
				{Value: "ANSWERED", Label: "Answered"}, {Value: "UNANSWERED", Label: "Unanswered"},
				{Value: "FLAGGED", Label: "Flagged"}, {Value: "UNFLAGGED", Label: "Unflagged"}, {Value: "_msg_", Label: "As msg.criteria says"},
			},
		},
		"disposition": {
			Type: "string", Label: "Then", Group: "Mail", Order: 16, Widget: registry.WidgetSelect, Default: "Read", VisibleWhen: imap,
			Options: []registry.Option{{Value: "Read", Label: "Mark as read"}, {Value: "Delete", Label: "Delete"}, {Value: "None", Label: "Leave as it is"}},
		},
		"fetch": {
			Type: "string", Label: "New mail", Group: "Mail", Order: 17, Widget: registry.WidgetSelect, Default: "auto", VisibleWhen: imap,
			Options: []registry.Option{{Value: "auto", Label: "Stay connected, fetch at once"}, {Value: "trigger", Label: "Only at the interval"}},
		},
	}
	maps.Copy(properties, mailutil.Properties(9))
	err := registry.GetGlobalRegistry().RegisterFactory("e-mail in", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:           "e-mail in",
		Type:         "e-mail in",
		Name:         "E-mail in",
		Description:  "Reads mail from an IMAP or POP3 server",
		Category:     "network",
		Icon:         "mail-open",
		Tags:         []string{"mail", "imap", "pop3"},
		Inputs:       []registry.Port{{ID: "input", Name: "Input", Description: "A message checks for mail now"}},
		Outputs:      []registry.Port{{ID: "output", Name: "Output", Description: "One message per mail", Required: true}},
		ConfigSchema: registry.Schema{Properties: properties, Required: []string{"server", "port"}},
		Help: "**Reads mail** and sends one message for each: `msg.payload` (text), `msg.topic` (subject), `msg.html`, `msg.from`, `msg.to`, `msg.cc`, `msg.date`, `msg.header` (all headers, names in lower case) and `msg.attachments` (`{filename, contentType, content, size, cid}`).\n\n" +
			"*As msg.criteria says* takes an IMAP search as an array: `[\"UNSEEN\", [\"FROM\", \"shop@example.org\"], [\"SINCE\", \"2026-01-31\"]]`; `!` before a word negates it. Without `msg.criteria` unread mail is fetched.\n\n" +
			"POP3 deletes every mail it has fetched. With OAuth, mail is only checked when a message with the token arrives.\n\n" + base.NetworkHelp,
	})
	if err != nil {
		panic(err)
	}
}
