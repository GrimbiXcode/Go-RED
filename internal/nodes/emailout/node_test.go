package emailout

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/emailin"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// smtpServer accepts one mail and returns the commands and the mail.
func smtpServer(t *testing.T, auth string) (config map[string]any, commands chan []string, mail chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	commands, mail = make(chan []string, 1), make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		say := func(s string) { fmt.Fprintf(conn, "%s\r\n", s) }
		say("220 hi")
		var seen []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			seen = append(seen, line)
			switch verb, _, _ := strings.Cut(line, " "); verb {
			case "EHLO":
				say("250-test")
				say("250 AUTH " + auth)
			case "AUTH":
				if strings.HasPrefix(line, "AUTH LOGIN") {
					for _, prompt := range []string{"Username:", "Password:"} {
						say("334 " + base64.StdEncoding.EncodeToString([]byte(prompt)))
						answer, _ := r.ReadString('\n')
						decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(answer))
						seen = append(seen, string(decoded))
					}
				}
				say("235 ok")
			case "DATA":
				say("354 go")
				var body bytes.Buffer
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if line == ".\r\n" {
						break
					}
					body.WriteString(strings.TrimPrefix(line, "."))
				}
				say("250 queued")
				mail <- body.String()
			case "QUIT":
				say("221 bye")
				commands <- seen
				return
			case "RCPT":
				if strings.Contains(line, "refused@") {
					say("550 no such user")
					continue
				}
				say("250 ok")
			default:
				say("250 ok")
			}
		}
	}()
	return map[string]any{
		"server": "127.0.0.1", "port": float64(l.Addr().(*net.TCPAddr).Port), "secure": false, "userid": "me@example.org", "password": "pw",
	}, commands, mail
}

func send(t *testing.T, config map[string]any, msg registry.Msg) error {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	_, err := nodetest.Run(t.Context(), n, msg)
	return err
}

func TestSendsAMail(t *testing.T) {
	config, commands, mails := smtpServer(t, "PLAIN")
	require.NoError(t, send(t, config, registry.Msg{
		"to": "Ada <a@example.org>, b@example.org;", "bcc": []any{"c@example.org"}, "topic": "Grüße\r\nBcc: evil@example.org",
		"payload": "<p>Hällo</p>", "plaintext": "Hällo\n.\nEnde", "priority": "high", "headers": map[string]any{"X-Own": "1", "Subject": "no", "Bad\r\nName": "x"},
		"attachments": []any{map[string]any{"filename": "../a.txt", "content": "abc"}, map[string]any{"filename": "p.png", "content": []byte{1, 2}, "cid": "pic"}},
	}))
	seen := strings.Join(<-commands, "\n")
	assert.Contains(t, seen, "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00me@example.org\x00pw")))
	assert.Contains(t, seen, "MAIL FROM:<me@example.org>")
	for _, to := range []string{"a", "b", "c"} {
		assert.Contains(t, seen, "RCPT TO:<"+to+"@example.org>")
	}
	assert.NotContains(t, seen, "evil")

	raw := <-mails
	head, _, _ := strings.Cut(raw, "\r\n\r\n")
	assert.NotContains(t, head, "c@example.org", "bcc stays secret")
	assert.NotContains(t, head, "\r\nBcc")
	assert.Contains(t, head, "X-Own: 1")
	assert.Contains(t, head, "X-Priority: 1")

	// The e-mail in node reads what this one writes.
	mail, err := emailin.ParseMail([]byte(raw))
	require.NoError(t, err)
	assert.Equal(t, "Grüße  Bcc: evil@example.org", mail["topic"])
	assert.Equal(t, "Hällo\r\n.\r\nEnde", strings.ReplaceAll(strings.ReplaceAll(mail["payload"].(string), "\r\n", "\n"), "\n", "\r\n"))
	assert.Equal(t, "<p>Hällo</p>", mail["html"])
	assert.Equal(t, "me@example.org", mail["from"])
	attachments := mail["attachments"].([]any)
	require.Len(t, attachments, 2)
	assert.Equal(t, map[string]any{"filename": "a.txt", "contentType": "text/plain", "content": []byte("abc"), "size": 3.0}, attachments[0])
	assert.Equal(t, "pic", attachments[1].(map[string]any)["cid"])
	assert.Equal(t, []byte{1, 2}, attachments[1].(map[string]any)["content"])
}

func TestBufferLoginAndConfiguredRecipient(t *testing.T) {
	config, commands, mails := smtpServer(t, "LOGIN")
	config["to"] = "fixed@example.org"
	require.NoError(t, send(t, config, registry.Msg{"to": "other@example.org", "payload": []byte("\x89PNG12"), "header": map[string]any{"message-id": "<1@x>"}, "topic": "Hi"}))
	seen := <-commands
	assert.Contains(t, seen, "me@example.org")
	assert.Contains(t, seen, "pw")
	assert.Contains(t, seen, "RCPT TO:<fixed@example.org>")
	assert.NotContains(t, strings.Join(seen, " "), "other@")
	mail, err := emailin.ParseMail([]byte(<-mails))
	require.NoError(t, err)
	assert.Equal(t, "Re: Hi", mail["topic"])
	assert.Equal(t, "<1@x>", mail["header"].(map[string]any)["in-reply-to"])
	assert.Equal(t, "attachment.png", mail["attachments"].([]any)[0].(map[string]any)["filename"])
}

func TestOAuth(t *testing.T) {
	config, commands, _ := smtpServer(t, "XOAUTH2")
	config["authtype"], config["token"] = "XOAUTH2", "oauth.token"
	require.NoError(t, send(t, config, registry.Msg{"to": "a@example.org", "payload": "x", "oauth": map[string]any{"token": "T"}}))
	assert.Contains(t, <-commands, "AUTH XOAUTH2 "+base64.StdEncoding.EncodeToString([]byte("user=me@example.org\x01auth=Bearer T\x01\x01")))
}

func TestFailures(t *testing.T) {
	good := registry.Msg{"to": "a@example.org", "payload": "x"}
	config, _, _ := smtpServer(t, "PLAIN")
	assert.ErrorContains(t, send(t, config, registry.Msg{"to": "refused@example.org", "payload": "x"}), "no such user")
	for name, msg := range map[string]registry.Msg{
		"no payload": {"to": "a@example.org"}, "no recipient": {"payload": "x"}, "bad address": {"to": "nobody", "payload": "x"},
		"path attachment": {"to": "a@example.org", "payload": "x", "attachments": map[string]any{"path": "/etc/passwd"}},
	} {
		assert.Error(t, send(t, config, msg), name)
	}
	config["port"] = 1.0
	assert.Error(t, send(t, config, good))
	assert.Error(t, (&Node{}).SetConfig(map[string]any{}))

	l := &login{user: "u", password: "p"}
	_, _, err := l.Start(&smtp.ServerInfo{Name: "mail.example.org"})
	assert.ErrorContains(t, err, "no encryption")
	_, _, err = l.Start(&smtp.ServerInfo{Name: "mail.example.org", TLS: true})
	assert.NoError(t, err)
}

func TestCancellation(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") // accepts and says nothing
	require.NoError(t, err)
	defer l.Close()
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"server": "127.0.0.1", "port": float64(l.Addr().(*net.TCPAddr).Port), "secure": false, "userid": "a@b.c"}))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = nodetest.Run(ctx, n, registry.Msg{"to": "a@example.org", "payload": "x"})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
