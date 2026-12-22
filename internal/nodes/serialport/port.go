package serialport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"go.bug.st/serial"
)

// Settings are everything that makes up a port. Nodes with equal settings,
// also in different flows, share one open port.
type Settings struct {
	Path             string
	Baud, DataBits   int
	Parity, StopBits string
	DTR, RTS         string // none (left alone), high, low
	Split, End       string
	WaitFor          string
	Append           string // added to everything that is written
	Binary           bool
}

// device is an open serial port; tests put something else in its place.
type device interface {
	io.ReadWriteCloser
	SetBaud(baud int) error
	Flush() error
}

var (
	openDevice     = openSerial
	reconnectDelay = 5 * time.Second
)

type serialDevice struct {
	serial.Port
	mode serial.Mode
}

func (d *serialDevice) SetBaud(baud int) error {
	d.mode.BaudRate = baud
	return d.SetMode(&d.mode)
}

func (d *serialDevice) Flush() error { return d.ResetInputBuffer() }

var (
	parities = map[string]serial.Parity{"none": serial.NoParity, "even": serial.EvenParity, "odd": serial.OddParity, "mark": serial.MarkParity, "space": serial.SpaceParity}
	stopBits = map[string]serial.StopBits{"1": serial.OneStopBit, "1.5": serial.OnePointFiveStopBits, "2": serial.TwoStopBits}
)

func openSerial(s Settings) (device, error) {
	mode := serial.Mode{BaudRate: s.Baud, DataBits: s.DataBits, Parity: parities[s.Parity], StopBits: stopBits[s.StopBits]}
	port, err := serial.Open(s.Path, &mode)
	if err != nil {
		return nil, err
	}
	for value, set := range map[string]func(bool) error{"DTR " + s.DTR: port.SetDTR, "RTS " + s.RTS: port.SetRTS} {
		if level := value[4:]; level == "high" || level == "low" {
			if err := set(level == "high"); err != nil {
				port.Close()
				return nil, fmt.Errorf("%s: %w", value, err)
			}
		}
	}
	return &serialDevice{Port: port, mode: mode}, nil
}

// line is an open (or reconnecting) port with everyone who uses it.
type line struct {
	settings Settings
	users    int // guarded by linesMu
	cancel   context.CancelFunc
	done     chan struct{}

	// telling is held while subscribers hear of a state, so that none gets
	// an older one last. It is taken before mu; state must not call back.
	telling sync.Mutex

	mu      sync.Mutex
	dev     device
	state   error // nil: connected
	subs    map[*subscription]struct{}
	waiting chan []byte // the request that gets the next message

	// writing and requesting are held by one writer and one request at a
	// time; channels, so that waiting for them can be cancelled.
	writing    chan struct{}
	requesting chan struct{}
	take       chan chan []byte // asks for an unfinished message
}

type subscription struct {
	state func(error)
	data  func([]byte)
}

var errConnecting = errors.New("not connected")

var (
	linesMu sync.Mutex
	lines   = map[Settings]*line{}
)

func acquire(s Settings) *line {
	linesMu.Lock()
	defer linesMu.Unlock()
	l := lines[s]
	if l == nil {
		ctx, cancel := context.WithCancel(context.Background())
		l = &line{
			settings: s, cancel: cancel, done: make(chan struct{}), state: errConnecting, subs: map[*subscription]struct{}{},
			writing: make(chan struct{}, 1), requesting: make(chan struct{}, 1), take: make(chan chan []byte),
		}
		lines[s] = l
		go l.run(ctx)
	}
	l.users++
	return l
}

// release closes the port when nobody uses it any more.
func (l *line) release() {
	linesMu.Lock()
	l.users--
	last := l.users == 0
	if last {
		delete(lines, l.settings)
	}
	linesMu.Unlock()
	if last {
		l.cancel()
		select {
		case <-l.done:
		case <-time.After(2 * time.Second): // a driver that hangs must not hold up the undeploy
		}
	}
}

// run keeps the port open until ctx ends.
func (l *line) run(ctx context.Context) {
	defer close(l.done)
	for ctx.Err() == nil {
		dev, err := openDevice(l.settings)
		if err == nil {
			l.set(dev, nil)
			err = l.read(ctx, dev)
			dev.Close()
		}
		if ctx.Err() != nil {
			return
		}
		l.set(nil, err)
		select {
		case <-ctx.Done():
		case <-time.After(reconnectDelay):
		}
	}
}

func (l *line) set(dev device, state error) {
	l.telling.Lock()
	defer l.telling.Unlock()
	l.mu.Lock()
	l.dev, l.state = dev, state
	subs := l.subscribers()
	l.mu.Unlock()
	for _, s := range subs {
		s.state(state)
	}
}

// subscribers copies the subscribers; the caller holds mu.
func (l *line) subscribers() []*subscription {
	out := make([]*subscription, 0, len(l.subs))
	for s := range l.subs {
		out = append(out, s)
	}
	return out
}

// read cuts what the port receives into messages until it fails.
func (l *line) read(ctx context.Context, dev device) error {
	chunks, failed := make(chan []byte), make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := dev.Read(buf)
			if n > 0 {
				select {
				case chunks <- append([]byte(nil), buf[:n]...):
				case <-stop:
					return
				}
			}
			if err == nil && n == 0 {
				err = io.EOF // the device is gone
			}
			if err != nil {
				failed <- err
				return
			}
		}
	}()

	f := newFramer(l.settings)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case data := <-chunks:
			first := len(f.buf) == 0
			for _, message := range f.feed(data) {
				l.dispatch(message)
			}
			if f.timed() && len(f.buf) > 0 && (first || f.mode == SplitInterbyte) {
				timer.Reset(f.wait)
			}
		case <-timer.C:
			if message := f.flush(); message != nil {
				l.dispatch(message)
			}
		case answer := <-l.take:
			answer <- f.flush()
		}
	}
}

// dispatch gives a message to the waiting request and to every reader.
func (l *line) dispatch(message []byte) {
	l.mu.Lock()
	if l.waiting != nil {
		l.waiting <- message // has room for one
		l.waiting = nil
	}
	subs := l.subscribers()
	l.mu.Unlock()
	for _, s := range subs {
		if s.data != nil {
			s.data(message)
		}
	}
}

func (l *line) subscribe(s *subscription) (cancel func()) {
	l.telling.Lock()
	defer l.telling.Unlock()
	l.mu.Lock()
	l.subs[s] = struct{}{}
	state := l.state
	l.mu.Unlock()
	s.state(state)
	return func() {
		l.mu.Lock()
		delete(l.subs, s)
		l.mu.Unlock()
	}
}

func (l *line) device() (device, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dev == nil {
		return nil, fmt.Errorf("%s: %w", l.settings.Path, l.state)
	}
	return l.dev, nil
}

// write sends data, after what others are writing. A write that is stuck
// (flow control) goes on in the background when ctx ends.
func (l *line) write(ctx context.Context, data []byte) error {
	select {
	case l.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	dev, err := l.device()
	if err != nil {
		<-l.writing
		return err
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-l.writing }()
		for len(data) > 0 {
			n, err := dev.Write(data)
			if err == nil && n == 0 {
				err = io.ErrShortWrite
			}
			if err != nil {
				result <- err
				return
			}
			data = data[n:]
		}
		result <- nil
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// request writes data and waits for the next message. On a timeout it
// returns what came so far, with ok false.
func (l *line) request(ctx context.Context, data []byte, timeout time.Duration) (answer []byte, ok bool, err error) {
	select {
	case l.requesting <- struct{}{}:
		defer func() { <-l.requesting }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	waiting := make(chan []byte, 1)
	l.mu.Lock()
	l.waiting = waiting
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.waiting == waiting {
			l.waiting = nil
		}
		l.mu.Unlock()
	}()
	if err := l.write(ctx, data); err != nil {
		return nil, false, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case answer = <-waiting:
		return answer, true, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case <-timer.C:
	}
	rest := make(chan []byte, 1)
	select {
	case l.take <- rest:
		return <-rest, false, nil
	case answer = <-waiting: // it came at the last moment
		return answer, true, nil
	case <-time.After(100 * time.Millisecond): // disconnected in the meantime
		return nil, false, nil
	}
}
