package tracing

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxWaiting spans wait for the collector; more are given up.
	maxWaiting = 8192
	batchSize  = 512
	batchDelay = time.Second
	sendLimit  = 10 * time.Second
	// retryFor is how long one batch is tried again.
	retryFor     = time.Minute
	tracesPath   = "/v1/traces"
	maxAnswer    = 64 << 10
	firstRetryIn = time.Second
	maxRetryIn   = 15 * time.Second
)

// Options say where the spans go.
type Options struct {
	// Endpoint is the address of the collector, such as http://collector:4318.
	// /v1/traces is added unless it ends with it.
	Endpoint string
	// Headers go with every request, such as a login.
	Headers map[string]string
	// CA is a PEM file with the authorities the collector's certificate may be
	// from; empty means those of the system.
	CA string
	// Sample is the share of the traces beginning here that are recorded,
	// 0 to 1.
	Sample float64
	// Resource describes this server, such as service.name.
	Resource map[string]string
	// Version of the program.
	Version string
}

// Check reports what is wrong with the options.
func (o Options) Check() error {
	if _, err := o.address(); err != nil {
		return err
	}
	if !(o.Sample >= 0 && o.Sample <= 1) {
		return fmt.Errorf("sample must be between 0 and 1, got %v", o.Sample)
	}
	for name, value := range o.Headers {
		if name == "" || strings.ContainsAny(name, " \t\r\n:") || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("header %q is not valid", name) // the value may be a secret
		}
	}
	_, err := o.authorities()
	return err
}

func (o Options) address() (string, error) {
	u, err := url.Parse(o.Endpoint)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("endpoint must be the address of a collector, such as http://collector:4318 (a login goes into headers)")
	}
	if u.Path = strings.TrimRight(u.Path, "/"); !strings.HasSuffix(u.Path, tracesPath) {
		u.Path += tracesPath
	}
	return u.String(), nil
}

func (o Options) authorities() (*x509.CertPool, error) {
	if o.CA == "" {
		return nil, nil
	}
	data, err := os.ReadFile(o.CA)
	if err != nil {
		return nil, fmt.Errorf("ca: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("ca: %s has no certificate in PEM form", o.CA)
	}
	return pool, nil
}

// Tracer makes spans and sends them.
type Tracer struct {
	address  string
	headers  map[string]string
	sample   float64
	client   *http.Client
	resource resource
	scope    scope

	waiting       chan *Span
	stop          chan struct{} // closed by Close
	stopOnce      sync.Once
	done          chan struct{} // closed when the exporter ended
	ctx           context.Context
	cancel        context.CancelFunc
	sent, dropped atomic.Uint64
	// down is set while the collector takes nothing. Only the exporter uses
	// it.
	down bool
}

// New starts a tracer. Close ends it.
func New(o Options) (*Tracer, error) {
	if err := o.Check(); err != nil {
		return nil, err
	}
	address, _ := o.address()
	pool, err := o.authorities()
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	t := &Tracer{
		address: address, headers: maps.Clone(o.Headers), sample: o.Sample,
		client: &http.Client{Transport: transport, Timeout: sendLimit, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // the headers are for this address only
		}},
		scope:   scope{Name: "github.com/GrimbiXcode/Go-RED", Version: o.Version},
		waiting: make(chan *Span, maxWaiting),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	for _, key := range slices.Sorted(maps.Keys(o.Resource)) {
		t.resource.Attributes = append(t.resource.Attributes, attribute{key, newValue(o.Resource[key])})
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	go t.run()
	return t, nil
}

// Counts returns how many spans the collector took and how many were given up.
func (t *Tracer) Counts() (sent, dropped uint64) {
	if t == nil {
		return 0, 0
	}
	return t.sent.Load(), t.dropped.Load()
}

// Close sends what still waits, until ctx ends. Spans that end later are given
// up.
func (t *Tracer) Close(ctx context.Context) {
	if t == nil {
		return
	}
	t.stopOnce.Do(func() { close(t.stop) })
	select {
	case <-t.done:
	case <-ctx.Done():
	}
	t.cancel()
	<-t.done
	t.client.CloseIdleConnections()
}

// add queues a span that ended. It never waits.
func (t *Tracer) add(s *Span) {
	select {
	case <-t.stop:
		t.dropped.Add(1)
		return
	default:
	}
	select {
	case t.waiting <- s:
	default:
		t.dropped.Add(1)
	}
}

func (t *Tracer) run() {
	defer close(t.done)
	for {
		batch, more := t.next()
		if len(batch) > 0 {
			t.export(batch)
		}
		if !more {
			return
		}
	}
}

// next collects a batch: a full one, or what came within batchDelay after the
// first span. more is false after the last one.
func (t *Tracer) next() (batch []*Span, more bool) {
	var late <-chan time.Time
	for len(batch) < batchSize {
		select {
		case s := <-t.waiting:
			batch = append(batch, s)
			if late == nil {
				timer := time.NewTimer(batchDelay)
				defer timer.Stop()
				late = timer.C
			}
		case <-late:
			return batch, true
		case <-t.stop:
			for len(batch) < batchSize {
				select {
				case s := <-t.waiting:
					batch = append(batch, s)
				default:
					return batch, false
				}
			}
		}
	}
	return batch, true
}

// export sends a batch, again and again for a while if the collector cannot
// take it now.
func (t *Tracer) export(batch []*Span) {
	body, err := t.encode(batch)
	if err != nil {
		t.lose(len(batch), err)
		return
	}
	until := time.Now().Add(retryFor)
	for wait := firstRetryIn; ; wait = min(2*wait, maxRetryIn) {
		rejected, again, err := t.post(body)
		if err == nil {
			t.sent.Add(uint64(max(len(batch)-rejected, 0)))
			t.dropped.Add(uint64(rejected))
			if t.down {
				t.down = false
				slog.Info("the collector takes traces again", "endpoint", t.address)
			}
			return
		}
		if !again || time.Now().Add(wait).After(until) || t.ctx.Err() != nil {
			t.lose(len(batch), err)
			return
		}
		t.complain(err)
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-t.stop:
			// The last tries follow each other quickly; Close ends them.
			timer.Stop()
			select {
			case <-time.After(100 * time.Millisecond):
			case <-t.ctx.Done():
			}
		}
	}
}

func (t *Tracer) lose(n int, err error) {
	t.dropped.Add(uint64(n))
	t.complain(err)
}

// complain says once that the collector takes nothing.
func (t *Tracer) complain(err error) {
	if !t.down {
		t.down = true
		slog.Warn("traces cannot be sent", "endpoint", t.address, "err", err)
	}
}

// post sends a request; again says that it may work later.
func (t *Tracer) post(body []byte) (rejected int, again bool, err error) {
	req, err := http.NewRequestWithContext(t.ctx, http.MethodPost, t.address, bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	for name, value := range t.headers {
		req.Header.Set(name, value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("User-Agent", "go-red")
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, true, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	refused := fmt.Errorf("the collector answered %s: %s", resp.Status, bytes.TrimSpace(answer[:min(len(answer), 200)]))
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return 0, true, refused
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return 0, false, refused
	}
	var result struct {
		PartialSuccess struct {
			RejectedSpans json.Number `json:"rejectedSpans"`
		} `json:"partialSuccess"`
	}
	if json.Unmarshal(answer, &result) == nil {
		rejected, _ = strconv.Atoi(result.PartialSuccess.RejectedSpans.String())
	}
	return max(rejected, 0), false, nil
}

// The JSON form of OTLP: IDs as hex digits, 64-bit numbers as text.
type (
	payload struct {
		ResourceSpans []resourceSpans `json:"resourceSpans"`
	}
	resourceSpans struct {
		Resource   resource     `json:"resource"`
		ScopeSpans []scopeSpans `json:"scopeSpans"`
	}
	resource struct {
		Attributes []attribute `json:"attributes,omitempty"`
	}
	scopeSpans struct {
		Scope scope      `json:"scope"`
		Spans []spanJSON `json:"spans"`
	}
	scope struct {
		Name    string `json:"name"`
		Version string `json:"version,omitempty"`
	}
	spanJSON struct {
		TraceID      string      `json:"traceId"`
		SpanID       string      `json:"spanId"`
		ParentSpanID string      `json:"parentSpanId,omitempty"`
		Name         string      `json:"name"`
		Kind         Kind        `json:"kind"`
		Start        string      `json:"startTimeUnixNano"`
		End          string      `json:"endTimeUnixNano"`
		Attributes   []attribute `json:"attributes,omitempty"`
		Status       *statusJSON `json:"status,omitempty"`
	}
	statusJSON struct {
		Message string `json:"message,omitempty"`
		Code    int    `json:"code"`
	}
	attribute struct {
		Key   string `json:"key"`
		Value value  `json:"value"`
	}
	value struct {
		String *string  `json:"stringValue,omitempty"`
		Bool   *bool    `json:"boolValue,omitempty"`
		Int    *string  `json:"intValue,omitempty"`
		Double *float64 `json:"doubleValue,omitempty"`
	}
)

const statusError = 2

func newValue(v any) value {
	switch v := v.(type) {
	case bool:
		return value{Bool: &v}
	case int:
		s := strconv.Itoa(v)
		return value{Int: &s}
	case float64:
		return value{Double: &v}
	case string:
		v = shorten(v)
		return value{String: &v}
	default:
		s := shorten(fmt.Sprint(v))
		return value{String: &s}
	}
}

func (t *Tracer) encode(batch []*Span) ([]byte, error) {
	spans := make([]spanJSON, len(batch))
	for i, s := range batch {
		spans[i] = spanJSON{TraceID: s.trace, SpanID: s.id, ParentSpanID: s.parent, Name: s.name, Kind: s.kind,
			Start: strconv.FormatInt(s.start.UnixNano(), 10), End: strconv.FormatInt(s.end.UnixNano(), 10), Attributes: s.attributes}
		if s.failed {
			spans[i].Status = &statusJSON{Message: s.problem, Code: statusError}
		}
	}
	var b bytes.Buffer
	zip := gzip.NewWriter(&b)
	err := json.NewEncoder(zip).Encode(payload{[]resourceSpans{{Resource: t.resource, ScopeSpans: []scopeSpans{{Scope: t.scope, Spans: spans}}}}})
	if err = errors.Join(err, zip.Close()); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
