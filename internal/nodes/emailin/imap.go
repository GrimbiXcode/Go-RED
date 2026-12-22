package emailin

import (
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/mailutil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const imapTimeout = time.Minute

// imap runs one IMAP connection.
func (s *session) imap(conn net.Conn, stay bool) error {
	_ = conn.SetReadDeadline(time.Now().Add(imapTimeout)) // for the greeting
	c, err := client.New(conn)
	if err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})
	c.ErrorLog = log.New(io.Discard, "", 0) // errors come back from the commands
	c.Timeout = imapTimeout
	news := make(chan struct{}, 1)
	updates := make(chan client.Update, 16)
	go func() {
		for {
			select {
			case u := <-updates:
				if _, ok := u.(*client.MailboxUpdate); ok {
					select {
					case news <- struct{}{}:
					default:
					}
				}
			case <-c.LoggedOut():
				return
			}
		}
	}()
	c.Updates = updates

	offered, _ := c.Support("STARTTLS")
	if want, err := s.wantStartTLS(offered); err != nil {
		return err
	} else if want {
		if err := c.StartTLS(s.account.TLS()); err != nil {
			return err
		}
	}
	switch s.account.Auth {
	case mailutil.AuthBasic:
		err = c.Login(s.account.User, s.account.Password)
	case mailutil.AuthOAuth:
		var response []byte
		if response, err = s.account.OAuthResponse(s.msg); err == nil {
			err = c.Authenticate(xoauth2(response))
		}
	}
	if err != nil {
		return err
	}
	if _, err := c.Select(s.box, false); err != nil {
		return fmt.Errorf("folder %q: %w", s.box, err)
	}
	canIdle, _ := c.Support("IDLE")
	for {
		if err := s.exclusively(func() error { return s.fetchIMAP(c) }); err != nil {
			return err
		}
		if !stay || !canIdle {
			c.Timeout = 5 * time.Second
			_ = c.Logout()
			return nil
		}
		s.rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "connected"})
		if err := s.idleIMAP(c, news); err != nil {
			return err
		}
	}
}

// idleIMAP waits until the server announces mail or the interval is over.
func (s *session) idleIMAP(c *client.Client, news <-chan struct{}) error {
	c.Timeout = 0
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- c.Idle(stop, nil) }()
	timer := time.NewTimer(s.repeat)
	defer timer.Stop()
	select {
	case err := <-done:
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return err
	case <-news:
	case <-timer.C:
	case <-s.ctx.Done():
	}
	close(stop)
	select {
	case err := <-done:
		c.Timeout = imapTimeout
		return err
	case <-time.After(imapTimeout):
		return fmt.Errorf("the server does not answer")
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// fetchIMAP sends the mail that matches the criteria, one after another, and
// marks each after it was sent.
func (s *session) fetchIMAP(c *client.Client) error {
	criteria, err := s.search()
	if err != nil {
		return err
	}
	uids, err := c.UidSearch(criteria)
	if err != nil || len(uids) == 0 {
		return err
	}
	s.rt.Status(registry.Status{Fill: "blue", Shape: "dot", Text: "fetching"})
	deleted := false
	for _, uid := range uids {
		set := new(imap.SeqSet)
		set.AddNum(uid)
		raw, err := fetchOne(c, set)
		if err != nil {
			return err
		}
		if raw == nil {
			continue // gone in the meantime
		}
		if err := s.deliver(raw); err != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			s.rt.Error(fmt.Errorf("e-mail in: mail %d: %w", uid, err), nil)
			continue
		}
		flag := map[string]string{"Read": imap.SeenFlag, "Delete": imap.DeletedFlag}[s.disposition]
		if flag == "" {
			continue
		}
		if err := c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []any{flag}, nil); err != nil {
			return err
		}
		deleted = deleted || flag == imap.DeletedFlag
	}
	if deleted {
		return c.Expunge(nil)
	}
	return nil
}

// fetchOne returns the mail without marking it as read; nil if it is gone.
func fetchOne(c *client.Client, set *imap.SeqSet) ([]byte, error) {
	fetch := func(item imap.FetchItem) (*imap.Message, error) {
		// UidFetch closes the channel; other messages may be in it when the
		// server reports changes in between.
		messages := make(chan *imap.Message, 16)
		done := make(chan error, 1)
		go func() { done <- c.UidFetch(set, []imap.FetchItem{item, imap.FetchUid}, messages) }()
		var found *imap.Message
		for m := range messages {
			if set.Contains(m.Uid) {
				found = m
			}
		}
		return found, <-done
	}
	m, err := fetch(imap.FetchRFC822Size)
	if err != nil || m == nil {
		return nil, err
	}
	if m.Size > maxMailSize {
		return nil, fmt.Errorf("a mail of %d bytes is too large", m.Size)
	}
	section := &imap.BodySectionName{Peek: true}
	if m, err = fetch(section.FetchItem()); err != nil || m == nil {
		return nil, err
	}
	body := m.GetBody(section)
	if body == nil {
		return nil, nil
	}
	return io.ReadAll(body)
}

// search is the configured criterion, or the one in msg.criteria.
func (s *session) search() (*imap.SearchCriteria, error) {
	fields := []any{s.criteria}
	if s.criteria == "_msg_" {
		fields = []any{"UNSEEN"}
		if own := s.msg["criteria"]; own != nil {
			fields = flatten(nil, own)
		}
	}
	criteria := imap.NewSearchCriteria()
	if err := criteria.ParseWithCharset(fields, nil); err != nil {
		return nil, fmt.Errorf("the search criteria are not valid: %w", err)
	}
	return criteria, nil
}

// flatten turns node-imap's nested arrays into IMAP's prefix notation, "!X"
// into NOT X and dates into IMAP's format.
func flatten(out []any, value any) []any {
	if list, ok := value.([]any); ok {
		for i, item := range list {
			text, isText := item.(string)
			if isText && i > 0 {
				if key, _ := list[0].(string); dateKeys[strings.TrimPrefix(strings.ToUpper(key), "!")] {
					text = imapDate(text)
				}
				// Only the first word of a group and words that stand alone
				// are keys; what follows a key that takes a value is text.
				if key, _ := list[0].(string); takesValue(key) {
					out = append(out, text)
					continue
				}
			}
			out = flatten(out, item)
		}
		return out
	}
	text := base.ToString(value)
	if rest, negated := strings.CutPrefix(text, "!"); negated {
		return append(out, "NOT", rest)
	}
	return append(out, text)
}

var dateKeys = map[string]bool{"SINCE": true, "BEFORE": true, "ON": true, "SENTSINCE": true, "SENTBEFORE": true, "SENTON": true}

func takesValue(key string) bool {
	key = strings.TrimPrefix(strings.ToUpper(key), "!")
	switch key {
	case "BCC", "CC", "FROM", "SUBJECT", "TO", "BODY", "TEXT", "HEADER", "KEYWORD", "UNKEYWORD", "LARGER", "SMALLER", "UID":
		return true
	}
	return dateKeys[key]
}

func imapDate(text string) string {
	for _, layout := range []string{time.DateOnly, time.RFC3339, "January 2, 2006", "Jan 2, 2006", "2 Jan 2006"} {
		if t, err := time.Parse(layout, text); err == nil {
			return t.Format(imap.DateLayout)
		}
	}
	return text
}

// xoauth2 is a sasl.Client with a ready response.
type xoauth2 []byte

func (x xoauth2) Start() (string, []byte, error) { return "XOAUTH2", x, nil }

// Next answers the error report of a refused token; the server then ends
// the command.
func (x xoauth2) Next([]byte) ([]byte, error) { return []byte{}, nil }
