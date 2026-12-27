// Package httprequest provides the "http request" node implementation -
// issues an outgoing HTTP request and returns the response.
//
// # Security
//
// This node lets a flow make arbitrary outgoing HTTP(S) requests - to
// whatever URL Url resolves to, which may be a fixed string or resolved
// from the message (msg/flow/global via typedvalue.Value, the same
// typed-input mechanism used throughout this codebase). Where it may go is
// the administrator's decision (hostguard.Policy, the settings flows.network
// and flows.denyNetwork): every address is checked when it is dialed, those
// of redirects included. By default that is everything but the metadata
// services of cloud providers and the server's own port.
//
// Besides:
//   - TimeoutMs bounds one request (headers + body), so a slow or wedged
//     server can't hang a node indefinitely. Repeating it (send.go) and
//     fetching page after page (paging.go) are bounded too.
//   - The response body is capped at maxResponseBytes (10 MiB); the rest
//     is discarded rather than buffered, bounding memory use against a
//     very large or malicious response.
//   - Redirects are capped at MaxRedirects (default 5) via
//     http.Client.CheckRedirect, rather than following net/http's default
//     unlimited-ish chain.
//   - TLS certificate verification is on by default; InsecureSkipVerify
//     must be explicitly set (or a referenced tls-config node's own
//     VerifyServerCert explicitly false) to disable it.
//
// Logging in is done by httpclient.Login: with what the node holds itself
// (AuthType basic, digest or bearer, as in Node-RED) or with a shared
// "http-login" profile. No login follows a redirect to another server.
package httprequest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	defaultTimeout      = 30 * time.Second
	maxResponseBytes    = 10 << 20 // 10 MiB
	defaultMaxRedirects = 5
	maxTimeout          = 24 * time.Hour
)

// AuthProfile is the AuthType that uses the "http-login" node Login; the
// others are methods of httpclient.
const AuthProfile = "profile"

// What becomes of the answer (Node.Return), Node-RED's names but the first.
const (
	ReturnAuto   = "auto" // parsed if it is JSON, else text or a buffer
	ReturnText   = "txt"
	ReturnBuffer = "bin"
	ReturnObject = "obj"
)

// Node holds an HTTP-request node's configuration.
type Node struct {
	// Client is the ID of an http-client node. Url is then a path below its
	// address, and its login, TLS configuration and proxy count instead of
	// those here.
	Client string
	// Url resolves to the request URL; usually a fixed string, optionally
	// msg/flow/global/env-sourced.
	Url typedvalue.Value
	// Method defaults to "GET".
	Method  string
	Headers map[string]string
	// Return is what msg.payload becomes; paging needs ReturnAuto and does
	// not look at it.
	Return string
	// TimeoutMs bounds one request; default 30s.
	TimeoutMs int64
	// MaxRedirects bounds the redirect chain; default 5.
	MaxRedirects int
	// TLS is an optional tls-config node ID.
	TLS string
	// Proxy is an optional http-proxy node ID.
	Proxy string
	// InsecureSkipVerify disables TLS certificate verification when TLS is
	// not set. Ignored if TLS is set (the referenced tls-config node's own
	// VerifyServerCert controls that instead).
	InsecureSkipVerify bool
	// AuthType is AuthProfile, or MethodNone (also ""), MethodBasic,
	// MethodDigest or MethodBearer of httpclient.
	AuthType string
	// User is the user name of basic and digest authentication.
	User string
	// Password is the password of basic and digest authentication and the
	// token of bearer authentication.
	Password string
	// Login is the ID of an http-login node (AuthProfile).
	Login string

	// Retries is how often a request is repeated that failed for a reason
	// that may pass; the wait starts at RetryDelayMs and doubles. A request
	// that may have had an effect is repeated only with RetryAll.
	Retries      int
	RetryDelayMs int64
	RetryAll     bool
	// FailOnStatus makes an answer other than 2xx an error (Node-RED's
	// senderr) instead of a message.
	FailOnStatus bool

	// Paging fetches the further pages of a list, see paging.go. PageNext
	// and PageItems are paths in the answer, PageParameter is a query
	// parameter.
	Paging                             string
	PageNext, PageParameter, PageItems string
	PageStart, MaxPages                int
	// PageEach sends every page as a part of a sequence.
	PageEach bool

	// buffered is set if there is a buffer in front (base.Buffer).
	buffered bool
}

// Start implements registry.Starter: a fixed URL flows may not connect to
// shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	if address := base.URLAddress(n.Url.Value); n.Url.Type == typedvalue.TypeString && address != "" {
		base.WarnTarget(ctx, address)
	}
	return nil
}

func (n *Node) timeout() time.Duration {
	if n.TimeoutMs <= 0 {
		return defaultTimeout
	}
	return time.Duration(min(n.TimeoutMs, maxTimeout.Milliseconds())) * time.Millisecond
}

func (n *Node) paged() bool { return n.Paging != "" && n.Paging != PagingNone }

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration {
	limit := time.Duration(n.Retries+1)*n.timeout() + time.Duration(n.Retries)*maxRetryDelay + time.Second
	if n.paged() {
		limit = max(limit, maxPagesTime)
	}
	return limit
}

// Receive resolves Url, issues the request (with msg.payload as the body
// for a method other than GET and HEAD), and sends msg on with
// payload/statusCode/headers set from the response.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if err := n.request(ctx, msg, out); err != nil {
		return fmt.Errorf("http request: %w", err)
	}
	return nil
}

func (n *Node) request(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rawURL, err := n.Url.Resolve(base.Resolver(ctx, msg))
	if err != nil {
		return err
	}
	urlStr, _ := rawURL.(string)
	if urlStr == "" {
		return n.fault(errors.New("url is empty"))
	}
	rt, _ := registry.RuntimeFromContext(ctx)
	c := &call{node: n, method: n.Method, timeout: n.timeout(), trace: registry.Traceparent(msg)}
	var address *url.URL
	if n.Client != "" {
		if c.shared, err = httpclient.FindShared(rt, n.Client); err != nil {
			return err
		}
		if address, err = c.shared.Address(urlStr); err != nil {
			return n.fault(err)
		}
	} else {
		if address, err = url.Parse(urlStr); err != nil {
			return n.fault(err)
		}
		if address.Scheme != "http" && address.Scheme != "https" || address.Host == "" {
			return n.fault(fmt.Errorf("%q is not the address of a web server: it starts with http:// or https://", urlStr))
		}
	}
	if c.method == "" {
		c.method = http.MethodGet
	}
	span := registry.SpanOf(ctx)
	span.SetKind(tracing.Client)
	span.Set("http.request.method", c.method)
	span.Set("server.address", address.Hostname())
	if c.method != http.MethodGet && c.method != http.MethodHead {
		if c.body, c.json, err = requestBodyBytes(msg["payload"]); err != nil {
			return registry.Permanent(err)
		}
	}

	transport, err := n.connect(rt, c)
	if err != nil {
		return err
	}
	if c.shared == nil {
		// The transport is made for this message; its connections (and the
		// two goroutines behind each) must not outlive it.
		defer transport.CloseIdleConnections()
	}
	maxRedirects := n.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	c.client = &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		c.login.Redirect(via[0], req)
		if c.shared != nil && !httpclient.SameServer(via[0].URL, req.URL) {
			for name := range c.shared.Headers {
				req.Header.Del(name) // may be a key
			}
		}
		return nil
	}}

	registry.AllowNext(ctx) // other requests need not wait for this answer
	if n.Paging == PagingNumber {
		address = withParameter(address, n.PageParameter, strconv.Itoa(n.PageStart))
	}
	got, err := c.send(ctx, address)
	if errors.Is(err, hostguard.ErrTargetNotReleased) {
		return n.fault(err)
	}
	if err != nil {
		return err
	}
	if later := n.buffered && mayWorkLater(got.status); later || n.FailOnStatus && (got.status < 200 || got.status > 299) {
		err := fmt.Errorf("the server answered %d %s", got.status, http.StatusText(got.status))
		if !later {
			err = registry.Permanent(err)
		}
		return err
	}
	// A refusal has no pages; the flow sees it as without paging.
	if n.paged() && got.status < 300 {
		return n.sendPages(ctx, c, got, address, msg, out)
	}
	got.describe(msg)
	payload, err := got.as(n.Return)
	if err != nil {
		if rt, ok := base.Runtime(ctx); ok {
			rt.Warn("http request: " + err.Error())
		}
	}
	msg["payload"] = payload
	out.Send(0, msg)
	return nil
}

// connect finds out how c logs in, and over what it goes.
func (n *Node) connect(rt *registry.NodeRuntime, c *call) (transport *http.Transport, err error) {
	if c.shared != nil {
		if c.login, err = c.shared.Login(); err != nil {
			return nil, err
		}
		return c.shared.Transport()
	}
	c.login = &httpclient.Login{Method: n.AuthType, User: n.User, Secret: n.Password}
	if n.AuthType == AuthProfile {
		if c.login, err = httpclient.FindLogin(rt, n.Login); err != nil {
			return nil, err
		}
	}
	return httpclient.Connection{TLS: n.TLS, Proxy: n.Proxy, Insecure: n.InsecureSkipVerify}.Transport(rt)
}

// fault marks an error about the address as the message's fault if it comes
// from there.
func (n *Node) fault(err error) error {
	if n.Url.Type == typedvalue.TypeString {
		return err
	}
	return registry.Permanent(err)
}

// requestBodyBytes is payload as the body of a request; encoded means that it
// was made JSON here.
func requestBodyBytes(payload interface{}) (body []byte, encoded bool, err error) {
	switch v := payload.(type) {
	case nil:
		return nil, false, nil
	case string:
		return []byte(v), false, nil
	case []byte:
		return v, false, nil
	case bool, float64:
		return []byte(fmt.Sprint(v)), false, nil
	default:
		if body, err = json.Marshal(v); err != nil {
			return nil, false, fmt.Errorf("payload cannot be encoded: %w", err)
		}
		return body, true, nil
	}
}

func isJSON(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "json")
}

func headerToMap(h http.Header) map[string]interface{} {
	out := make(map[string]interface{}, len(h))
	for k := range h {
		out[strings.ToLower(k)] = h.Get(k)
	}
	return out
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	switch n.Url.Type {
	case "":
		return fmt.Errorf("http request: url is required")
	}
	if n.MaxRedirects < 0 {
		return fmt.Errorf("http request: maxRedirects cannot be negative")
	}
	if n.TimeoutMs < 0 {
		return fmt.Errorf("http request: timeoutMs cannot be negative")
	}
	switch n.AuthType {
	case "", httpclient.MethodNone, httpclient.MethodBasic, httpclient.MethodDigest, httpclient.MethodBearer:
	case AuthProfile:
		if n.Login == "" {
			return fmt.Errorf("http request: no login profile is chosen")
		}
	default:
		return fmt.Errorf("http request: unknown authType %q", n.AuthType)
	}
	if n.Retries < 0 || n.Retries > maxRetries {
		return fmt.Errorf("http request: retries must be between 0 and %d", maxRetries)
	}
	if err := n.checkPaging(); err != nil {
		return fmt.Errorf("http request: %w", err)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Url = base.ParseValue(config["url"])
	n.Method = "GET"
	if v, ok := config["method"].(string); ok && v != "" {
		n.Method = strings.ToUpper(v)
	}
	n.Headers = nil
	if raw, ok := config["headers"].(map[string]interface{}); ok {
		n.Headers = make(map[string]string, len(raw))
		for k, v := range raw {
			if s, ok := v.(string); ok {
				n.Headers[k] = s
			}
		}
	}
	if v, ok := config["timeoutMs"].(float64); ok {
		n.TimeoutMs = int64(v)
	}
	if v, ok := config["maxRedirects"].(float64); ok {
		n.MaxRedirects = int(v)
	}
	if v, ok := config["tls"].(string); ok {
		n.TLS = v
	}
	if v, ok := config["proxy"].(string); ok {
		n.Proxy = v
	}
	if v, ok := config["insecureSkipVerify"].(bool); ok {
		n.InsecureSkipVerify = v
	}
	n.AuthType, _ = config["authType"].(string)
	n.User, _ = config["user"].(string)
	n.Password, _ = config["password"].(string)
	c := base.Config(config)
	n.Login = c.String("login", "")
	if n.Client = c.String("client", ""); n.Client != "" {
		n.AuthType = httpclient.MethodNone // what was entered before
	}
	n.buffered = c.Buffered()
	n.Retries, n.RetryDelayMs, n.RetryAll = c.Int("retries", 0), c.Int64("retryDelayMs", 0), c.Bool("retryAll", false)
	n.FailOnStatus = c.Bool("senderr", false)
	n.Return = c.String("ret", ReturnAuto)
	n.Paging = c.String("paging", PagingNone)
	n.PageNext, n.PageParameter, n.PageItems = strings.TrimSpace(c.String("pageNext", "")), strings.TrimSpace(c.String("pageParameter", "")), strings.TrimSpace(c.String("pageItems", ""))
	n.PageStart, n.MaxPages, n.PageEach = c.Int("pageStart", 1), c.Int("maxPages", 0), c.String("pageOutput", "all") == "each"
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	pages := &registry.Condition{Property: "paging", Values: []string{PagingLink, PagingURL, PagingToken, PagingNumber}}
	err := reg.RegisterFactory("http request", func() registry.Node {
		return &Node{Method: "GET"}
	}, registry.NodeMetadata{
		ID:          "http request",
		Type:        "http request",
		Name:        "HTTP request",
		Description: "Sends an HTTP request and returns the response",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message that triggers the request", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "payload=response body, statusCode, headers", Required: true},
		},
		Buffer: base.Buffer(nil),
		ConfigSchema: base.AddBuffer(registry.Schema{
			Properties: map[string]registry.Property{
				"client": {Type: "string", Default: "", Label: "Server", Group: "Request", Order: 1, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http-client"},
					Description: "Shared address, login and connections"},
				"method": {
					Type:    "string",
					Default: "GET",
					Enum:    []string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD"},
					Label:   "Method",
					Group:   "Request",
					Order:   2,
					Widget:  "select",
				},
				"url": {
					Type:       "object",
					Default:    map[string]interface{}{"type": "str", "value": ""},
					Label:      "URL",
					Group:      "Request",
					Order:      3,
					Widget:     "typedInput",
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"},
				},
				"headers": {
					Type:    "object",
					Default: map[string]interface{}{},
					Label:   "Headers",
					Group:   "Request",
					Order:   4,
					Widget:  "keyValue",
				},
				"timeoutMs": {
					Type:    "number",
					Default: float64(30000),
					Min:     base.FloatPtr(0),
					Label:   "Timeout",
					Group:   "Connection",
					Order:   5,
					Widget:  "duration",
					Unit:    "ms",
				},
				"maxRedirects": {
					Type:    "number",
					Default: float64(5),
					Min:     base.FloatPtr(0),
					Label:   "Maximum redirects",
					Group:   "Connection",
					Order:   6,
					Widget:  "number",
				},
				"tls": {
					Type:        "string",
					Default:     "",
					Label:       "TLS configuration",
					Group:       "Connection",
					Order:       7,
					Widget:      "nodeSelect",
					NodeTypes:   []string{"tls-config"},
					VisibleWhen: &registry.Condition{Property: "client", Values: []string{""}},
				},
				"proxy": {
					Type:        "string",
					Default:     "",
					Label:       "Proxy",
					Group:       "Connection",
					Order:       8,
					Widget:      "nodeSelect",
					NodeTypes:   []string{"http proxy"},
					VisibleWhen: &registry.Condition{Property: "client", Values: []string{""}},
				},
				"insecureSkipVerify": {
					Type:    "boolean",
					Default: false,
					Label:   "Accept any certificate (insecure)",
					Group:   "Connection",
					Order:   9,
					Widget:  "boolean",
					// A tls-config node decides itself.
					VisibleWhen: &registry.Condition{Property: "tls", Values: []string{""}},
				},
				"authType": {
					Type:        "string",
					Default:     httpclient.MethodNone,
					Label:       "Authentication",
					VisibleWhen: &registry.Condition{Property: "client", Values: []string{""}},
					Group:       "Authentication",
					Order:       10,
					Widget:      "select",
					Options: []registry.Option{
						{Value: httpclient.MethodNone, Label: "None"}, {Value: AuthProfile, Label: "Shared login profile"}, {Value: httpclient.MethodBasic, Label: "Basic"},
						{Value: httpclient.MethodDigest, Label: "Digest"}, {Value: httpclient.MethodBearer, Label: "Bearer token"},
					},
				},
				"user": {
					Type:        "string",
					Default:     "",
					Label:       "User",
					Group:       "Authentication",
					Order:       11,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "authType", Values: []string{httpclient.MethodBasic, httpclient.MethodDigest}},
				},
				"password": {
					Type:        "string",
					Default:     "",
					Label:       "Password / token",
					Group:       "Authentication",
					Order:       12,
					Widget:      "credential",
					VisibleWhen: &registry.Condition{Property: "authType", Values: []string{httpclient.MethodBasic, httpclient.MethodDigest, httpclient.MethodBearer}},
				},
				"login": {Type: "string", Default: "", Label: "Login profile", Group: "Authentication", Order: 13, Widget: registry.WidgetNodeSelect,
					NodeTypes: []string{"http-login"}, VisibleWhen: &registry.Condition{Property: "authType", Values: []string{AuthProfile}}, Description: "API key, OAuth 2.0 or a password, shared by many nodes"},
				"ret": {Type: "string", Default: ReturnAuto, Label: "Payload", Group: "Answer", Order: 14, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: ReturnAuto, Label: "JSON parsed, else text or a buffer"},
					{Value: ReturnText, Label: "Text"},
					{Value: ReturnBuffer, Label: "Buffer"},
					{Value: ReturnObject, Label: "Parsed JSON, whatever the server calls it"},
				}, VisibleWhen: &registry.Condition{Property: "paging", Values: []string{"", PagingNone}}},
				"retries":      {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(maxRetries), Label: "Repeat up to", Group: "Repeat on failure", Order: 15, Widget: registry.WidgetNumber, Description: "If the server is away, overloaded or slow; 0 = never"},
				"retryDelayMs": {Type: "number", Default: float64(1000), Min: base.FloatPtr(0), Label: "First wait", Group: "Repeat on failure", Order: 16, Widget: registry.WidgetDuration, Unit: "ms", Description: "Doubles each time, up to a minute"},
				"retryAll": {Type: "boolean", Default: false, Label: "Also when POST or PATCH may have worked", Group: "Repeat on failure", Order: 17, Widget: registry.WidgetBoolean,
					Description: "Only if the server copes with the same request twice"},
				"senderr": {Type: "boolean", Default: false, Label: "An answer other than 2xx is an error", Group: "Repeat on failure", Order: 18, Widget: registry.WidgetBoolean,
					Description: "For catch and queue nodes, instead of passing the answer on"},
				"paging": {Type: "string", Default: PagingNone, Label: "Next page", Group: "Pages", Order: 19, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: PagingNone, Label: "Only one page"},
					{Value: PagingLink, Label: "From the Link header"},
					{Value: PagingURL, Label: "Address in the answer"},
					{Value: PagingToken, Label: "Token in the answer"},
					{Value: PagingNumber, Label: "Count up until a page is empty"},
				}},
				"pageNext": {Type: "string", Default: "", Label: "Where in the answer", Placeholder: "paging.next", Group: "Pages", Order: 20, Widget: registry.WidgetText,
					VisibleWhen: &registry.Condition{Property: "paging", Values: []string{PagingURL, PagingToken}}, Description: "Missing, empty or null: the last page"},
				"pageParameter": {Type: "string", Default: "", Label: "Query parameter", Placeholder: "page", Group: "Pages", Order: 21, Widget: registry.WidgetText,
					VisibleWhen: &registry.Condition{Property: "paging", Values: []string{PagingToken, PagingNumber}}},
				"pageStart": {Type: "number", Default: float64(1), Label: "First page", Group: "Pages", Order: 22, Widget: registry.WidgetNumber,
					VisibleWhen: &registry.Condition{Property: "paging", Values: []string{PagingNumber}}},
				"pageItems": {Type: "string", Default: "", Label: "List in the answer", Placeholder: "data.items", Group: "Pages", Order: 23, Widget: registry.WidgetText,
					VisibleWhen: pages, Description: "Empty: the answer is the list"},
				"pageOutput": {Type: "string", Default: "all", Label: "Send", Group: "Pages", Order: 24, Widget: registry.WidgetSelect, VisibleWhen: pages,
					Options: []registry.Option{{Value: "all", Label: "One message with the list of all pages"}, {Value: "each", Label: "One message per page"}}},
				"maxPages": {Type: "number", Default: float64(defaultMaxPages), Min: base.FloatPtr(1), Label: "Most pages", Group: "Pages", Order: 25, Widget: registry.WidgetNumber,
					VisibleWhen: pages, Description: "More are an error"},
			},
			Required: []string{"url"},
		}, 26, true),
		Help: "**Sends an HTTP request** and emits the response: `msg.payload` is the body (parsed if it is JSON, a buffer if it is neither that nor text, or as you choose), `msg.statusCode` and `msg.headers` the rest. `msg.payload` of the incoming message is sent as the request body for POST/PUT/PATCH; an object or array as JSON, with the matching `Content-Type` unless a header says otherwise.\n\n**Server.** If several nodes ask the same server, choose an `http-client`: it holds the first part of the address, the login, TLS and proxy for all of them, and the URL here is only the rest, for example `/orders?open=1`. The nodes share its connections, and if the server is down their requests fail at once instead of waiting.\n\n**Authentication.** A *shared login profile* (`http-login`) offers API keys and OAuth 2.0, and is entered once for many nodes. *Digest* answers the challenge of the server, *Bearer token* sends the token. No login follows a redirect to another server.\n\n**Repeat on failure.** Repeated are requests that did not get through or were answered with 408, 429, 502, 503 or 504; if the server says how long to wait (`Retry-After`), that counts. A longer wait than a minute is not made. POST and PATCH are repeated only if the server certainly did not carry them out, unless you allow more. The timeout is for each try.\n\n**Pages.** Follows a list over several pages: `msg.payload` is one list with everything, `msg.pages` how many there were. *One message per page* suits long lists; the messages have `msg.parts`, and a `join` node knows when all are there. If a page is missing, the message ends as an error and never as a list that only looks complete. All pages together may take ten minutes.\n\n" + base.BufferHelp + "With the buffer, answers that may be better later count as not sent, whatever is set above: 401, 403, 407, 408, 421, 423, 425, 429 and all from 500 on. The others go on, or are an error of the message if *An answer other than 2xx is an error* is on. If the addresses come from messages, limit the attempts, so that one bad address does not hold up the rest.\n\nA chosen TLS configuration decides itself whether the certificate is checked; accept any certificate only for tests.\n\n" + base.NetworkHelp,
		Icon: "globe",
		Tags: []string{"network", "http", "request", "client"},
	})
	if err != nil {
		panic(err)
	}
}
