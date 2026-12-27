// Package tracetest is a collector of traces for tests.
package tracetest

import (
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/tracing"
)

// Span is a step as the collector got it.
type Span struct {
	TraceID      string       `json:"traceId"`
	SpanID       string       `json:"spanId"`
	ParentSpanID string       `json:"parentSpanId"`
	Name         string       `json:"name"`
	Kind         tracing.Kind `json:"kind"`
	Start        int64        `json:"startTimeUnixNano,string"`
	End          int64        `json:"endTimeUnixNano,string"`
	Attributes   []struct {
		Key   string         `json:"key"`
		Value map[string]any `json:"value"`
	} `json:"attributes"`
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
}

// Get returns an attribute, nil if there is none. Whole numbers are texts, as
// OTLP writes them.
func (s Span) Get(key string) any {
	for _, a := range s.Attributes {
		if a.Key == key {
			for _, v := range a.Value {
				return v
			}
		}
	}
	return nil
}

// Collector takes traces.
type Collector struct {
	URL string
	// Answer, if set, may answer a request itself; it returns true then.
	Answer func(w http.ResponseWriter, r *http.Request) bool

	mu       sync.Mutex
	spans    []Span
	resource map[string]string
	arrived  chan struct{}
}

// Start starts a collector that ends with the test.
func Start(t testing.TB, answer func(http.ResponseWriter, *http.Request) bool) *Collector {
	c := &Collector{Answer: answer, resource: map[string]string{}, arrived: make(chan struct{}, 1)}
	server := httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(server.Close)
	c.URL = server.URL
	return c
}

func (c *Collector) serve(w http.ResponseWriter, r *http.Request) {
	if c.Answer != nil && c.Answer(w, r) {
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "not a trace", http.StatusBadRequest)
		return
	}
	body, err := gzip.NewReader(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var got struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []struct {
					Key   string
					Value struct{ StringValue string }
				}
			}
			ScopeSpans []struct{ Spans []Span }
		}
	}
	if err := json.NewDecoder(body).Decode(&got); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	for _, r := range got.ResourceSpans {
		for _, a := range r.Resource.Attributes {
			c.resource[a.Key] = a.Value.StringValue
		}
		for _, s := range r.ScopeSpans {
			c.spans = append(c.spans, s.Spans...)
		}
	}
	c.mu.Unlock()
	select {
	case c.arrived <- struct{}{}:
	default:
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{}"))
}

// Resource describes the server the spans came from.
func (c *Collector) Resource() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resource
}

// Spans waits for at least n spans and returns them by name, with the last one
// of each name.
func (c *Collector) Spans(t testing.TB, n int) map[string]Span {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		c.mu.Lock()
		if len(c.spans) >= n {
			byName := map[string]Span{}
			for _, s := range c.spans {
				byName[s.Name] = s
			}
			c.mu.Unlock()
			return byName
		}
		got := len(c.spans)
		c.mu.Unlock()
		select {
		case <-c.arrived:
		case <-timeout:
			t.Fatalf("only %d of %d spans came", got, n)
		}
	}
}

// Tracer returns a tracer for the collector, which ends with the test.
func (c *Collector) Tracer(t testing.TB, sample float64) *tracing.Tracer {
	t.Helper()
	tracer, err := tracing.New(tracing.Options{Endpoint: c.URL, Sample: sample, Resource: map[string]string{"service.name": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tracer.Close(t.Context()) })
	return tracer
}
