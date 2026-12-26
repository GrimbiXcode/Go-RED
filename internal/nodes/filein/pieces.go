package filein

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ErrChanged is reported when a file got shorter while it was read.
var ErrChanged = errors.New("the file changed while it was read")

// maxWaiting is how many files may wait for their turn. Whoever asks for
// more has a flow that will never catch up.
const maxWaiting = 1000

var errTooMany = fmt.Errorf("%d files wait to be read already", maxWaiting)

// job is a file to send in several messages.
type job struct {
	input          registry.Msg
	filename, path string
	done           func(error)
}

// jobs are the files that wait to be read. One after the other is sent by
// Start's goroutine, which may wait while the flow is full; Receive must not.
type jobs struct {
	mu      sync.Mutex
	running bool
	waiting []job
	wake    chan struct{}
}

// put reports false if nobody works on the jobs.
func (q *jobs) put(ctx context.Context, j job) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.running {
		return false, nil
	}
	if len(q.waiting) >= maxWaiting {
		return false, errTooMany
	}
	j.done = registry.Defer(ctx)
	q.waiting = append(q.waiting, j)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true, nil
}

func (q *jobs) take() (job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) == 0 {
		return job{}, false
	}
	j := q.waiting[0]
	q.waiting = q.waiting[1:]
	return j, true
}

// open lets put accept jobs; close refuses them and returns what is left.
func (q *jobs) open() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.running, q.wake = true, make(chan struct{}, 1)
}

func (q *jobs) close() []job {
	q.mu.Lock()
	defer q.mu.Unlock()
	left := q.waiting
	q.running, q.waiting = false, nil
	return left
}

// work sends files until ctx ends.
func (n *Node) work(ctx context.Context, out registry.Output) {
	n.jobs.open()
	defer func() {
		for _, j := range n.jobs.close() {
			j.done(fmt.Errorf("filein: read %s: %w", j.filename, context.Canceled))
		}
	}()
	for ctx.Err() == nil {
		if j, ok := n.jobs.take(); ok {
			j.done(n.sendPieces(ctx, j, func(msg registry.Msg) {
				_ = registry.SendWait(ctx, out, 0, msg) // a loss is counted, otherwise the flow stops
			}))
			continue
		}
		select {
		case <-ctx.Done():
		case <-n.jobs.wake:
		}
	}
}

// sendPieces sends the lines or pieces of a file until ctx ends.
func (n *Node) sendPieces(ctx context.Context, j job, send func(registry.Msg)) error {
	err := n.readPieces(ctx, j, func(msg registry.Msg) error {
		send(msg)
		return ctx.Err()
	})
	if err != nil {
		return fmt.Errorf("filein: read %s: %w", j.filename, err)
	}
	return nil
}

func (n *Node) readPieces(ctx context.Context, j job, send func(registry.Msg) error) error {
	f, err := os.Open(j.path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// What is there now is read, not what somebody appends meanwhile.
	var content io.ReaderAt = f
	size := info.Size()
	if !info.Mode().IsRegular() || size == 0 { // files in /proc have no size but content
		data, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		content, size = bytes.NewReader(data), int64(len(data))
	}

	pieces := func() func() ([]byte, error) { return fixed(io.NewSectionReader(content, 0, size), n.ChunkSize) }
	parts := map[string]any{"type": "buffer", "ch": ""}
	count := max((size+int64(n.ChunkSize)-1)/int64(max(n.ChunkSize, 1)), 1)
	if n.Format == FormatLines {
		pieces = func() func() ([]byte, error) { return lines(io.NewSectionReader(content, 0, size)) }
		parts = map[string]any{"type": "string", "ch": "\n"}
		if count, err = countLines(ctx, io.NewSectionReader(content, 0, size)); err != nil {
			return err
		}
	}
	parts["id"], parts["count"] = uuid.New().String(), float64(count)

	next := pieces()
	for i := range count {
		piece, err := next()
		if err != nil {
			return err
		}
		msg := n.pieceMsg(j.input, i == count-1)
		msg["filename"] = j.filename
		msg["payload"] = piece
		if n.Format == FormatLines {
			msg["payload"] = string(piece)
		}
		info := registry.CloneMsg(parts)
		info["index"] = float64(i)
		msg["parts"] = info
		if err := send(msg); err != nil {
			return err
		}
	}
	return nil
}

// pieceMsg is the message for one piece. With AllProps it carries a copy of
// input, the last one input itself.
func (n *Node) pieceMsg(input registry.Msg, last bool) registry.Msg {
	if n.AllProps {
		if last {
			return input
		}
		return registry.CloneMsg(input)
	}
	msg := registry.Msg{}
	if topic, ok := input["topic"]; ok {
		msg["topic"] = topic
	}
	return msg
}

// countLines returns the number of lines, one more than that of line breaks.
func countLines(ctx context.Context, r io.Reader) (int64, error) {
	count := int64(1)
	buf := make([]byte, 256<<10)
	for {
		size, err := r.Read(buf)
		count += int64(bytes.Count(buf[:size], []byte{'\n'}))
		if err == io.EOF {
			return count, nil
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return 0, err
		}
	}
}

// lines returns a function that reads the next line without its line break.
func lines(r io.Reader) func() ([]byte, error) {
	buffered := bufio.NewReaderSize(r, 64<<10)
	ended := false
	return func() ([]byte, error) {
		if ended {
			return nil, ErrChanged
		}
		line, err := buffered.ReadBytes('\n')
		if err == io.EOF {
			ended = true
			return line, nil
		}
		return bytes.TrimSuffix(line, []byte{'\n'}), err
	}
}

// fixed returns a function that reads the next piece of a size. The last may
// be shorter.
func fixed(r *io.SectionReader, size int) func() ([]byte, error) {
	left := r.Size()
	return func() ([]byte, error) {
		piece := make([]byte, min(int64(size), left))
		if _, err := io.ReadFull(r, piece); err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, ErrChanged
		} else if err != nil {
			return nil, err
		}
		left -= int64(len(piece))
		return piece, nil
	}
}

func toFilename(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}
