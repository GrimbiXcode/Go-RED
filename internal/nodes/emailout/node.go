// Package emailout provides the "e-mail" node: it sends msg.payload as an
// e-mail over SMTP. Message properties are those of node-red-node-email.
package emailout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/smtp"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mailutil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the configuration.
type Node struct {
	account mailutil.Account
	secure  bool
	to      string
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	account, err := mailutil.ReadAccount(c, "tls", 465)
	if err != nil {
		return fmt.Errorf("e-mail: %w", err)
	}
	n.account, n.secure, n.to = account, c.Bool("secure", true), strings.TrimSpace(c.String("to", ""))
	return nil
}

// Start implements registry.Starter: a target flows may not connect to
// shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	base.WarnTarget(ctx, base.Address(n.account.Host, n.account.Port))
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, _ registry.Output) error {
	rt, ok := base.Runtime(ctx)
	if !ok {
		rt = registry.NewNodeRuntime(registry.RuntimeOptions{})
	}
	registry.AllowNext(ctx) // mails do not wait for each other
	rt.Status(registry.Status{Fill: "blue", Shape: "dot", Text: "sending"})
	if err := n.send(ctx, msg); err != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "sending failed"})
		if ctx.Err() != nil {
			err = ctx.Err() // the connection was closed because of it
		}
		return fmt.Errorf("e-mail: %w", err)
	}
	rt.Status(registry.Status{})
	return nil
}

func (n *Node) send(ctx context.Context, msg registry.Msg) error {
	mail, err := compose(msg, n.to, n.account.User)
	if err != nil {
		return err
	}
	conn, release, err := n.account.Dial(ctx, n.secure)
	if err != nil {
		return err
	}
	defer release()
	c, err := smtp.NewClient(conn, n.account.Host)
	if err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok && !n.secure {
		if err := c.StartTLS(n.account.TLS()); err != nil {
			return err
		}
	}
	if n.account.Auth != mailutil.AuthNone {
		auth := &login{user: n.account.User, password: n.account.Password}
		if n.account.Auth == mailutil.AuthOAuth {
			if auth.oauth, err = n.account.OAuthResponse(msg); err != nil {
				return err
			}
		}
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(mail.from); err != nil {
		return err
	}
	for _, address := range mail.recipients {
		if err := c.Rcpt(address); err != nil {
			return fmt.Errorf("%s: %w", address, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(mail.data); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = c.Quit() // the server has the mail; a failing goodbye changes nothing
	return nil
}

// login is an smtp.Auth that picks the mechanism the server offers.
type login struct {
	user, password string
	oauth          []byte
	mechanism      string
}

func (l *login) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if local := server.Name == "localhost" || server.Name == "127.0.0.1" || server.Name == "::1"; !server.TLS && !local {
		return "", nil, errors.New("the server offers no encryption; the password was not sent")
	}
	offered := map[string]bool{}
	for _, m := range server.Auth {
		offered[strings.ToUpper(m)] = true
	}
	switch {
	case l.oauth != nil:
		l.mechanism = "XOAUTH2"
		return l.mechanism, l.oauth, nil
	case offered["LOGIN"] && !offered["PLAIN"]:
		l.mechanism = "LOGIN"
		return l.mechanism, nil, nil
	default:
		l.mechanism = "PLAIN"
		return l.mechanism, []byte("\x00" + l.user + "\x00" + l.password), nil
	}
}

func (l *login) Next(challenge []byte, more bool) ([]byte, error) {
	switch {
	case !more:
		return nil, nil
	case l.mechanism == "XOAUTH2":
		return []byte{}, nil // the challenge is an error report; the server ends with a code
	case l.mechanism == "LOGIN" && bytes.HasPrefix(bytes.ToLower(challenge), []byte("user")):
		return []byte(l.user), nil
	case l.mechanism == "LOGIN" && bytes.HasPrefix(bytes.ToLower(challenge), []byte("pass")):
		return []byte(l.password), nil
	default:
		return nil, errors.New("unexpected answer from the server")
	}
}

func init() {
	properties := map[string]registry.Property{
		"to": {
			Type: "string", Label: "To", Order: 1, Widget: registry.WidgetText, Default: "", Placeholder: "msg.to",
			Description: "Comma-separated. Empty: msg.to, msg.cc, msg.bcc",
		},
		"server": {Type: "string", Label: "Server", Group: "Server", Order: 2, Widget: registry.WidgetText, Default: "", Placeholder: "smtp.example.org"},
		"port":   {Type: "number", Label: "Port", Group: "Server", Order: 3, Widget: registry.WidgetNumber, Default: 465.0, Min: base.FloatPtr(1), Max: base.FloatPtr(65535)},
		"secure": {
			Type: "boolean", Label: "TLS from the start", Group: "Server", Order: 4, Widget: registry.WidgetBoolean, Default: true,
			Description: "Port 465: on. Port 587: off (STARTTLS)",
		},
		"tls": {Type: "boolean", Label: "Check the server's certificate", Group: "Server", Order: 5, Widget: registry.WidgetBoolean, Default: true},
	}
	maps.Copy(properties, mailutil.Properties(6))
	err := registry.GetGlobalRegistry().RegisterFactory("e-mail", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:           "e-mail",
		Type:         "e-mail",
		Name:         "E-mail",
		Description:  "Sends msg.payload as an e-mail",
		Category:     "network",
		Icon:         "mail",
		Tags:         []string{"mail", "smtp", "notification"},
		Inputs:       []registry.Port{{ID: "input", Name: "Input", Description: "Message to send", Required: true}},
		ConfigSchema: registry.Schema{Properties: properties, Required: []string{"server", "port"}},
		Help: "**Sends an e-mail** with `msg.payload` as the text and `msg.topic` as the subject.\n\n" +
			"- `msg.to`, `msg.cc`, `msg.bcc` and `msg.replyTo` hold the recipients when *To* is empty.\n" +
			"- HTML in the payload is sent as HTML; `msg.plaintext` is then the text version.\n" +
			"- A buffer is sent as an attachment named `msg.filename`, with `msg.description` as the text.\n" +
			"- `msg.attachments`: `{filename, content, contentType, cid}` or an array of them. `content` is text or a buffer; `encoding: \"base64\"` decodes text. Files are not read from a `path`.\n" +
			"- `msg.from`, `msg.inReplyTo`, `msg.references`, `msg.priority` (`high`, `low`) and `msg.headers` set the mail's headers.\n\n" +
			"The password is only sent over an encrypted connection (or to localhost).\n\n" + base.NetworkHelp,
	})
	if err != nil {
		panic(err)
	}
}
