// Package logtail keeps the last lines of the server's log in memory, for
// somebody who looks at them from elsewhere.
package logtail

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// maxText is how much of one line is kept.
const maxText = 4096

// Entry is a line of the log.
type Entry struct {
	// ID counts the lines since the start.
	ID    uint64
	Time  time.Time
	Level slog.Level
	Text  string
	// Attributes are written as key=value.
	Attributes string
}

// Tail has the last lines.
type Tail struct {
	size int
	hide map[string]bool

	mu      sync.Mutex
	text    bytes.Buffer
	entries []Entry
	next    uint64
	readers map[int]func(Entry)
	reader  int
}

// New returns a Tail for size lines. It does not keep the values of the
// attributes named in hide.
func New(size int, hide ...string) *Tail {
	t := &Tail{size: size, hide: map[string]bool{}, readers: map[int]func(Entry){}}
	for _, key := range hide {
		t.hide[key] = true
	}
	return t
}

// Handler passes everything on to next and keeps it, except for the
// attributes always, which are the same in every line.
func (t *Tail) Handler(next slog.Handler, always ...slog.Attr) slog.Handler {
	text := slog.NewTextHandler(&t.text, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && (a.Key == slog.LevelKey || a.Key == slog.MessageKey) {
			return slog.Attr{}
		}
		if t.hide[a.Key] {
			return slog.String(a.Key, "…")
		}
		return a
	}})
	if len(always) > 0 {
		next = next.WithAttrs(always)
	}
	return &handler{tail: t, next: next, text: text}
}

type handler struct {
	tail       *Tail
	next, text slog.Handler
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{tail: h.tail, next: h.next.WithAttrs(attrs), text: h.text.WithAttrs(attrs)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{tail: h.tail, next: h.next.WithGroup(name), text: h.text.WithGroup(name)}
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	h.tail.add(ctx, h.text, r)
	return h.next.Handle(ctx, r)
}

func (t *Tail) add(ctx context.Context, text slog.Handler, r slog.Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := Entry{ID: t.next, Time: r.Time, Level: r.Level, Text: shorten(r.Message)}
	r.Time = time.Time{} // leaves it out
	t.text.Reset()
	if text.Handle(ctx, r) == nil {
		e.Attributes = shorten(strings.TrimSpace(t.text.String()))
	}
	t.next++
	if len(t.entries) >= t.size {
		t.entries = append(t.entries[:0], t.entries[len(t.entries)-t.size+1:]...)
	}
	t.entries = append(t.entries, e)
	for _, fn := range t.readers {
		fn(e)
	}
}

// Read calls fn with up to last lines there are and then with every new one,
// until stop is called. fn must be quick and must not log.
func (t *Tail) Read(last int, fn func(Entry)) (stop func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range t.entries[max(0, len(t.entries)-last):] {
		fn(e)
	}
	id := t.reader
	t.reader++
	t.readers[id] = fn
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		delete(t.readers, id)
	}
}

func shorten(s string) string {
	if len(s) <= maxText {
		return s
	}
	cut := maxText
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
