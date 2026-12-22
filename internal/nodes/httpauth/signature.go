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
)

const defaultTolerance = 5 * time.Minute

// signatureChecker checks the signature of webhooks: an HMAC of the body
// or, with a timestamp header, of "<timestamp>.<body>".
type signatureChecker struct {
	secret     []byte
	header     string
	timeHeader string
	tolerance  time.Duration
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
	if len(s.secret) == 0 {
		return nil, errors.New("the secret for the signature is not set")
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

func (s *signatureChecker) check(h http.Header, body []byte) error {
	given := h.Get(s.header)
	if given == "" {
		return errors.New("no signature")
	}
	mac := hmac.New(s.hash, s.secret)
	if s.timeHeader != "" {
		stamp := h.Get(s.timeHeader)
		at, err := parseTimestamp(stamp)
		if err != nil {
			return err
		}
		if age := s.now().Sub(at); age > s.tolerance || age < -s.tolerance {
			return errors.New("the timestamp is too far from this server's time")
		}
		mac.Write([]byte(stamp + "."))
	} else if len(body) == 0 {
		// The same signature for ever, on every endpoint of the profile.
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
