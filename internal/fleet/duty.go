package fleet

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// Servers of a standby group run the same flows, but only one at a time: the
// one with the lease of the hub. It asks for the lease again and again and
// stops its flows when it did not get an answer in time. The hub gives the
// lease to another server only when that time, and graceTime on top, has
// passed. So there are never two, whatever is cut off or hangs; without the
// hub there is none after a while.

const (
	dutySchema = 1
	// graceTime is what a server has to stop its flows.
	graceTime = 15 * time.Second

	// MinLease, MaxLease and DefaultLease are for how many seconds a server
	// goes on without the hub.
	MinLease, MaxLease, DefaultLease = 10, 3600, 30
)

var (
	dutyTick = 250 * time.Millisecond
	// tests have less of both
	leaseUnit, grace = time.Second, graceTime
	// askIdle is how often a server without a group asks for one. The hub
	// also tells it.
	askIdle = 30 * time.Second
	// releaseWait is how long a server that stops waits for the hub to know.
	releaseWait = 3 * time.Second
)

// ErrHeld means that a server of a standby group would run its flows without
// being asked to do so on purpose.
var ErrHeld = errors.New("this server belongs to a standby group; without the hub its flows run at the same time as those of the active server")

// dutyAsk is how a server asks for the lease.
type dutyAsk struct {
	// Ref comes back in the answer: the lease counts from when it was asked
	// for.
	Ref uint64 `json:"ref"`
	// Run is another one after each start of the server.
	Run string `json:"run"`
	// Active says that the flows run.
	Active bool `json:"active"`
	// Released gives the lease back: the flows have stopped.
	Released bool `json:"released,omitempty"`
}

// lease is what the hub answers. Without Ref it only wants to be asked.
type lease struct {
	Ref uint64 `json:"ref,omitempty"`
	// Group is empty if the server is in none.
	Group   string `json:"group,omitempty"`
	Name    string `json:"name,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
	Active  bool   `json:"active,omitempty"`
	// Yours says that the hub still counts on this server, although it is not
	// to be active: it has to give the lease back.
	Yours bool `json:"yours,omitempty"`
	// Holder is the name of the active server, empty if there is none.
	Holder string `json:"holder,omitempty"`
}

// Reasons why the flows of a server do not run.
const (
	DutyReserve = "reserve" // another server is active, or will be
	DutyHub     = "hub"     // no answer of the hub
	DutyOrphan  = "orphan"  // the group is gone
)

// Duty is whether this server runs its flows.
type Duty struct {
	// Held says that the hub decides.
	Held   bool
	Active bool
	// Group is the name of the standby group, Holder that of the active
	// server as far as this one knows.
	Group, Holder string
	Reason        string // if it is not active
	Since         time.Time
}

// Switch runs or stops the flows of this server.
type Switch interface {
	// SetActive returns when that is done. It gives up starting flows when
	// still says no.
	SetActive(active bool, still func() bool)
	// Fence stops the work of the flows at once.
	Fence()
}

type dutyFile struct {
	SchemaVersion int    `json:"schemaVersion"`
	Group         string `json:"group"` // ID
	Name          string `json:"name"`
	Seconds       int    `json:"seconds"`
}

// readDuty says whether the hub decides if this server is active. That is so
// if there is a file, also one that cannot be read.
func readDuty(path string) (f dutyFile, held bool) {
	if path == "" {
		return f, false
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, false
	}
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err != nil {
		slog.Error("the standby group of this server cannot be read; its flows wait for the hub", "file", path, "err", err)
		return dutyFile{}, true
	}
	return f, true
}

// Held reports whether the flows of this server have to wait for the hub.
func Held(path string) bool {
	_, held := readDuty(path)
	return held
}

// duty is the part of a server in a standby group.
type duty struct {
	path    string
	sw      Switch // nil: cannot be in a group
	allowed func() bool
	// changed hears of a new Duty; it must not block.
	changed func(Duty)
	run     string

	wake chan struct{} // for work
	out  chan func()   // for ask, which may have to wait
	quit chan struct{}
	done sync.WaitGroup
	// closed is guarded by the lock of the agent.
	closed bool

	mu   sync.Mutex
	file dutyFile
	held bool
	want bool // whether the flows should run
	is   bool // whether they do
	// fenced says that they have to stop before they can go on, even if they
	// are wanted again by now.
	fenced bool
	until  time.Time
	// owes says that the hub waits for the lease, released that it knows.
	owes, released bool
	// freed is the last question that gave it back.
	freed uint64

	holder string
	reason string
	since  time.Time
	told   Duty

	send           func(message) error // nil without a connection
	drop           func()              // ends it
	ref            uint64
	asked          map[uint64]time.Time
	last, answered time.Time
	soon           bool // ask now
}

func openDuty(path string, sw Switch, allowed func() bool, changed func(Duty)) *duty {
	d := &duty{path: path, sw: sw, allowed: allowed, changed: changed, run: randomSecret()[:12], wake: make(chan struct{}, 1), out: make(chan func(), 4), quit: make(chan struct{}), since: time.Now(), asked: map[uint64]time.Time{}}
	d.file, d.held = readDuty(path)
	d.want, d.is = !d.held, !d.held // the caller did not start the flows if they are held
	if d.held {
		d.reason = DutyHub
	}
	d.told = d.stateLocked()
	if sw == nil {
		return d
	}
	d.done.Add(3)
	go d.watch()
	go d.work()
	go d.ask()
	return d
}

func (d *duty) stateLocked() Duty {
	s := Duty{Held: d.held, Active: d.is && d.want && !d.fenced, Group: d.file.Name, Since: d.since}
	if d.held {
		s.Holder = d.holder
	}
	if !s.Active {
		s.Reason = d.reason
	}
	return s
}

func (d *duty) state() Duty {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stateLocked()
}

// leads reports whether this server may act right now. Unlike state it does not
// rely on watch having looked at the clock.
func (d *duty) leads() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stateLocked().Active && (!d.held || !expired(d.until, time.Now()))
}

// tellLocked reports what changed.
func (d *duty) tellLocked() {
	s := d.stateLocked()
	if s.Active != d.told.Active || s.Held != d.told.Held {
		d.since = time.Now()
		s.Since = d.since
	}
	if s != d.told && d.changed != nil {
		d.changed(s)
	}
	d.told = s
}

// saveLocked keeps the group; without one the file goes.
func (d *duty) saveLocked() error {
	if d.path == "" {
		return nil
	}
	if !d.held {
		if err := os.Remove(d.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	d.file.SchemaVersion = dutySchema
	data, err := json.MarshalIndent(d.file, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(d.path, data, 0o600)
}

// length is how long a lease lasts.
func (d *duty) length() time.Duration {
	return time.Duration(min(max(d.file.Seconds, MinLease), MaxLease)) * leaseUnit
}

// everyLocked is how often to ask.
func (d *duty) everyLocked() time.Duration {
	if !d.held {
		return askIdle
	}
	return min(d.length()/5, 10*time.Second)
}

// patience is how long opening a connection may take and how long to wait
// between two tries, zero if there is no hurry.
func (d *duty) patience() (dial, wait time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.held {
		return 0, 0
	}
	every := d.everyLocked()
	return 2 * every, every / 2
}

func (d *duty) wantLocked(active bool, reason string) {
	if !active {
		d.reason = reason
	}
	if d.want == active {
		return
	}
	d.want = active
	if !active {
		d.until, d.fenced = time.Time{}, true
		d.sw.Fence()
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// expired looks at both clocks: one of them stands still while the computer
// sleeps, the other one can be set.
func expired(until, now time.Time) bool {
	return !now.Before(until) || !now.Round(0).Before(until.Round(0))
}

// watch asks for the lease and notices when it ends.
func (d *duty) watch() {
	defer d.done.Done()
	ticker := time.NewTicker(dutyTick)
	defer ticker.Stop()
	for {
		select {
		case <-d.quit:
			return
		case <-ticker.C:
		}
		if do := d.look(); do != nil {
			select {
			case d.out <- do:
			default: // the line is stuck; it is asked again
			}
		}
	}
}

func (d *duty) ask() {
	defer d.done.Done()
	for {
		select {
		case <-d.quit:
			return
		case do := <-d.out:
			do()
		}
	}
}

// look returns what to do without the lock.
func (d *duty) look() func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.held && d.want && expired(d.until, now) {
		slog.Error("no answer of the hub in time: the flows stop, because another server may take over", "group", d.file.Name)
		d.wantLocked(false, DutyHub) // it may still get the next lease
	}
	d.tellLocked()
	if d.send == nil || !d.allowed() {
		return nil
	}
	every := d.everyLocked()
	if d.held && now.Sub(d.answered) > 3*every {
		drop := d.drop
		d.send, d.drop = nil, nil
		slog.Warn("the hub does not answer; connecting again", "group", d.file.Name)
		return drop
	}
	if !d.soon && now.Sub(d.last) < every {
		return nil
	}
	return d.askLocked(now)
}

func (d *duty) askLocked(now time.Time) func() {
	d.soon, d.last = false, now
	d.ref++
	d.asked[d.ref] = now
	delete(d.asked, d.ref-20)
	ask := &dutyAsk{Ref: d.ref, Run: d.run, Active: d.is, Released: d.owes && !d.is && !d.want && !d.fenced}
	if ask.Released {
		d.freed = d.ref
	}
	send := d.send
	return func() { _ = send(message{Type: typeDuty, Duty: ask}) } // a broken connection ends by itself
}

// connected is told of a new connection, with nil of its end.
func (d *duty) connected(send func(message) error, drop func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.asked)
	d.send, d.drop, d.soon = send, drop, true
	d.last, d.answered = time.Time{}, time.Now()
}

// heard takes an answer of the hub.
func (d *duty) heard(l lease) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sw == nil || !d.allowed() {
		return
	}
	if l.Ref == 0 {
		d.soon = true
		return
	}
	asked, ok := d.asked[l.Ref]
	if !ok {
		return
	}
	for ref := range d.asked {
		if ref <= l.Ref {
			delete(d.asked, ref)
		}
	}
	d.answered = time.Now()
	if l.Group == "" {
		d.dissolvedLocked()
		d.tellLocked()
		return
	}
	if !d.held || l.Group != d.file.Group || l.Name != d.file.Name || l.Seconds != d.file.Seconds {
		slog.Info("this server is in a standby group", "group", l.Name, "seconds", l.Seconds)
		d.held = true
		d.file = dutyFile{Group: l.Group, Name: l.Name, Seconds: l.Seconds}
		if err := d.saveLocked(); err != nil {
			slog.Error("the standby group cannot be written: after a restart the flows would run at once", "err", err)
		}
	}
	d.holder = l.Holder
	if l.Active {
		until := asked.Add(d.length())
		switch {
		case l.Ref < d.freed: // it was given back since then
		case expired(until, time.Now()):
			d.soon = true
		default:
			d.until, d.owes = until, false
			d.wantLocked(true, "")
		}
	} else {
		if l.Ref == d.freed {
			d.owes, d.released = false, true
		}
		if l.Ref > d.freed && (d.want || l.Yours) {
			d.owes, d.soon = true, true
		}
		d.wantLocked(false, DutyReserve)
	}
	d.tellLocked()
}

// dissolvedLocked: the hub has no group with this server. If it is active it
// goes on by itself. Otherwise another one may be, so somebody has to decide.
func (d *duty) dissolvedLocked() {
	if !d.held {
		return
	}
	d.holder = ""
	if !d.want {
		if d.file.Group != "" {
			slog.Warn("the standby group of this server is gone; its flows do not run until somebody says so", "group", d.file.Name)
		}
		d.file.Group = ""
		d.reason = DutyOrphan
	} else {
		slog.Info("the standby group of this server is gone; its flows go on", "group", d.file.Name)
		d.held, d.file = false, dutyFile{}
	}
	if err := d.saveLocked(); err != nil {
		slog.Error("the standby group cannot be written", "err", err)
	}
}

// work switches the flows.
func (d *duty) work() {
	defer d.done.Done()
	for {
		select {
		case <-d.quit:
			return
		case <-d.wake:
			d.settle()
		}
	}
}

func (d *duty) wanted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.want && !d.fenced
}

// settle brings the flows to where they should be.
func (d *duty) settle() {
	for {
		d.mu.Lock()
		want := d.want && !d.fenced
		if d.want == d.is && !d.fenced {
			d.mu.Unlock()
			return
		}
		if want {
			d.is = true // from here on something may run
		}
		d.fenced = false
		d.mu.Unlock()
		d.sw.SetActive(want, d.wanted)
		d.mu.Lock()
		d.is = want
		d.soon = true // the hub may wait for it
		d.tellLocked()
		d.mu.Unlock()
	}
}

// alone makes this server run its flows without a hub.
func (d *duty) alone() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.held {
		return nil
	}
	slog.Warn("this server runs its flows by itself from now on", "group", d.file.Name)
	d.held, d.file, d.holder, d.owes = false, dutyFile{}, "", false
	err := d.saveLocked()
	d.wantLocked(true, "")
	d.tellLocked()
	return err
}

// close stops the flows of an active server of a group and gives the lease
// back, so that another one need not wait.
func (d *duty) close() {
	if d.sw == nil || d.closed {
		return
	}
	d.closed = true
	close(d.quit)
	d.done.Wait()
	d.mu.Lock()
	active := d.held && d.is
	if active {
		d.wantLocked(false, DutyReserve)
	}
	d.mu.Unlock()
	if !active {
		return
	}
	d.settle()
	d.mu.Lock()
	d.owes, d.released = true, false
	var ask func()
	if d.send != nil && d.allowed() {
		ask = d.askLocked(time.Now())
	}
	d.mu.Unlock()
	if ask == nil {
		return
	}
	ask()
	for deadline := time.Now().Add(releaseWait); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		d.mu.Lock()
		released := d.released
		d.mu.Unlock()
		if released {
			return
		}
	}
	slog.Warn("the hub did not take the lease back; the reserve has to wait")
}
