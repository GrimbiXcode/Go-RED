package tracing_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/tracing/tracetest"
)

const remote = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestValid(t *testing.T) {
	assert.True(t, tracing.Valid(remote))
	assert.True(t, tracing.Valid("01"+remote[2:]+"-more"), "a later version")
	for name, text := range map[string]string{
		"empty":        "",
		"short":        remote[:54],
		"longer":       remote + "-more",
		"version ff":   "ff" + remote[2:],
		"capitals":     strings.ToUpper(remote),
		"no trace":     "00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01",
		"no span":      "00-4bf92f3577b34da6a3ce929d0e0e4736-" + strings.Repeat("0", 16) + "-01",
		"a line break": "01" + remote[2:] + "-a\r\nX: y",
	} {
		assert.False(t, tracing.Valid(text), name)
	}
}

func TestTrace(t *testing.T) {
	c := tracetest.Start(t, nil)
	tracer := c.Tracer(t, 1)
	first, next := tracer.Start("", "first", tracing.Server)
	first.Set("text", "a")
	first.Set("text", "b")
	first.Set("count", 3)
	first.Set("ok", true)
	second, last := tracer.Start(next, "second", tracing.Internal)
	second.End(errors.New(strings.Repeat("ä", 2000)))
	second.End(nil)
	first.End(nil)
	first.Set("late", "x")
	far, _ := tracer.Start(remote, "far", tracing.Consumer)
	far.End(nil)

	got := c.Spans(t, 3)
	assert.Equal(t, "test", c.Resource()["service.name"])
	a, b := got["first"], got["second"]
	assert.Equal(t, a.TraceID, first.TraceID())
	assert.Equal(t, a.TraceID, b.TraceID)
	assert.Empty(t, a.ParentSpanID)
	assert.Equal(t, a.SpanID, b.ParentSpanID)
	assert.Equal(t, "00-"+b.TraceID+"-"+b.SpanID+"-01", last)
	assert.Equal(t, tracing.Server, a.Kind)
	assert.Equal(t, "b", a.Get("text"))
	assert.Equal(t, "3", a.Get("count"))
	assert.Equal(t, true, a.Get("ok"))
	assert.Nil(t, a.Get("late"))
	assert.LessOrEqual(t, a.Start, a.End)
	assert.Zero(t, a.Status.Code)
	assert.Equal(t, 2, b.Status.Code)
	assert.Equal(t, strings.Repeat("ä", 500)+"…", b.Status.Message)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", got["far"].TraceID)
	assert.Equal(t, "00f067aa0ba902b7", got["far"].ParentSpanID)
}

// A trace is recorded as a whole or not at all, also across servers.
func TestTrace_NotRecorded(t *testing.T) {
	c := tracetest.Start(t, nil)
	never, always := c.Tracer(t, 0), c.Tracer(t, 1)
	span, next := never.Start("", "first", tracing.Internal)
	assert.Nil(t, span)
	assert.True(t, tracing.Valid(next))
	span.Set("a", 1)
	span.End(nil)
	span, after := always.Start(next, "second", tracing.Internal)
	assert.Nil(t, span)
	assert.Equal(t, next, after)
	span, _ = never.Start(remote, "recorded there", tracing.Internal)
	assert.NotNil(t, span)

	var none *tracing.Tracer
	span, next = none.Start("x", "", tracing.Internal)
	assert.Nil(t, span)
	assert.Equal(t, "x", next)
	none.Close(t.Context())
}

func TestExport_ComesAgain(t *testing.T) {
	var tries atomic.Int32
	c := tracetest.Start(t, func(w http.ResponseWriter, r *http.Request) bool {
		assert.Equal(t, "Bearer x", r.Header.Get("Authorization"))
		if tries.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	})
	tracer, err := tracing.New(tracing.Options{Endpoint: c.URL + "/v1/traces/", Sample: 1, Headers: map[string]string{"Authorization": "Bearer x"}})
	require.NoError(t, err)
	span, _ := tracer.Start("", "a", tracing.Internal)
	span.End(nil)
	c.Spans(t, 1)
	tracer.Close(t.Context())
	sent, dropped := tracer.Counts()
	assert.EqualValues(t, 1, sent)
	assert.Zero(t, dropped)
	late, _ := tracer.Start("", "late", tracing.Internal)
	late.End(nil)
	_, dropped = tracer.Counts()
	assert.EqualValues(t, 1, dropped)
}

func TestExport_Refused(t *testing.T) {
	var answer atomic.Pointer[func(http.ResponseWriter)]
	c := tracetest.Start(t, func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = io.Copy(io.Discard, r.Body)
		(*answer.Load())(w)
		return true
	})
	count := func(f func(http.ResponseWriter)) (sent, dropped uint64) {
		answer.Store(&f)
		tracer := c.Tracer(t, 1)
		for range 2 {
			span, _ := tracer.Start("", "a", tracing.Internal)
			span.End(nil)
		}
		tracer.Close(t.Context())
		return tracer.Counts()
	}
	sent, dropped := count(func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
	assert.Equal(t, [2]uint64{0, 2}, [2]uint64{sent, dropped})
	sent, dropped = count(func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"partialSuccess":{"rejectedSpans":"1"}}`)) })
	assert.Equal(t, [2]uint64{1, 1}, [2]uint64{sent, dropped})
	// The headers go to nobody else.
	sent, dropped = count(func(w http.ResponseWriter) {
		w.Header().Set("Location", "http://elsewhere.invalid/")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	assert.Equal(t, [2]uint64{0, 2}, [2]uint64{sent, dropped})
}

// A collector that does not answer holds up neither the flows nor the end.
func TestExport_Hangs(t *testing.T) {
	release := make(chan struct{})
	c := tracetest.Start(t, func(http.ResponseWriter, *http.Request) bool { <-release; return true })
	defer close(release)
	tracer, err := tracing.New(tracing.Options{Endpoint: c.URL, Sample: 1})
	require.NoError(t, err)
	const spans = 20000
	for range spans {
		span, _ := tracer.Start("", "a", tracing.Internal)
		span.End(nil)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	begun := time.Now()
	tracer.Close(ctx)
	assert.Less(t, time.Since(begun), 3*time.Second)
	_, dropped := tracer.Counts()
	assert.Positive(t, dropped)
	assert.LessOrEqual(t, dropped, uint64(spans))
}

func TestOptions(t *testing.T) {
	good := tracing.Options{Endpoint: "https://collector:4318/otlp", Sample: 0.5}
	assert.NoError(t, good.Check())
	noCert := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(noCert, []byte("x"), 0o600))
	for name, change := range map[string]func(*tracing.Options){
		"no scheme":        func(o *tracing.Options) { o.Endpoint = "collector:4318" },
		"another protocol": func(o *tracing.Options) { o.Endpoint = "grpc://collector:4317" },
		"a login":          func(o *tracing.Options) { o.Endpoint = "http://a:secret@collector" },
		"sample":           func(o *tracing.Options) { o.Sample = 2 },
		"header":           func(o *tracing.Options) { o.Headers = map[string]string{"A": "secret\r\nB: c"} },
		"ca missing":       func(o *tracing.Options) { o.CA = noCert + "x" },
		"ca empty":         func(o *tracing.Options) { o.CA = noCert },
	} {
		o := good
		change(&o)
		err := o.Check()
		if assert.Error(t, err, name) {
			assert.NotContains(t, err.Error(), "secret")
		}
		_, err = tracing.New(o)
		assert.Error(t, err, name)
	}
}
