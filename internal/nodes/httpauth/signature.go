package httpauth

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
)

const defaultTolerance = 5 * time.Minute

// What a signature covers.
const (
	signedBody    = "body"    // <body>, as webhooks do
	signedRequest = "request" // <METHOD> <path?query>\n<body>
)

// signatureChecker checks the signature of webhooks: an HMAC of the body
// or the whole request; with a timestamp header, "<timestamp>." goes first.
type signatureChecker struct {
	secret     []byte
	header     string
	timeHeader string
	tolerance  time.Duration
	request    bool // method and address are signed, too
	hash       func() hash.Hash
	now        func() time.Time
}

func newSignatureChecker(c settings) (*signatureChecker, error) {
	s := &signatureChecker{
		secret:     []byte(strings.TrimSpace(c.Secret)),
		header:     strings.TrimSpace(c.SigHeader),
		timeHeader: strings.TrimSpace(c.TimeHeader),
		tolerance:  time.Duration(c.ToleranceSec * float64(time.Second)),
		now:        time.Now,
	}
	switch {
	case len(s.secret) == 0:
		return nil, errors.New("the secret for the signature is not set")
	case len(s.secret) < minKeyLength:
		// Whoever sees one signed request can guess offline.
		return nil, fmt.Errorf("the secret for the signature needs at least %d characters", minKeyLength)
	}
	switch c.Signed {
	case "", signedBody:
	case signedRequest:
		s.request = true
	default:
		return nil, fmt.Errorf("unknown signed content %q", c.Signed)
	}
	if s.header == "" {
		s.header = "X-Signature"
	}
	if s.tolerance <= 0 {
		s.tolerance = defaultTolerance
	}
	switch c.Algorithm {
	case "", "sha256":
		s.hash = sha256.New
	case "sha512":
		s.hash = sha512.New
	case "sha1":
		s.hash = sha1.New // still sent by some services; sound as an HMAC
	default:
		return nil, fmt.Errorf("unknown algorithm %q", c.Algorithm)
	}
	return s, nil
}

// signedMessage is a request whose signature waits for the body.
type signedMessage struct {
	mac   hash.Hash
	given string
	empty bool // an empty body is fine
}

// begin checks what can be checked without the body.
func (s *signatureChecker) begin(r *http.Request) (*signedMessage, error) {
	given := r.Header.Get(s.header)
	if given == "" {
		return nil, httpserver.NoCredentials("no signature")
	}
	m := &signedMessage{mac: hmac.New(s.hash, s.secret), given: given}
	if s.timeHeader != "" {
		stamp := r.Header.Get(s.timeHeader)
		at, err := parseTimestamp(stamp)
		if err != nil {
			return nil, httpserver.Denied(err.Error())
		}
		if age := s.now().Sub(at); age > s.tolerance || age < -s.tolerance {
			return nil, httpserver.Denied("the timestamp is too far from this server's time")
		}
		m.empty = true
		m.mac.Write([]byte(stamp + "."))
	}
	if s.request {
		m.mac.Write([]byte(r.Method + " " + r.URL.RequestURI() + "\n"))
	}
	return m, nil
}

func (m *signedMessage) check(body []byte) error {
	mac, given := m.mac, m.given
	if len(body) == 0 && !m.empty {
		// The same signature for ever.
		return errors.New("an empty body needs a signed timestamp")
	}
	mac.Write(body)
	want := mac.Sum(nil)

	// Hex or base64, with or without the "sha256=" some services put first.
	if name, rest, ok := strings.Cut(given, "="); ok && rest != "" && strings.HasPrefix(name, "sha") {
		given = rest
	}
	for _, decode := range []func(string) ([]byte, error){hex.DecodeString, base64.StdEncoding.DecodeString} {
		if sum, err := decode(given); err == nil && hmac.Equal(sum, want) {
			return nil
		}
	}
	return errors.New("wrong signature")
}

// parseTimestamp reads Unix seconds, Unix milliseconds or RFC 3339.
func parseTimestamp(v string) (time.Time, error) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n > 1e11 {
			return time.UnixMilli(n), nil
		}
		return time.Unix(n, 0), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Time{}, errors.New("no usable timestamp")
}
