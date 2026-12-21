package extension

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	helloTimeout = 15 * time.Second
	exitTimeout  = 3 * time.Second
	// maxFrame bounds one line from an extension.
	maxFrame = 64 << 20
)

// process is one run of an extension's command.
type process struct {
	name string
	cmd  *exec.Cmd

	// The outgoing queue never blocks its writers; what bounds it is that
	// every message waits for its "done" and so holds one of its flow's
	// execution slots.
	mu     sync.Mutex
	queue  [][]byte
	closed bool
	wake   chan struct{}

	// done is closed when the process has ended.
	done chan struct{}
}

// launch starts the command. handle is called for every frame, in order.
func launch(cfg Config, handle func(*process, frame)) (*process, error) {
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	cmd.Dir = cfg.Dir
	// The server's own settings may hold secrets (GORED_AUTH_TOKEN,
	// GORED_CREDENTIAL_SECRET) that are none of the extension's business.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GORED_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	for k, v := range cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &process{name: cfg.Name, cmd: cmd, wake: make(chan struct{}, 1), done: make(chan struct{})}

	go p.write(stdin)
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		p.read(stdout, handle)
	}()
	go func() {
		defer readers.Done()
		p.log(stderr)
	}()
	go func() {
		// Wait closes the pipes, so it comes after the last read.
		readers.Wait()
		err := cmd.Wait()
		slog.Info("extension process ended", "extension", p.name, "err", err)
		p.closeQueue()
		close(p.done)
	}()
	p.send(frame{Type: "init", Protocol: ProtocolVersion})
	return p, nil
}

// send queues f. After the process ended or was told to stop it does nothing.
func (p *process) send(f frame) {
	data, err := json.Marshal(f)
	if err != nil {
		slog.Error("extension message could not be encoded", "extension", p.name, "type", f.Type, "err", err)
		return
	}
	p.mu.Lock()
	if !p.closed {
		p.queue = append(p.queue, append(data, '\n'))
	}
	p.mu.Unlock()
	p.signal()
}

func (p *process) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// closeQueue ends the writer after what is queued, which closes the
// extension's standard input and so asks it to exit.
func (p *process) closeQueue() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.signal()
}

func (p *process) write(stdin io.WriteCloser) {
	defer stdin.Close()
	w := bufio.NewWriterSize(stdin, 64<<10)
	for {
		p.mu.Lock()
		batch, closed := p.queue, p.closed
		p.queue = nil
		p.mu.Unlock()
		if len(batch) == 0 {
			if closed {
				return
			}
			<-p.wake
			continue
		}
		for _, line := range batch {
			if _, err := w.Write(line); err != nil {
				return // the process is gone; read notices
			}
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func (p *process) read(stdout io.Reader, handle func(*process, frame)) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), maxFrame)
	for scanner.Scan() {
		var f frame
		if err := json.Unmarshal(scanner.Bytes(), &f); err != nil || f.Type == "" {
			// A stray print to standard output must not end the protocol.
			slog.Warn("extension wrote something that is not a message", "extension", p.name, "line", clip(scanner.Text()))
			continue
		}
		handle(p, f)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, os.ErrClosed) {
			return
		}
		slog.Error("reading from the extension failed, stopping it", "extension", p.name, "err", err)
		p.kill()
	}
}

func (p *process) log(stderr io.Reader) {
	reader := bufio.NewReaderSize(stderr, 4096)
	for {
		line, _, err := reader.ReadLine()
		if len(line) > 0 {
			slog.Info("extension", "extension", p.name, "output", string(line))
		}
		if err != nil {
			return
		}
	}
}

func (p *process) kill() { _ = p.cmd.Process.Kill() }

// stop asks the process to exit and kills it if it does not.
func (p *process) stop() {
	p.closeQueue()
	select {
	case <-p.done:
	case <-time.After(exitTimeout):
		slog.Warn("extension did not exit in time, killing it", "extension", p.name)
		p.kill()
		// A child of the extension may keep the pipes open; do not wait for it.
		select {
		case <-p.done:
		case <-time.After(exitTimeout):
		}
	}
}

func clip(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

func stoppedError(name string) error { return fmt.Errorf("extension %s is not running", name) }
