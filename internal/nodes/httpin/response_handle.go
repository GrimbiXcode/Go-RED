package httpin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
)

// KeyResponseHandle is the message key an "http in" node stores its
// *ResponseHandle under; "http response" (internal/nodes/httpresponse)
// reads it back out to complete the underlying HTTP request. It survives
// registry.CloneMsg along the way, which shares handle values instead of
// copying them.
const KeyResponseHandle = "_httpResponse"

const (
	// maxQueued is how many bytes of an answer in pieces may wait for a slow
	// client before the flow waits for it, or, with events, does without it.
	maxQueued = 1 << 20
	// writeChunk is sent at a time, each within the write timeout.
	writeChunk = 64 << 10
)

// timing is how closely answers that take long are watched.
type timing struct {
	write   time.Duration // for a client to take writeChunk
	beat    time.Duration // between signs of life of an event stream
	recheck time.Duration // between looks at the caller's credentials
}

var usualTiming = timing{write: 30 * time.Second, beat: 20 * time.Second, recheck: time.Minute}

// File is a file to answer with. The handle closes Content.
type File struct {
	Name     string // for the content type
	Modified time.Time
	Size     int64
	Content  io.ReadSeekCloser
}

// Reply is an answer or a piece of one. Status and Header count in the first
// piece only.
type Reply struct {
	Status int
	Header http.Header
	Body   []byte
	File   *File // instead of Body
	// More says that further pieces follow.
	More bool
	// Events makes it a stream that stays open while nothing happens.
	Events bool
}

type queued struct {
	Reply
	written chan struct{} // closed once it is
}

// ResponseHandle correlates an in-flight net/http request with the message
// that carries it through the flow, so a later node (possibly several
// hops and goroutines away) can answer it. What it is given is written by the
// goroutine that serves the request, never by the node.
type ResponseHandle struct {
	request *httpserver.Request
	w       http.ResponseWriter
	control *http.ResponseController
	timing  timing

	mu     sync.Mutex
	queue  []queued
	bytes  int  // in queue
	begun  bool // something was put
	ended  bool // no further piece is taken
	onDone []func()
	// onReply hears of the first piece of the answer.
	onReply  []func(Reply)
	answered bool
	ready    chan struct{} // there is something in queue
	done     chan struct{}
}

func newResponseHandle(w http.ResponseWriter, r *httpserver.Request) *ResponseHandle {
	return &ResponseHandle{request: r, w: w, control: http.NewResponseController(w), timing: usualTiming,
		ready: make(chan struct{}, 1), done: make(chan struct{})}
}

// Encrypted reports whether the request came over TLS.
func (h *ResponseHandle) Encrypted() bool { return h.request.TLS != nil }

// Started reports whether an answer, or a piece of one, was put already.
func (h *ResponseHandle) Started() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.begun
}

// Put hands over an answer or its next piece. It is false if the request is
// answered already or the client is gone. written is nil if there is no need
// to wait, else it closes when the client has got the reply, or never will.
func (h *ResponseHandle) Put(r Reply) (written <-chan struct{}, ok bool) {
	h.mu.Lock()
	var tell []func(Reply)
	if !h.answered {
		h.answered = true
		tell = h.onReply
	}
	h.mu.Unlock()
	for _, f := range tell {
		f(r)
	}
	return h.put(r)
}

// OnReply calls f with the first piece of the answer before it is sent, also
// if the client did not wait for it. f must not change it, nor read its File.
func (h *ResponseHandle) OnReply(f func(Reply)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onReply = append(h.onReply, f)
}

func (h *ResponseHandle) put(r Reply) (written <-chan struct{}, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ended {
		if r.File != nil {
			r.File.Content.Close()
		}
		return nil, false
	}
	if r.Events && h.bytes+len(r.Body) > maxQueued && len(h.queue) > 0 {
		// It would miss events without knowing. A browser connects again.
		h.ended = true
		h.signal()
		return nil, false
	}
	q := queued{Reply: r, written: make(chan struct{})}
	h.queue = append(h.queue, q)
	h.bytes += len(r.Body)
	h.begun, h.ended = true, !r.More
	h.signal()
	if r.File != nil || r.Events || r.More && h.bytes <= maxQueued {
		return nil, true
	}
	return q.written, true
}

func (h *ResponseHandle) signal() {
	select {
	case h.ready <- struct{}{}:
	default:
	}
}

// Done is closed once the request is over, answered or not.
func (h *ResponseHandle) Done() <-chan struct{} { return h.done }

// OnDone calls f once the request is over, at once if it is.
func (h *ResponseHandle) OnDone(f func()) {
	h.mu.Lock()
	select {
	case <-h.done:
		h.mu.Unlock()
		f()
		return
	default:
	}
	h.onDone = append(h.onDone, f)
	h.mu.Unlock()
}

func (h *ResponseHandle) close() {
	h.mu.Lock()
	h.ended = true
	rest, callbacks := h.queue, h.onDone
	h.queue, h.onDone = nil, nil
	close(h.done)
	h.mu.Unlock()
	discard(rest)
	for _, f := range callbacks {
		f()
	}
}

func discard(rest []queued) {
	for _, q := range rest {
		if q.File != nil {
			q.File.Content.Close()
		}
		close(q.written)
	}
}

// take returns what is to be written, and whether nothing follows it.
func (h *ResponseHandle) take() (batch []queued, last bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	batch, h.queue, h.bytes = h.queue, nil, 0
	return batch, h.ended
}

// giveUp ends the request unless there is something to write after all.
func (h *ResponseHandle) giveUp() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.queue) > 0 {
		return false
	}
	h.ended = true
	return true
}

// serve writes the answer. If none comes within timeout, or a stream pauses
// longer than that, it ends; so it does when the flow stops. It runs in the
// goroutine of the request and panics with http.ErrAbortHandler if a part of
// the answer is missing, so that the client does not take it for complete.
func (h *ResponseHandle) serve(flowCtx context.Context, timeout time.Duration) {
	var (
		started, whole bool
		events         bool
		beat, check    <-chan time.Time
	)
	defer h.close()
	idle := time.NewTimer(timeout)
	defer idle.Stop()
	abort := func(status int, text string) {
		if started {
			panic(http.ErrAbortHandler)
		}
		_ = h.write(Reply{Status: status, Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, Body: []byte(text)}, true)
	}
	for {
		select {
		case <-h.ready:
		case <-idle.C:
			if h.giveUp() {
				abort(http.StatusGatewayTimeout, "http in: no http response within timeout")
				return
			}
		case <-flowCtx.Done():
			if h.giveUp() {
				abort(http.StatusServiceUnavailable, "http in: flow undeployed before a response was sent")
				return
			}
		case <-h.request.Context().Done():
			return // nobody is left to answer
		case <-beat:
			if h.send([]byte(":\n\n")) != nil {
				return
			}
			beat = time.After(h.timing.beat)
			continue
		case <-check:
			if refusal := h.request.Recheck(h.request.Context()); refusal != nil {
				h.request.CountEnd(refusal)
				abort(0, "")
				return
			}
			check = time.After(h.nextCheck())
			continue
		}
		batch, last := h.take()
		for i, q := range batch {
			whole = !q.More
			err := h.write(q.Reply, !started)
			started = true
			close(q.written)
			if err != nil {
				discard(batch[i+1:])
				panic(http.ErrAbortHandler)
			}
			events = events || q.Events
		}
		switch {
		case last && whole:
			return
		case started && h.request.Method == http.MethodHead:
			return
		case last:
			abort(http.StatusServiceUnavailable, "")
			return
		}
		if started && check == nil {
			check = time.After(h.nextCheck())
		}
		if events {
			idle.Stop()
			beat = time.After(h.timing.beat)
		} else if len(batch) > 0 {
			idle.Reset(timeout)
		}
	}
}

func (h *ResponseHandle) nextCheck() time.Duration {
	next := h.timing.recheck
	if id := h.request.Identity; id != nil && !id.Expires.IsZero() {
		next = min(next, max(time.Until(id.Expires), 0))
	}
	return next
}

// write sends one reply, with the head if it is the first.
func (h *ResponseHandle) write(r Reply, first bool) error {
	// The next request on the connection has a time of its own.
	defer func() { _ = h.control.SetWriteDeadline(time.Time{}) }()
	if first {
		for name, values := range r.Header {
			if name == "Vary" { // the listener may have set one
				values = append(h.w.Header()[name], values...)
			}
			h.w.Header()[name] = values
		}
		if r.File != nil {
			return h.writeFile(r)
		}
		bodyless := r.Status < 200 || r.Status == http.StatusNoContent || r.Status == http.StatusNotModified
		if !bodyless && !r.More {
			h.w.Header().Set("Content-Length", strconv.Itoa(len(r.Body)))
		}
		h.extend()
		h.w.WriteHeader(r.Status)
		if bodyless {
			return nil
		}
	}
	if r.File != nil { // the last piece
		defer r.File.Content.Close()
		_, err := io.Copy(patientWriter{h}, r.File.Content)
		return err
	}
	return h.send(r.Body)
}

func (h *ResponseHandle) extend() { _ = h.control.SetWriteDeadline(time.Now().Add(h.timing.write)) }

// send writes data and sees that it leaves.
func (h *ResponseHandle) send(data []byte) error {
	if _, err := (patientWriter{h}).Write(data); err != nil {
		return err
	}
	h.extend()
	if err := h.control.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

func (h *ResponseHandle) writeFile(r Reply) error {
	defer r.File.Content.Close()
	h.extend()
	if r.Status == http.StatusOK { // with ranges and If-Modified-Since
		http.ServeContent(patientWriter{h}, h.request.Request, r.File.Name, r.File.Modified, r.File.Content)
		return nil // the client counts the bytes
	}
	h.w.Header().Set("Content-Length", strconv.FormatInt(r.File.Size, 10))
	h.w.WriteHeader(r.Status)
	if h.request.Method == http.MethodHead {
		return nil
	}
	_, err := io.CopyN(patientWriter{h}, r.File.Content, r.File.Size)
	return err
}

// patientWriter gives the client time for each chunk, not for everything.
type patientWriter struct{ h *ResponseHandle }

func (p patientWriter) Header() http.Header    { return p.h.w.Header() }
func (p patientWriter) WriteHeader(status int) { p.h.w.WriteHeader(status) }
func (p patientWriter) Write(data []byte) (n int, err error) {
	for len(data) > 0 && err == nil {
		p.h.extend()
		var some int
		some, err = p.h.w.Write(data[:min(len(data), writeChunk)])
		n, data = n+some, data[some:]
	}
	return n, err
}
