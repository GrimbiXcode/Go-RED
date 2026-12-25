package httpresponse

import (
	"context"
	"fmt"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"golang.org/x/net/http/httpguts"
)

// What browsers may do with an answer (Node.Protection).
const (
	ProtectStandard = "standard"
	ProtectData     = "data"
	ProtectPage     = "page"
	ProtectOff      = "off"
)

func protection(kind string) http.Header {
	h := http.Header{}
	if kind == ProtectOff {
		return h
	}
	h.Set("X-Content-Type-Options", "nosniff")
	switch kind {
	case ProtectData:
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
		h.Set("Referrer-Policy", "no-referrer")
	case ProtectPage:
		h.Set("Content-Security-Policy", "frame-ancestors 'self'")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
	}
	return h
}

// connectionHeaders describe the connection or the length, which the server
// knows itself. They come along in msg.headers from "http request".
var connectionHeaders = []string{"Connection", "Content-Length", "Keep-Alive", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func setHeader(h http.Header, name string, values ...string) error {
	if !httpguts.ValidHeaderFieldName(name) {
		return fmt.Errorf("%q is not the name of a header", name)
	}
	for _, v := range values {
		if !httpguts.ValidHeaderFieldValue(v) {
			return fmt.Errorf("the header %s has characters that are not allowed", name)
		}
	}
	name = textproto.CanonicalMIMEHeaderKey(name)
	if !slices.Contains(connectionHeaders, name) {
		h[name] = values
	}
	return nil
}

// addMessageHeaders adds msg.headers. A list is a header that comes several
// times.
func addMessageHeaders(h http.Header, raw any) error {
	headers, _ := raw.(map[string]any)
	for name, value := range headers {
		var values []string
		list, ok := value.([]any)
		if !ok {
			list = []any{value}
		}
		for _, v := range list {
			switch v.(type) {
			case nil:
			case map[string]any, []any:
				return fmt.Errorf("the header %s is neither text nor a list of texts", name)
			default:
				values = append(values, base.ToString(v))
			}
		}
		if len(values) == 0 {
			continue
		}
		if err := setHeader(h, name, values...); err != nil {
			return err
		}
	}
	return nil
}

// Cookie is a cookie the node sets itself.
type Cookie struct {
	Name string
	// Value is resolved per message; nothing deletes the cookie.
	Value typedvalue.Value
	// Days it is kept; 0: until the browser closes.
	Days float64
	// Scripts may read it.
	Scripts bool
}

// addCookies adds the cookies of the node and those of msg.cookies, which has
// the form Node-RED uses: name -> value, null (delete) or an object with
// value and domain, path, maxAge (ms), expires, httpOnly, secure, sameSite.
// Unless told otherwise, scripts cannot read them, pages of other sites do
// not send them, and over TLS they stay there.
func (n *Node) addCookies(ctx context.Context, h http.Header, msg registry.Msg, encrypted bool) error {
	add := func(c *http.Cookie, value any) error {
		if value == nil {
			c.MaxAge, c.Expires = -1, time.Unix(1, 0)
		} else {
			c.Value = url.PathEscape(base.ToString(value))
		}
		if err := c.Valid(); err != nil {
			return fmt.Errorf("the cookie %q cannot be set: %w", c.Name, err)
		}
		h.Add("Set-Cookie", c.String())
		return nil
	}
	start := func(name string) *http.Cookie {
		return &http.Cookie{Name: name, Path: "/", HttpOnly: true, Secure: encrypted, SameSite: http.SameSiteLaxMode}
	}

	messages, _ := msg["cookies"].(map[string]any)
	for name, raw := range messages {
		if slices.ContainsFunc(n.Cookies, func(c Cookie) bool { return c.Name == name }) {
			continue
		}
		c, value := start(name), raw
		if options, ok := raw.(map[string]any); ok {
			value = options["value"]
			if err := cookieOptions(c, options); err != nil {
				return fmt.Errorf("the cookie %q: %w", name, err)
			}
		}
		if err := add(c, value); err != nil {
			return err
		}
	}
	resolver := base.Resolver(ctx, msg)
	for _, own := range n.Cookies {
		value, err := own.Value.Resolve(resolver)
		if err != nil {
			return fmt.Errorf("the cookie %q: %w", own.Name, err)
		}
		if value == "" {
			value = nil
		}
		c := start(own.Name)
		c.HttpOnly = !own.Scripts
		c.MaxAge = int(own.Days * 24 * 60 * 60)
		if err := add(c, value); err != nil {
			return err
		}
	}
	return nil
}

func cookieOptions(c *http.Cookie, options map[string]any) error {
	c.Domain, _ = options["domain"].(string)
	if path, _ := options["path"].(string); path != "" {
		c.Path = path
	}
	if v, ok := options["httpOnly"].(bool); ok {
		c.HttpOnly = v
	}
	if v, ok := options["secure"].(bool); ok {
		c.Secure = v
	}
	if ms, ok := base.ToFloat(options["maxAge"]); ok && options["maxAge"] != nil {
		if c.MaxAge = int(ms / 1000); c.MaxAge <= 0 {
			c.MaxAge = -1
		}
	}
	if v := options["expires"]; v != nil {
		at, err := typedvalue.ToTime(v)
		if err != nil {
			return fmt.Errorf("expires: %w", err)
		}
		c.Expires = at
	}
	switch v := options["sameSite"].(type) {
	case nil:
	case bool:
		c.SameSite = http.SameSiteDefaultMode
		if v {
			c.SameSite = http.SameSiteStrictMode
		}
	default:
		switch strings.ToLower(base.ToString(v)) {
		case "strict":
			c.SameSite = http.SameSiteStrictMode
		case "lax":
			c.SameSite = http.SameSiteLaxMode
		case "none":
			c.SameSite = http.SameSiteNoneMode
		default:
			return fmt.Errorf("sameSite is %s, not strict, lax or none", base.Quoted(v))
		}
	}
	return nil
}
