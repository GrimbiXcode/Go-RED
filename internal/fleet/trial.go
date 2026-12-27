package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// A server takes flows from its hub on trial: it notes what ran before,
// installs them, looks at itself for a while and then keeps them, or puts
// everything back. It decides that alone, so that it also works when the new
// flows cut the connection to the hub or end the process.

// States of a rollout on a server.
const (
	OnLoading = "loading"
	OnTrial   = "trial"
	OnDone    = "done"
	// OnRefused: nothing was changed.
	OnRefused = "refused"
	// OnUndone: everything is as before.
	OnUndone = "undone"
	// OnStuck: it could not be put back; somebody has to look.
	OnStuck = "stuck"
)

// Reasons for a state. The editor has a text for each.
const (
	ReasonDenied  = "denied"  // the server does not allow it
	ReasonContent = "content" // the flows could not be fetched
	ReasonChanged = "changed" // somebody changed the flows on the server
	ReasonMissing = "missing" // a node type the server does not have
	ReasonFailed  = "failed"  // the flows do not start
	ReasonTrouble = "trouble" // a fault, errors, a flow that stopped
	ReasonHub     = "hub"     // no connection to the hub since then
	ReasonCrash   = "crash"   // the server ended without a goodbye
	ReasonAsked   = "asked"   // the hub wanted it back
)

const (
	trialSchema = 1
	// MaxContent is how large the flows of a rollout can be.
	MaxContent = 16 << 20
	// maxReason is how much text a server reports.
	maxReason = 500
)

var (
	trialTick = time.Second
	// reconnectTime is how long after the trial a server waits for its hub
	// before it takes the flows for the reason that it is gone.
	reconnectTime = 10 * time.Minute
	fetchRetry    = 20 * time.Second
	fetchTries    = 5
)

// Offer is what the hub wants a server to run.
type Offer struct {
	ID string `json:"id"`
	By string `json:"by,omitempty"`
	// Hash is the SHA-256 of the content (ContentPath).
	Hash string `json:"hash"`
	// Seconds is how long the trial takes.
	Seconds int `json:"seconds"`
	// MaxErrors is how many errors the nodes of the flows may have in that
	// time, -1 any number.
	MaxErrors int `json:"maxErrors"`
	// Overwrite also replaces what somebody changed on the server.
	Overwrite bool `json:"overwrite,omitempty"`
}

// RolloutState is how the last rollout went on a server.
type RolloutState struct {
	ID     string    `json:"id"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Text   string    `json:"text,omitempty"`
	Since  time.Time `json:"since"`
}

// Refusal is an error of an Installer with the reason to report.
type Refusal struct{ Reason, Text string }

func (r *Refusal) Error() string { return r.Reason + ": " + r.Text }

// Installer changes what this server runs. A record is its note of what was
// before; it is kept on disk, so it must not have secrets.
type Installer interface {
	// Prepare checks whether content can run here. last is the record of the
	// rollout before, nil without. Nothing changes.
	Prepare(o Offer, content, last json.RawMessage) (record json.RawMessage, err error)
	// Install runs content and completes the record.
	Install(o Offer, content, record json.RawMessage) (json.RawMessage, error)
	// Trouble says what is wrong since then, empty if nothing is.
	Trouble(o Offer, record json.RawMessage) string
	// Undo puts back what was before Install, also if that ended halfway. The
	// record it returns is for the next rollout.
	Undo(o Offer, record json.RawMessage) (json.RawMessage, error)
}

type trialFile struct {
	SchemaVersion int          `json:"schemaVersion"`
	State         RolloutState `json:"state"`
	Offer         Offer        `json:"offer"` // of State
	// Record belongs to the rollout RecordOf, if it is still installed.
	Record   json.RawMessage `json:"record,omitempty"`
	RecordOf string          `json:"recordOf,omitempty"`
	Ends     time.Time       `json:"ends,omitzero"`
	// Stopped says that the server ended as it should.
	Stopped bool `json:"stopped,omitempty"`
}

func readTrial(path string) (trialFile, error) {
	return readFile(path, "the last rollout cannot be undone any more", trialSchema, func(f trialFile) int { return f.SchemaVersion })
}

// Interrupted returns the record of a trial during which this server ended
// unexpectedly, nil if there is none. Its flows should not start before they
// are put back: maybe they are why.
func Interrupted(path string) json.RawMessage {
	f, err := readTrial(path)
	if err != nil || f.State.State != OnTrial || f.Stopped {
		return nil
	}
	return f.Record
}

// trials carries out what the hub offers, one after the other.
type trials struct {
	path      string
	installer Installer
	fetch     func(ctx context.Context, o Offer) (json.RawMessage, error)
	// hub says whether this server has a hub, and is connected to it.
	hub func() (has, connected bool)
	// changed hears of every new state.
	changed func(Offer, RolloutState)

	requests chan func(context.Context)
	stop     context.CancelFunc
	done     chan struct{}

	mu   sync.Mutex
	file trialFile // only the goroutine of run writes it
}

func openTrials(path string, t *trials) (*trials, error) {
	var err error
	t.path = path
	if t.file, err = readTrial(path); err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	t.requests, t.stop, t.done = make(chan func(context.Context), 8), stop, make(chan struct{})
	go func() {
		defer close(t.done)
		t.run(ctx)
	}()
	return t, nil
}

func (t *trials) state() *RolloutState {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file.State.ID == "" {
		return nil
	}
	s := t.file.State
	return &s
}

// save writes f and then uses it.
func (t *trials) save(f trialFile) error {
	f.SchemaVersion = trialSchema
	if t.path != "" {
		data, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if err := state.WriteFileAtomic(t.path, data, 0o600); err != nil {
			return err
		}
	}
	t.mu.Lock()
	t.file = f
	t.mu.Unlock()
	return nil
}

// enter saves f with another state and tells of it.
func (t *trials) enter(f trialFile, state, reason, text string) error {
	if r := []rune(text); len(r) > maxReason {
		text = string(r[:maxReason]) + "…"
	}
	f.State = RolloutState{ID: f.Offer.ID, State: state, Reason: reason, Text: text, Since: time.Now().UTC()}
	err := t.save(f)
	if err != nil {
		slog.Error("the state of a rollout could not be written", "err", err)
		if state != OnTrial { // it is true all the same
			t.mu.Lock()
			t.file = f
			t.mu.Unlock()
		}
	}
	if err == nil || state != OnTrial {
		slog.Info("rollout of the hub", "rollout", f.Offer.ID, "state", state, "reason", reason, "text", text, "by", f.Offer.By)
		t.changed(f.Offer, f.State)
	}
	return err
}

func (t *trials) run(ctx context.Context) {
	if f := t.file; f.State.State == OnTrial && !f.Stopped {
		t.undo(ReasonCrash, "")
	} else if f.State.State == OnLoading || f.Stopped {
		f.Stopped = false
		if now := time.Now().UTC(); f.Ends.Before(now) {
			f.Ends = now // the time to reach the hub begins now
		}
		if f.State.State == OnLoading {
			f.State = RolloutState{} // the hub offers it again
		}
		_ = t.save(f)
	}
	ticker := time.NewTicker(trialTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			f := t.file
			f.Stopped = true
			if f.State.ID != "" {
				if err := t.save(f); err != nil {
					slog.Error("the state of a rollout could not be written", "err", err)
				}
			}
			return
		case do := <-t.requests:
			do(ctx)
		case <-ticker.C:
			t.look()
		}
	}
}

func (t *trials) close() {
	t.stop()
	<-t.done
}

func (t *trials) ask(do func(context.Context)) {
	select {
	case t.requests <- do:
	default: // the hub asks again
	}
}

// offer begins a trial. The same offer again changes nothing: another attempt
// has an ID of its own.
func (t *trials) offer(o Offer, allowed bool) {
	t.ask(func(ctx context.Context) { t.take(ctx, o, allowed) })
}

func (t *trials) take(ctx context.Context, o Offer, allowed bool) {
	f := t.file
	if o.ID == "" || f.State.ID == o.ID || f.State.State == OnTrial {
		return // the hub offers it again later
	}
	f.Offer = o
	if !allowed || t.installer == nil {
		_ = t.enter(f, OnRefused, ReasonDenied, "")
		return
	}
	_ = t.enter(f, OnLoading, "", "")
	content, err := t.load(ctx, o)
	if err != nil {
		if ctx.Err() == nil {
			_ = t.enter(f, OnRefused, ReasonContent, err.Error())
		}
		return
	}
	refuse := func(err error) {
		var why *Refusal
		if !errors.As(err, &why) {
			why = &Refusal{ReasonFailed, err.Error()}
		}
		_ = t.enter(f, OnRefused, why.Reason, why.Text)
	}
	record, err := t.installer.Prepare(o, content, f.Record)
	if err != nil {
		refuse(err)
		return
	}
	next := f
	next.Record, next.RecordOf, next.Stopped = record, o.ID, false
	next.Ends = time.Now().Add(time.Duration(o.Seconds) * time.Second).UTC()
	// On disk before anything changes: whatever happens now can be undone.
	if t.enter(next, OnTrial, "", "") != nil {
		refuse(errors.New("the state could not be written"))
		return
	}
	record, err = t.installer.Install(o, content, record)
	if err != nil {
		t.undo(ReasonFailed, err.Error())
		return
	}
	next = t.file
	next.Record, next.Ends = record, time.Now().Add(time.Duration(o.Seconds)*time.Second).UTC()
	if err := t.save(next); err != nil {
		t.undo(ReasonFailed, "the state could not be written")
	}
}

// load gets the content; a line that is bad for a moment is no reason to
// refuse it.
func (t *trials) load(ctx context.Context, o Offer) (content json.RawMessage, err error) {
	for try := range fetchTries {
		if try > 0 {
			select {
			case <-time.After(fetchRetry):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if content, err = t.fetch(ctx, o); err == nil || ctx.Err() != nil {
			return content, err
		}
	}
	return nil, err
}

// look ends a trial when something is wrong, or when its time is over.
func (t *trials) look() {
	f := t.file
	if f.State.State != OnTrial {
		return
	}
	if text := t.installer.Trouble(f.Offer, f.Record); text != "" {
		t.undo(ReasonTrouble, text)
		return
	}
	over := time.Since(f.Ends)
	if over < 0 {
		return
	}
	if has, connected := t.hub(); has && !connected {
		if over >= reconnectTime {
			t.undo(ReasonHub, "")
		}
		return
	}
	_ = t.enter(f, OnDone, "", "")
}

// takeBack undoes the rollout with this ID, also one that is done.
func (t *trials) takeBack(id string) {
	t.ask(func(context.Context) {
		f := t.file
		switch {
		case f.State.ID == id && (f.State.State == OnRefused || f.State.State == OnUndone || f.State.State == OnLoading):
		case f.RecordOf == id:
			t.undo(ReasonAsked, "")
		}
	})
}

// undo puts back what was before the rollout of the record.
func (t *trials) undo(reason, text string) {
	f := t.file
	f.Offer.ID = f.RecordOf
	record, err := t.installer.Undo(f.Offer, f.Record)
	if err != nil {
		slog.Error("a rollout could not be undone", "rollout", f.Offer.ID, "err", err)
		_ = t.enter(f, OnStuck, reason, joinText(text, err.Error()))
		return
	}
	f.Record, f.RecordOf, f.Ends = record, "", time.Time{}
	_ = t.enter(f, OnUndone, reason, text)
}

func joinText(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
