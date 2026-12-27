// Package tracing records how a message goes through the flows as spans of
// OpenTelemetry and sends them to a collector over OTLP/HTTP, as JSON.
//
// Every method of a nil *Tracer and a nil *Span does nothing, so callers need
// no checks: a nil Tracer is a server without tracing, a nil Span one that is
// not recorded.
package tracing

import (
	"encoding/binary"
	"encoding/hex"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kind is what a span is to other servers, with the numbers of OTLP.
type Kind int

const (
	Internal Kind = 1
	Server   Kind = 2 // answers a request
	Client   Kind = 3 // makes a request
	Producer Kind = 4 // hands a message to a broker
	Consumer Kind = 5 // got it from there
)

// maxText bounds texts of a span, such as an error.
const maxText = 1000

// Span is one step of a trace. It is safe for concurrent use; nothing changes
// it after End.
type Span struct {
	tracer            *Tracer
	trace, id, parent string
	name              string
	kind              Kind
	start, end        time.Time
	mu                sync.Mutex
	ended             bool
	attributes        []attribute
	failed            bool
	problem           string
}

// Start begins a span. parent is the traceparent of the step before, empty or
// invalid for the start of a trace. The text returned is the traceparent for
// what follows: the span's own, or, if the trace is not recorded, one that says
// so to all further steps.
func (t *Tracer) Start(parent, name string, kind Kind) (*Span, string) {
	if t == nil {
		return nil, parent
	}
	trace, before, recorded, ok := parse(parent)
	if ok && !recorded {
		return nil, parent
	}
	if !ok {
		trace, before = newID(16), ""
		if t.sample < 1 && rand.Float64() >= t.sample {
			return nil, format(trace, newID(8), false)
		}
	}
	s := &Span{tracer: t, trace: trace, id: newID(8), parent: before, name: name, kind: kind, start: time.Now()}
	return s, format(trace, s.id, true)
}

// Set notes something about the step: a string, a bool, an int or a float64.
func (s *Span) Set(key string, value any) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	for i := range s.attributes {
		if s.attributes[i].Key == key {
			s.attributes[i].Value = newValue(value)
			return
		}
	}
	s.attributes = append(s.attributes, attribute{key, newValue(value)})
}

// SetKind changes the kind.
func (s *Span) SetKind(kind Kind) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.kind = kind
	}
}

// Fail marks the step as failed without ending it.
func (s *Span) Fail(problem string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.failed, s.problem = true, shorten(problem)
	}
}

// End ends the step, as failed with an error, and hands it to the exporter. It
// never waits. Only the first call counts.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if err != nil {
		s.failed, s.problem = true, shorten(err.Error())
	}
	s.ended, s.end = true, time.Now()
	s.tracer.add(s)
}

// TraceID is the ID of the trace, empty if it is not recorded.
func (s *Span) TraceID() string {
	if s == nil {
		return ""
	}
	return s.trace
}

// Valid reports whether text is a traceparent, the form of the W3C.
func Valid(text string) bool {
	_, _, _, ok := parse(text)
	return ok
}

// parse reads "00-<trace>-<span>-<flags>". A later version may have more
// behind it.
func parse(text string) (trace, span string, recorded, ok bool) {
	if len(text) < 55 || text[2] != '-' || text[35] != '-' || text[52] != '-' {
		return "", "", false, false
	}
	version, flags := text[:2], text[53:55]
	trace, span = text[3:35], text[36:52]
	if !isHex(version) || version == "ff" || !isHex(trace) || !isHex(span) || !isHex(flags) {
		return "", "", false, false
	}
	if len(text) > 55 && (version == "00" || text[55] != '-' || len(text) > 512 || strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' })) {
		return "", "", false, false
	}
	if strings.Trim(trace, "0") == "" || strings.Trim(span, "0") == "" {
		return "", "", false, false
	}
	last, _ := hex.DecodeString(flags)
	return trace, span, last[0]&1 == 1, true
}

func isHex(s string) bool {
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func format(trace, span string, recorded bool) string {
	if recorded {
		return "00-" + trace + "-" + span + "-01"
	}
	return "00-" + trace + "-" + span + "-00"
}

// newID returns size random bytes as hex digits, never only zeros.
func newID(size int) string {
	b := make([]byte, 0, 16)
	for len(b) < size {
		b = binary.BigEndian.AppendUint64(b, rand.Uint64()|1)
	}
	return hex.EncodeToString(b)
}

func shorten(text string) string {
	if len(text) <= maxText {
		return text
	}
	text = text[:maxText]
	for !utf8.ValidString(text) && len(text) > maxText-utf8.UTFMax {
		text = text[:len(text)-1]
	}
	return text + "…"
}
