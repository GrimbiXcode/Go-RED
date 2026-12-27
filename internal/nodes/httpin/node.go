// Package httpin provides the "http in" node implementation - serves a
// (method, path) endpoint and emits one message per request, pairing it
// with a *ResponseHandle so a downstream "http response" node
// (internal/nodes/httpresponse) can complete it.
//
// Ports, routing and all checks before the flow sees a request (access
// profile, policy of the server, limits) are internal/nodes/httpserver's;
// this node turns a request that passed into a message. If nothing answers
// within ResponseTimeoutMs (default 30s) it answers 504 itself, so a flow
// that forgets to cannot leak connections.
package httpin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/msgschema"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

const defaultResponseTimeout = 30 * time.Second

// Node holds an HTTP-in node's configuration.
type Node struct {
	Method            string
	Path              string
	ResponseTimeoutMs int64
	// Listener and Auth are IDs of an http-listener and an http-auth node;
	// empty means the default port and no profile.
	Listener, Auth string
	// Roles the caller needs; SubjectParam is a path parameter that must be
	// the caller's name.
	Roles        []string
	SubjectParam string
	// Upload splits multipart forms into fields and files.
	Upload bool
	// SkipBodyParsing makes the body a buffer, as it came.
	SkipBodyParsing bool
	schema          *msgschema.Schema // of the body, nil without one
	doc             httpserver.Doc
	timing          timing // zero: usualTiming
}

// Start serves the endpoint until ctx is cancelled; every request still
// pending then is answered with a 503.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	mounted, err := n.mount(ctx, rt, out)
	if err != nil {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: err.Error()})
		return fmt.Errorf("http in: %w", err)
	}
	defer mounted.Unmount()
	if mounted.Closed() {
		rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "closed: no access profile"})
		rt.Error(fmt.Errorf("http in: %s", mounted.ClosedText()), nil)
	} else {
		rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "listening " + mounted.String()})
	}
	<-ctx.Done()
	return nil
}

func (n *Node) mount(ctx context.Context, rt *registry.NodeRuntime, out registry.Output) (*httpserver.Mounted, error) {
	listener, profile, err := httpserver.Resolve(rt.GetNode, n.Listener, n.Auth)
	if err != nil {
		return nil, err
	}
	ep := httpserver.Endpoint{
		NodeType:     "http in",
		Method:       n.Method,
		Path:         n.Path,
		Listener:     listener,
		Profile:      profile,
		Roles:        n.Roles,
		SubjectParam: n.SubjectParam,
		Doc:          n.doc,
		Handler:      func(w http.ResponseWriter, r *httpserver.Request) { n.handle(ctx, out, w, r) },
	}
	if rt != nil {
		ep.FlowID, ep.NodeID = rt.FlowID, rt.NodeID
	}
	return httpserver.Mount(ep)
}

// handle sends the request into the flow and waits for its answer. flowCtx
// ends when the flow stops.
func (n *Node) handle(flowCtx context.Context, out registry.Output, w http.ResponseWriter, r *httpserver.Request) {
	payload, files, ok := n.payload(w, r)
	if !ok {
		return
	}
	handle := newResponseHandle(w, r)
	if n.timing != (timing{}) {
		handle.timing = n.timing
	}
	req := map[string]interface{}{
		"method":  r.Method,
		"url":     r.URL.String(),
		"headers": headerToMap(r.FlowHeaders()),
		"cookies": cookiesToMap(r.Cookies()),
		"query":   queryToMap(r.URL.Query()),
		"params":  paramsToMap(r.Params),
		"ip":      r.Client.String(),
	}
	if files != nil {
		req["files"] = files
	}
	msg := registry.Msg{"payload": payload, "req": req, KeyResponseHandle: handle}
	if id := r.Identity; id != nil {
		msg["auth"] = id.Msg()
	}
	rt, _ := registry.RuntimeFromContext(flowCtx)
	span, next := rt.StartSpan(r.Header.Get("traceparent"), n.Method+" "+n.Path, tracing.Server)
	if next != "" {
		msg[registry.KeyTrace] = next
	}
	defer watch(span, r, handle, n.Path)()
	timeout := time.Duration(n.ResponseTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultResponseTimeout
	}

	// A full flow gets the time of a response to take the request.
	sendCtx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	defer context.AfterFunc(flowCtx, cancel)()
	if err := registry.SendWait(sendCtx, out, 0, msg); err != nil {
		w.Header().Set("Retry-After", "1")
		handle.Put(Reply{Status: http.StatusServiceUnavailable, Body: []byte("http in: the flow is busy")})
	}
	handle.serve(flowCtx, timeout)
}

// watch notes in the step of a trace that stands for the request how it is
// answered. The function returned ends the step.
func watch(span *tracing.Span, r *httpserver.Request, handle *ResponseHandle, path string) (end func()) {
	if span == nil {
		return func() {}
	}
	span.Set("http.request.method", r.Method)
	span.Set("http.route", path)
	var status atomic.Int64
	handle.OnReply(func(reply Reply) { status.Store(int64(max(reply.Status, http.StatusOK))) })
	return func() {
		switch code := int(status.Load()); {
		case code == 0 && r.Context().Err() != nil:
			span.Fail("the client left before there was an answer")
		case code == 0:
			span.Fail("the flow gave no answer")
		default:
			span.Set("http.response.status_code", code)
			if code >= 500 {
				span.Fail(http.StatusText(code))
			}
		}
		span.End(nil)
	}
}

func headerToMap(h http.Header) map[string]interface{} {
	out := make(map[string]interface{}, len(h))
	for k := range h {
		out[strings.ToLower(k)] = h.Get(k)
	}
	return out
}

// cookiesToMap undoes the encoding "http response" and Express use.
func cookiesToMap(cookies []*http.Cookie) map[string]interface{} {
	out := make(map[string]interface{}, len(cookies))
	for _, c := range cookies {
		if _, seen := out[c.Name]; seen {
			continue // the first is the most specific
		}
		if out[c.Name] = c.Value; strings.Contains(c.Value, "%") {
			if value, err := url.PathUnescape(c.Value); err == nil && utf8.ValidString(value) {
				out[c.Name] = value
			}
		}
	}
	return out
}

func queryToMap(values map[string][]string) map[string]interface{} {
	out := make(map[string]interface{}, len(values))
	for k, v := range values {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

func paramsToMap(params map[string]string) map[string]interface{} {
	out := make(map[string]interface{}, len(params))
	for k, v := range params {
		out[k] = v
	}
	return out
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	if err := httpserver.CheckPath(n.Path); err != nil {
		return fmt.Errorf("http in: %w", err)
	}
	if !slices.Contains(methods, n.Method) {
		return fmt.Errorf("http in: unknown method %q", n.Method)
	}
	return nil
}

var methods = []string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.Method = strings.ToUpper(c.String("method", ""))
	if n.Method == "" {
		n.Method = "GET"
	}
	n.Path = c.String("path", "")
	n.ResponseTimeoutMs = c.Int64("responseTimeoutMs", 0)
	n.Listener = c.String("listener", "")
	n.Auth = c.String("auth", "")
	n.Roles = base.TrimmedList(c.StringSlice("roles"))
	n.SubjectParam = strings.TrimPrefix(strings.TrimSpace(c.String("subjectParam", "")), ":")
	n.Upload = c.Bool("upload", false)
	n.SkipBodyParsing = c.Bool("skipBodyParsing", false)
	n.schema = nil
	if text := strings.TrimSpace(c.String("schema", "")); text != "" {
		schema, err := msgschema.Compile(text)
		if err != nil {
			return fmt.Errorf("http in: JSON schema: %w", err)
		}
		n.schema = schema
	}
	n.doc = httpserver.Doc{Hidden: c.Bool("hidden", false), Summary: strings.TrimSpace(c.String("summary", "")), Details: strings.TrimSpace(c.String("details", "")),
		Body: strings.TrimSpace(c.String("schema", "")), Answer: strings.TrimSpace(c.String("answerSchema", "")), Upload: n.Upload}
	if n.doc.Answer != "" {
		if _, err := msgschema.Compile(n.doc.Answer); err != nil {
			return fmt.Errorf("http in: JSON schema of the answer: %w", err)
		}
	}
	return n.Validate()
}

const documentation = "API description"

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("http in", func() registry.Node {
		return &Node{Method: "GET"}
	}, registry.NodeMetadata{
		ID:          "http in",
		Type:        "http in",
		Name:        "HTTP in",
		Description: "Creates an HTTP endpoint and sends one message per request",
		Category:    "network",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per matching HTTP request", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"method": {
					Type:    "string",
					Default: "GET",
					Enum:    methods,
					Label:   "Method",
					Order:   1,
					Widget:  "select",
				},
				"path": {
					Type:        "string",
					Default:     "",
					Label:       "Path",
					Order:       2,
					Widget:      "text",
					Placeholder: "/users/:id",
				},
				"listener":     httpserver.ListenerProperty(3),
				"auth":         httpserver.AuthProperty(4),
				"roles":        httpserver.RolesProperty(5),
				"subjectParam": httpserver.SubjectProperty(6),
				"upload": {
					Type:    "boolean",
					Default: false,
					Label:   "Accept file uploads",
					Group:   "Request",
					Order:   7,
					Widget:  "boolean",
				},
				"schema": {
					Type:        "string",
					Default:     "",
					Label:       "JSON schema of the body",
					Group:       "Request",
					Order:       8,
					Widget:      "code",
					Language:    "json",
					Description: "Other bodies are refused",
				},
				"skipBodyParsing": {
					Type:        "boolean",
					Default:     false,
					Label:       "Body as a buffer",
					Group:       "Request",
					Order:       9,
					Widget:      "boolean",
					Description: "Exactly as it came, also JSON and forms",
				},
				"responseTimeoutMs": {
					Type:    "number",
					Default: float64(30000),
					Min:     base.FloatPtr(1),
					Label:   "Response timeout",
					Group:   "Request",
					Order:   10,
					Widget:  "duration",
					Unit:    "ms",
				},
				"summary": {Type: "string", Default: "", Label: "What it is for", Placeholder: "All open orders", Group: documentation, Order: 11, Widget: registry.WidgetText,
					Description: "For the \"openapi\" node"},
				"details": {Type: "string", Default: "", Label: "Details", Group: documentation, Order: 12, Widget: registry.WidgetTextarea},
				"answerSchema": {Type: "string", Default: "", Label: "JSON schema of the answer", Group: documentation, Order: 13, Widget: registry.WidgetCode, Language: "json",
					Description: "Only described, not checked"},
				"hidden": {Type: "boolean", Default: false, Label: "Leave out of the description", Group: documentation, Order: 14, Widget: registry.WidgetBoolean},
			},
			Required: []string{"path"},
		},
		Help: helpText,
		Icon: "cloud-download",
		Tags: []string{"network", "http", "server", "endpoint"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = "**Creates an HTTP endpoint.** Requests to the path become messages with `msg.payload` (body) and `msg.req` (headers, cookies, query, params, ip). Wire an `http response` node to answer; otherwise the request times out.\n\n" +
	"`:id` in a path is a parameter: `/users/:id`. `*` at the end stands for the rest, `msg.req.params[\"0\"]`. Two endpoints cannot have the same method and path. `GET` also answers `HEAD`.\n\n" +
	"**Access.** The profile (`http-auth`) says who may call; without one the endpoint stays closed unless the server's administrator allows its path. The flow finds the caller in `msg.auth` (`method`, `subject`, `scopes`, `claims`). *Required roles* and *Caller must be* narrow it further: with `/machines/:id/state` and `:id`, press-07 only gets to `/machines/press-07/state`. The listener (`http-listener`) sets port and TLS.\n\n" +
	"**Request.** With *Accept file uploads*, the fields of a form are the payload and its files `msg.req.files` (`fieldname`, `originalname`, `mimetype`, `size`, `buffer`). JSON becomes an object, other text stays text, and what is neither becomes a buffer; *Body as a buffer* gives every body exactly as it came, for example to check a signature. A body that is too large is answered with 413, one that does not match the JSON schema with 422 and the reasons."
