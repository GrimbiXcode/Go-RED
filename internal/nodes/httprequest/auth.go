package httprequest

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"net/http"
	"strings"
)

// Authentication types (Node.AuthType), as Node-RED's http request node
// offers them.
const (
	AuthNone   = "none"
	AuthBasic  = "basic"
	AuthDigest = "digest"
	AuthBearer = "bearer"
)

// authorize sets the Authorization header that needs no challenge: basic
// with User and Password, bearer with Password as the token.
func (n *Node) authorize(req *http.Request) {
	switch n.AuthType {
	case AuthBasic:
		req.SetBasicAuth(n.User, n.Password)
	case AuthBearer:
		req.Header.Set("Authorization", "Bearer "+n.Password)
	}
}

// digestRetry answers a 401 with a Digest challenge: it returns a copy of
// req that carries the answer, or nil when resp is no such challenge.
func (n *Node) digestRetry(req *http.Request, resp *http.Response) (*http.Request, error) {
	if n.AuthType != AuthDigest || resp.StatusCode != http.StatusUnauthorized {
		return nil, nil
	}
	var challenge map[string]string
	for _, h := range resp.Header.Values("WWW-Authenticate") {
		if scheme, rest, _ := strings.Cut(strings.TrimSpace(h), " "); strings.EqualFold(scheme, "Digest") {
			challenge = parseAuthParams(rest)
			break
		}
	}
	if challenge == nil {
		return nil, nil
	}
	cnonce := make([]byte, 8)
	if _, err := rand.Read(cnonce); err != nil {
		return nil, err
	}
	header, err := digestAuthorization(challenge, n.User, n.Password, req.Method, req.URL.RequestURI(), hex.EncodeToString(cnonce))
	if err != nil {
		return nil, err
	}
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		if retry.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	retry.Header.Set("Authorization", header)
	return retry, nil
}

// digestAuthorization computes the Authorization header answering a
// Digest challenge (RFC 7616, and RFC 2617 without qop) for the first
// request with this nonce (nc 00000001).
func digestAuthorization(challenge map[string]string, user, password, method, uri, cnonce string) (string, error) {
	algorithm := challenge["algorithm"]
	if algorithm == "" {
		algorithm = "MD5"
	}
	var newHash func() hash.Hash
	upper := strings.ToUpper(algorithm)
	switch strings.TrimSuffix(upper, "-SESS") {
	case "MD5":
		newHash = md5.New
	case "SHA-256":
		newHash = sha256.New
	default:
		return "", fmt.Errorf("digest algorithm %q is not supported", algorithm)
	}
	h := func(s string) string {
		d := newHash()
		d.Write([]byte(s))
		return hex.EncodeToString(d.Sum(nil))
	}
	realm, nonce := challenge["realm"], challenge["nonce"]
	ha1 := h(user + ":" + realm + ":" + password)
	if strings.HasSuffix(upper, "-SESS") {
		ha1 = h(ha1 + ":" + nonce + ":" + cnonce)
	}
	ha2 := h(method + ":" + uri)

	qop := ""
	for _, q := range strings.Split(challenge["qop"], ",") {
		if strings.TrimSpace(q) == "auth" {
			qop = "auth"
		}
	}
	if challenge["qop"] != "" && qop == "" {
		return "", fmt.Errorf("digest qop %q is not supported", challenge["qop"])
	}
	const nc = "00000001"
	var response string
	if qop != "" {
		response = h(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	} else {
		response = h(ha1 + ":" + nonce + ":" + ha2)
	}

	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	parts := []string{
		"username=" + quote(user),
		"realm=" + quote(realm),
		"nonce=" + quote(nonce),
		"uri=" + quote(uri),
		"algorithm=" + algorithm,
		"response=" + quote(response),
	}
	if qop != "" {
		parts = append(parts, "qop="+qop, "nc="+nc, "cnonce="+quote(cnonce))
	}
	if opaque, ok := challenge["opaque"]; ok {
		parts = append(parts, "opaque="+quote(opaque))
	}
	return "Digest " + strings.Join(parts, ", "), nil
}

// parseAuthParams parses the comma-separated name=value pairs of an
// authentication challenge; values may be quoted strings with escapes.
// Names are lower-cased.
func parseAuthParams(s string) map[string]string {
	params := map[string]string{}
	for {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			return params
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return params
		}
		name := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = strings.TrimLeft(s[eq+1:], " \t")
		var value strings.Builder
		if strings.HasPrefix(s, `"`) {
			i := 1
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				value.WriteByte(s[i])
			}
			s = s[min(i+1, len(s)):]
		} else {
			end := strings.IndexByte(s, ',')
			if end < 0 {
				end = len(s)
			}
			value.WriteString(strings.TrimSpace(s[:end]))
			s = s[end:]
		}
		params[name] = value.String()
	}
}
