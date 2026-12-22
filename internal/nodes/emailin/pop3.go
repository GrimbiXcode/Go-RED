package emailin

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mailutil"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const pop3Timeout = time.Minute

// pop3Client speaks the few commands of RFC 1939 that the node needs.
type pop3Client struct {
	conn net.Conn
	text *textproto.Conn
}

// command sends line and returns the text after +OK. An empty line only
// reads, for the greeting.
func (c *pop3Client) command(line string) (string, error) {
	_ = c.conn.SetDeadline(time.Now().Add(pop3Timeout))
	if line != "" {
		if err := c.text.PrintfLine("%s", line); err != nil {
			return "", err
		}
	}
	answer, err := c.text.ReadLine()
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(answer, "+OK"); ok {
		return strings.TrimSpace(rest), nil
	}
	return "", errors.New("the server refused: " + strings.TrimSpace(strings.TrimPrefix(answer, "-ERR")))
}

// pop3 runs one POP3 connection: it sends every mail and deletes it.
func (s *session) pop3(conn net.Conn) error {
	c := &pop3Client{conn: conn, text: textproto.NewConn(conn)}
	if _, err := c.command(""); err != nil {
		return err
	}
	if want, _ := s.wantStartTLS(true); want {
		if _, err := c.command("STLS"); err == nil {
			secure := tls.Client(conn, s.account.TLS())
			if err := secure.HandshakeContext(s.ctx); err != nil {
				return err
			}
			c = &pop3Client{conn: secure, text: textproto.NewConn(secure)}
		} else if s.startTLS == "required" {
			return errNoStartTLS
		}
	}
	if err := s.loginPOP3(c); err != nil {
		return err
	}
	return s.exclusively(func() error { return s.fetchPOP3(c) })
}

func (s *session) loginPOP3(c *pop3Client) error {
	switch s.account.Auth {
	case mailutil.AuthBasic:
		if strings.ContainsAny(s.account.User+s.account.Password, "\r\n") {
			return errors.New("the user or the password holds a line break")
		}
		if _, err := c.command("USER " + s.account.User); err != nil {
			return err
		}
		_, err := c.command("PASS " + s.account.Password)
		return err
	case mailutil.AuthOAuth:
		response, err := s.account.OAuthResponse(s.msg)
		if err != nil {
			return err
		}
		if err := c.text.PrintfLine("AUTH XOAUTH2"); err != nil {
			return err
		}
		if answer, err := c.text.ReadLine(); err != nil {
			return err
		} else if !strings.HasPrefix(answer, "+") {
			return errors.New("the server refused: " + answer)
		}
		_, err = c.command(base64.StdEncoding.EncodeToString(response))
		return err
	}
	return nil
}

func (s *session) fetchPOP3(c *pop3Client) error {
	stat, err := c.command("STAT")
	if err != nil {
		return err
	}
	count, _, _ := strings.Cut(stat, " ")
	total, err := strconv.Atoi(count)
	if err != nil {
		return fmt.Errorf("unexpected answer from the server: %q", stat)
	}
	if total > 0 {
		s.rt.Status(registry.Status{Fill: "blue", Shape: "dot", Text: "fetching"})
	}
	for i := 1; i <= total; i++ {
		if _, err := c.command("RETR " + strconv.Itoa(i)); err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(c.text.DotReader(), maxMailSize+1))
		if err != nil {
			return err
		}
		if len(raw) > maxMailSize {
			return fmt.Errorf("mail %d is too large", i)
		}
		if err := s.deliver(raw); err != nil {
			if s.ctx.Err() != nil {
				break // the mail sent so far is deleted by QUIT, if it still gets through
			}
			s.rt.Error(fmt.Errorf("e-mail in: mail %d: %w", i, err), nil)
			continue
		}
		if _, err := c.command("DELE " + strconv.Itoa(i)); err != nil {
			return err
		}
	}
	// Only QUIT makes the server delete.
	_, err = c.command("QUIT")
	return err
}
