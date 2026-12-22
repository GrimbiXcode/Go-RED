package emailin

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func mailText(subject string) string {
	return "From: Shop <shop@example.org>\r\nTo: me@example.org\r\nSubject: " + subject + "\r\nDate: Fri, 02 Jan 2026 03:04:05 +0100\r\n" +
		"Received: one\r\nReceived: two\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nGr=FC=DFe\r\n"
}

// announcing is the memory backend with new-mail announcements.
type announcing struct {
	*memory.Backend
	updates chan backend.Update
}

func (a *announcing) Login(info *imap.ConnInfo, name, password string) (backend.User, error) {
	user, err := a.Backend.Login(info, name, password)
	return lockedUser{user}, err
}

// The memory backend is not safe for several connections, so every access
// to its mailbox takes a lock.
type lockedUser struct{ backend.User }

func (u lockedUser) GetMailbox(name string) (backend.Mailbox, error) {
	box, err := u.User.GetMailbox(name)
	return &lockedMailbox{Mailbox: box}, err
}

type lockedMailbox struct{ backend.Mailbox }

var boxMu sync.Mutex

func (m *lockedMailbox) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.Status(items)
}

func (m *lockedMailbox) ListMessages(uid bool, set *imap.SeqSet, items []imap.FetchItem, ch chan<- *imap.Message) error {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.ListMessages(uid, set, items, ch)
}

func (m *lockedMailbox) SearchMessages(uid bool, criteria *imap.SearchCriteria) ([]uint32, error) {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.SearchMessages(uid, criteria)
}

func (m *lockedMailbox) CreateMessage(flags []string, date time.Time, body imap.Literal) error {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.CreateMessage(flags, date, body)
}

func (m *lockedMailbox) UpdateMessagesFlags(uid bool, set *imap.SeqSet, op imap.FlagsOp, flags []string) error {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.UpdateMessagesFlags(uid, set, op, flags)
}

func (m *lockedMailbox) Expunge() error {
	boxMu.Lock()
	defer boxMu.Unlock()
	return m.Mailbox.Expunge()
}

func (a *announcing) Updates() <-chan backend.Update { return a.updates }

type literal struct{ *strings.Reader }

func (l literal) Len() int { return l.Reader.Len() }

type imapTest struct {
	t       *testing.T
	backend *announcing
	box     backend.Mailbox
	config  map[string]any
}

func imapServer(t *testing.T) *imapTest {
	t.Helper()
	be := &announcing{Backend: memory.New(), updates: make(chan backend.Update, 4)}
	user, err := be.Login(nil, "username", "password")
	require.NoError(t, err)
	box, err := user.GetMailbox("INBOX")
	require.NoError(t, err)
	s := server.New(be)
	s.AllowInsecureAuth = true
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { s.Close() })
	return &imapTest{t: t, backend: be, box: box, config: map[string]any{
		"server": "127.0.0.1", "port": float64(l.Addr().(*net.TCPAddr).Port), "useSSL": false, "userid": "username", "password": "password", "checkOn": "input",
	}}
}

func (s *imapTest) add(subjects ...string) {
	for _, subject := range subjects {
		require.NoError(s.t, s.box.CreateMessage(nil, time.Now(), literal{strings.NewReader(mailText(subject))}))
	}
}

func node(t *testing.T, config map[string]any, extra ...string) *Node {
	t.Helper()
	c := map[string]any{}
	for k, v := range config {
		c[k] = v
	}
	for i := 0; i+1 < len(extra); i += 2 {
		c[extra[i]] = extra[i+1]
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(c))
	return n
}

func subjects(t *testing.T, n *Node, msg registry.Msg) []string {
	t.Helper()
	rec, err := nodetest.Run(t.Context(), n, msg)
	require.NoError(t, err)
	out := []string{}
	for _, m := range rec.Port(0) {
		out = append(out, m["topic"].(string))
	}
	return out
}

func TestIMAP(t *testing.T) {
	s := imapServer(t)
	s.add("one", "two")
	keep := node(t, s.config, "disposition", "None")
	assert.Equal(t, []string{"one", "two"}, subjects(t, keep, registry.Msg{}))

	read := node(t, s.config)
	rec, err := nodetest.Run(t.Context(), read, registry.Msg{"own": 1, "_msgid": "x"})
	require.NoError(t, err)
	require.Equal(t, 2, rec.Len(), "None left them unread")
	m := rec.All()[0].Msg
	assert.Equal(t, "Grüße", strings.TrimSpace(m["payload"].(string)))
	assert.Equal(t, "shop@example.org", m["from"])
	assert.Equal(t, "me@example.org", m["to"])
	assert.Equal(t, "2026-01-02T02:04:05.000Z", m["date"])
	assert.Equal(t, 1, m["own"])
	assert.NotContains(t, m, "_msgid")
	assert.Equal(t, []any{"one", "two"}, m["header"].(map[string]any)["received"])
	assert.Empty(t, subjects(t, read, registry.Msg{}), "marked as read")

	search := node(t, s.config, "criteria", "_msg_", "disposition", "None")
	assert.Equal(t, []string{"two"}, subjects(t, search, registry.Msg{"criteria": []any{"SEEN", []any{"HEADER", "Subject", "two"}}}))
	assert.Equal(t, []string{"one"}, subjects(t, search, registry.Msg{"criteria": []any{"!UNSEEN", []any{"FROM", "shop"}, []any{"!SUBJECT", "two"}}}))
	_, err = nodetest.Run(t.Context(), search, registry.Msg{"criteria": []any{[]any{"SINCE"}}})
	assert.ErrorContains(t, err, "criteria")

	remove := node(t, s.config, "criteria", "ALL", "disposition", "Delete")
	assert.Len(t, subjects(t, remove, registry.Msg{}), 3)
	assert.Empty(t, subjects(t, remove, registry.Msg{}))

	_, err = nodetest.Run(t.Context(), node(t, s.config, "password", "wrong"), registry.Msg{})
	assert.ErrorContains(t, err, "Bad username or password")
	_, err = nodetest.Run(t.Context(), node(t, s.config, "box", "Nope"), registry.Msg{})
	assert.ErrorContains(t, err, "Nope")
	_, err = nodetest.Run(t.Context(), node(t, s.config, "autotls", "required"), registry.Msg{})
	assert.ErrorIs(t, err, errNoStartTLS)
}

// With "auto" the node stays connected and is told about new mail.
func TestIMAPIdle(t *testing.T) {
	s := imapServer(t)
	s.add("one")
	n := node(t, s.config, "checkOn", "interval")
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)
	rec.WaitFor(t, 1, 5*time.Second)
	time.Sleep(50 * time.Millisecond) // now idle
	s.add("two")
	status := imap.NewMailboxStatus("INBOX", []imap.StatusItem{imap.StatusMessages})
	status.Messages = 3
	s.backend.updates <- &backend.MailboxUpdate{Update: backend.NewUpdate("username", "INBOX"), MailboxStatus: status}
	assert.Equal(t, "two", rec.WaitFor(t, 2, 5*time.Second)[1].Msg["topic"])
	stop()
}

func pop3Server(t *testing.T, mails ...string) (config map[string]any, deleted func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var gone []string
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, "+OK hi\r\n")
			var marked []string
			for scan := bufio.NewScanner(conn); scan.Scan(); {
				verb, arg, _ := strings.Cut(scan.Text(), " ")
				switch verb {
				case "PASS":
					if arg != "secret word" {
						fmt.Fprint(conn, "-ERR wrong password\r\n")
						continue
					}
				case "STAT":
					fmt.Fprintf(conn, "+OK %d 100\r\n", len(mails))
					continue
				case "RETR":
					fmt.Fprintf(conn, "+OK\r\n%s.\r\n", mails[arg[0]-'1'])
					continue
				case "DELE":
					marked = append(marked, arg)
				case "STLS":
					fmt.Fprint(conn, "-ERR unknown\r\n")
					continue
				case "QUIT":
					mu.Lock()
					gone = marked
					mu.Unlock()
				}
				fmt.Fprint(conn, "+OK\r\n")
			}
			conn.Close()
		}
	}()
	return map[string]any{
			"protocol": "POP3", "server": "127.0.0.1", "port": float64(l.Addr().(*net.TCPAddr).Port), "useSSL": false, "userid": "u", "password": "secret word", "checkOn": "input",
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return gone
		}
}

func TestPOP3(t *testing.T) {
	config, deleted := pop3Server(t, mailText("one"), mailText("two"))
	assert.Equal(t, []string{"one", "two"}, subjects(t, node(t, config, "autotls", "always"), registry.Msg{}))
	assert.Equal(t, []string{"1", "2"}, deleted())
	_, err := nodetest.Run(t.Context(), node(t, config, "password", "x"), registry.Msg{})
	assert.ErrorContains(t, err, "wrong password")
	_, err = nodetest.Run(t.Context(), node(t, config, "autotls", "required"), registry.Msg{})
	assert.ErrorIs(t, err, errNoStartTLS)
}

func TestParseHTMLOnly(t *testing.T) {
	m, err := ParseMail([]byte("Subject: =?utf-8?q?=C3=BC?=\r\nContent-Type: text/html\r\n\r\n<style>x{}</style><h1>Hi</h1><p>a <b>b</b><br>c</p>"))
	require.NoError(t, err)
	assert.Equal(t, "ü", m["topic"])
	assert.Equal(t, "Hi\na b\nc", m["payload"])
	assert.Contains(t, m["html"], "<h1>")
	assert.Equal(t, []any{}, m["attachments"])
}

func TestConfig(t *testing.T) {
	for _, bad := range []map[string]any{
		{}, {"server": "x", "port": 0.0}, {"server": "x", "protocol": "?"}, {"server": "x", "authtype": "?"}, {"server": "x", "authtype": "XOAUTH2"},
	} {
		assert.Error(t, (&Node{}).SetConfig(bad))
	}
	n := node(t, map[string]any{"server": "x"}, "authtype", "XOAUTH2", "token", "t")
	assert.Zero(t, n.repeat, "OAuth needs a message")
	assert.Equal(t, minRepeat, node(t, map[string]any{"server": "x", "repeat": 0.0}).repeat)
}

// Undeploy and the node timeout must not wait for a server that is silent.
func TestCancellation(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	for _, protocol := range []string{"IMAP", "POP3"} {
		config := map[string]any{"server": "127.0.0.1", "port": float64(l.Addr().(*net.TCPAddr).Port), "useSSL": false, "protocol": protocol}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		_, err = nodetest.Run(ctx, node(t, config), registry.Msg{})
		cancel()
		assert.True(t, errors.Is(err, context.DeadlineExceeded), "%v", err)
		stop := nodetest.Start(t, node(t, config), nil, &nodetest.Recorder{})
		time.Sleep(20 * time.Millisecond)
		stop()
	}
}
