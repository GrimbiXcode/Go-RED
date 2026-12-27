package fleet

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// States of a rollout. What a user can do about it: see actions.
const (
	RolloutWaiting = "waiting" // for the approval of a second person
	RolloutRunning = "running"
	RolloutPaused  = "paused"  // a stage is done, somebody has to go on
	RolloutStopped = "stopped" // after a failure, or by a user
	RolloutDone    = "done"
	RolloutUndoing = "undoing"
	RolloutUndone  = "undone"
	RolloutEnded   = "ended" // given up
)

// States of a server in a rollout, beside those it reports itself (OnTrial).
const (
	TargetWaiting = "waiting"
	TargetSent    = "sent"    // it has not answered yet
	TargetSkipped = "skipped" // a user went on without it
	TargetGone    = "gone"    // it is not in the fleet any more
)

// Things to do with a rollout.
const (
	ActionApprove  = "approve"
	ActionContinue = "continue" // leaves out servers that failed
	ActionRetry    = "retry"    // tries them again
	ActionStop     = "stop"
	ActionUndo     = "undo"
	ActionEnd      = "end"
)

// Errors of rollouts.
var (
	ErrNoRollout  = errors.New("there is no such rollout")
	ErrTargets    = errors.New("choose at least one server of the fleet")
	ErrStages     = errors.New("the stages must grow, as numbers of servers or percentages")
	ErrInRollout  = errors.New("one of the servers is in a rollout that has not ended")
	ErrAction     = errors.New("this cannot be done with the rollout now")
	ErrSamePerson = errors.New("somebody else has to approve it")
	ErrNoName     = errors.New("rollouts that need an approval need logins with user names")
	ErrTooLarge   = errors.New("the flows are too large for a rollout")
)

const (
	rolloutSchema = 1
	rolloutsKept  = 30
	maxStages     = 10
)

var (
	rolloutTick = time.Second
	// askAgain is when a server that does not answer is asked again.
	askAgain = 30 * time.Second
)

// Stage is how many servers have the flows at its end: Count or, if that is
// 0, Percent of all.
type Stage struct {
	Count   int `json:"count,omitempty"`
	Percent int `json:"percent,omitempty"`
}

func (s Stage) of(n int) int {
	if s.Count > 0 {
		return min(s.Count, n)
	}
	return min((n*s.Percent+99)/100, n)
}

// RolloutFlow is a flow that is rolled out.
type RolloutFlow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RolloutPlan is what a user wants.
type RolloutPlan struct {
	Name  string        `json:"name"`
	By    string        `json:"by,omitempty"`
	Flows []RolloutFlow `json:"flows"`
	// Version is the hash of the version of the project, empty for the drafts.
	Version string `json:"version,omitempty"`
	// Secrets names nodes whose secrets the servers have to know themselves.
	Secrets []string `json:"secrets,omitempty"`
	// Stages come one after the other; after the last one all have it.
	Stages []Stage `json:"stages"`
	// Pause waits for a user after each stage.
	Pause bool `json:"pause,omitempty"`
	// UndoAll undoes it everywhere when it fails on a server.
	UndoAll bool `json:"undoAll,omitempty"`
	// Approval means that a second person has to agree.
	Approval bool `json:"approval,omitempty"`

	Seconds   int  `json:"seconds"`
	MaxErrors int  `json:"maxErrors"`
	Overwrite bool `json:"overwrite,omitempty"`
}

// Target is a server of a rollout.
type Target struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Text   string    `json:"text,omitempty"`
	Since  time.Time `json:"since,omitzero"`
	// Attempt is the last one, from 1.
	Attempt int `json:"attempt,omitempty"`

	asked time.Time
}

func (t *Target) failed() bool {
	return t.State == OnRefused || t.State == OnUndone || t.State == OnStuck
}

func (t *Target) active() bool {
	return t.State == TargetSent || t.State == OnLoading || t.State == OnTrial
}

func (t *Target) out() bool { return t.State == TargetSkipped || t.State == TargetGone }

// Rollout is a plan and how far it is.
type Rollout struct {
	SchemaVersion int    `json:"schemaVersion"`
	ID            string `json:"id"`
	RolloutPlan
	Created    time.Time `json:"created"`
	State      string    `json:"state"`
	Since      time.Time `json:"since"`
	Stage      int       `json:"stage"` // index in Stages
	ApprovedBy string    `json:"approvedBy,omitempty"`
	Hash       string    `json:"hash"`
	Targets    []Target  `json:"targets"`
}

// Over reports whether nothing happens any more.
func (r *Rollout) Over() bool {
	return r.State == RolloutDone || r.State == RolloutUndone || r.State == RolloutEnded
}

// Goal is how many servers have the flows at the end of the current stage.
func (r *Rollout) Goal() int {
	n := 0
	for i := range r.Targets {
		if !r.Targets[i].out() {
			n++
		}
	}
	if r.Stage >= len(r.Stages) {
		return n
	}
	return r.Stages[r.Stage].of(n)
}

func (r *Rollout) clone() Rollout {
	c := *r
	c.Targets = slices.Clone(r.Targets)
	return c
}

func (r *Rollout) offerID(t *Target) string { return r.ID + "." + strconv.Itoa(t.Attempt) }

// Rollouts brings flows to the servers of a hub, stage by stage.
type Rollouts struct {
	dir string
	hub *Hub
	// onState, if set, hears when a rollout enters a state by itself.
	onState func(Rollout)

	mu      sync.Mutex
	list    []*Rollout // newest first
	content map[string]json.RawMessage
	stop    chan struct{}
	done    chan struct{}
}

// OpenRollouts loads the rollouts of dir (empty: in memory) and goes on with
// them. onState, if set, hears when one enters a state by itself.
func OpenRollouts(dir string, hub *Hub, onState func(Rollout)) (*Rollouts, error) {
	rs := &Rollouts{dir: dir, hub: hub, onState: onState, content: map[string]json.RawMessage{}, stop: make(chan struct{}), done: make(chan struct{})}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("rollouts: %w", err)
		}
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if strings.HasSuffix(file, contentSuffix) {
				continue
			}
			r, err := readFile(file, "it does not go on", rolloutSchema, func(r Rollout) int { return r.SchemaVersion })
			if err != nil {
				return nil, err
			}
			if r.ID != "" {
				rs.list = append(rs.list, &r)
			}
		}
		slices.SortFunc(rs.list, func(a, b *Rollout) int { return cmp.Or(b.Created.Compare(a.Created), cmp.Compare(a.ID, b.ID)) })
	}
	go rs.run()
	return rs, nil
}

const contentSuffix = ".content.json"

func (rs *Rollouts) run() {
	defer close(rs.done)
	ticker := time.NewTicker(rolloutTick)
	defer ticker.Stop()
	for {
		select {
		case <-rs.stop:
			return
		case <-ticker.C:
			rs.look()
		}
	}
}

// Close stops; open rollouts go on when they are opened again.
func (rs *Rollouts) Close() {
	close(rs.stop)
	<-rs.done
}

// List returns the rollouts, newest first.
func (rs *Rollouts) List() []Rollout {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	out := make([]Rollout, len(rs.list))
	for i, r := range rs.list {
		out[i] = r.clone()
	}
	return out
}

// save writes r; the caller holds mu.
func (rs *Rollouts) save(r *Rollout) error {
	if rs.dir == "" {
		return nil
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(filepath.Join(rs.dir, r.ID+".json"), data, 0o600)
}

func checkStages(stages []Stage) bool {
	for i, s := range stages {
		if s.Count < 0 || s.Percent < 0 || s.Percent > 100 || (s.Count == 0) == (s.Percent == 0) {
			return false
		}
		if i > 0 && s.Count > 0 && (stages[i-1].Count >= s.Count || stages[i-1].Percent > 0) || i > 0 && s.Percent > 0 && stages[i-1].Percent >= s.Percent {
			return false
		}
	}
	return len(stages) <= maxStages
}

// Create begins a rollout to the servers with these IDs, or lets it wait for
// its approval.
func (rs *Rollouts) Create(p RolloutPlan, content json.RawMessage, servers []string) (Rollout, error) {
	if !checkStages(p.Stages) {
		return Rollout{}, ErrStages
	}
	if len(content) > MaxContent {
		return Rollout{}, ErrTooLarge
	}
	if p.Approval && p.By == "" {
		return Rollout{}, ErrNoName
	}
	known := map[string]Server{}
	for _, s := range rs.hub.Servers() {
		known[s.ID] = s
	}
	now := time.Now().UTC()
	r := &Rollout{SchemaVersion: rolloutSchema, ID: now.Format("20060102-150405-") + strings.ToLower(randomSecret()[:4]), RolloutPlan: p, Created: now, State: RolloutRunning, Since: now, Hash: hash(string(content))}
	r.ID = strings.Map(func(c rune) rune {
		if c == '_' {
			return 'x'
		}
		return c
	}, r.ID)
	if p.Approval {
		r.State = RolloutWaiting
	}
	for _, id := range servers {
		s, ok := known[id]
		if !ok {
			return Rollout{}, ErrTargets
		}
		delete(known, id) // once
		r.Targets = append(r.Targets, Target{ID: id, Name: cmp.Or(s.Name, id), State: TargetWaiting})
	}
	if len(r.Targets) == 0 {
		return Rollout{}, ErrTargets
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, other := range rs.list {
		if other.Over() {
			continue
		}
		for _, t := range other.Targets {
			if !t.out() && slices.Contains(servers, t.ID) {
				return Rollout{}, ErrInRollout
			}
		}
	}
	if rs.dir != "" {
		if err := state.WriteFileAtomic(filepath.Join(rs.dir, r.ID+contentSuffix), content, 0o600); err != nil {
			return Rollout{}, err
		}
	} else {
		rs.content[r.ID] = content
	}
	if err := rs.save(r); err != nil {
		return Rollout{}, err
	}
	rs.list = slices.Insert(rs.list, 0, r)
	rs.prune()
	return r.clone(), nil
}

// prune drops the oldest rollouts that are over.
func (rs *Rollouts) prune() {
	over := 0
	rs.list = slices.DeleteFunc(rs.list, func(r *Rollout) bool {
		if r.Over() {
			over++
		}
		if !r.Over() || over <= rolloutsKept {
			return false
		}
		delete(rs.content, r.ID)
		if rs.dir != "" {
			_ = os.Remove(filepath.Join(rs.dir, r.ID+".json"))
			_ = os.Remove(filepath.Join(rs.dir, r.ID+contentSuffix))
		}
		return true
	})
}

// enter changes the state; the caller holds mu.
func (r *Rollout) enter(state string) { r.State, r.Since = state, time.Now().UTC() }

func (t *Target) enter(s RolloutState) {
	t.State, t.Reason, t.Text, t.Since = s.State, s.Reason, s.Text, s.Since
}

// actions are what a user can do in each state.
var actions = map[string][]string{
	RolloutWaiting: {ActionApprove, ActionEnd},
	RolloutRunning: {ActionStop, ActionUndo},
	RolloutPaused:  {ActionContinue, ActionUndo, ActionEnd},
	RolloutStopped: {ActionRetry, ActionContinue, ActionUndo, ActionEnd},
	RolloutUndoing: {ActionEnd},
	RolloutDone:    {ActionUndo},
	RolloutEnded:   {ActionUndo},
}

// Actions are what a user can do now.
func (r *Rollout) Actions() []string {
	out := slices.Clone(actions[r.State])
	reached := slices.ContainsFunc(r.Targets, func(t Target) bool { return t.active() || t.State == OnDone })
	return slices.DeleteFunc(out, func(a string) bool {
		return a == ActionUndo && !reached || a == ActionRetry && !slices.ContainsFunc(r.Targets, func(t Target) bool { return t.failed() })
	})
}

// Act does something with a rollout in the name of a user.
func (rs *Rollouts) Act(id, action, by string) (Rollout, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	i := slices.IndexFunc(rs.list, func(r *Rollout) bool { return r.ID == id })
	if i < 0 {
		return Rollout{}, ErrNoRollout
	}
	r := rs.list[i].clone()
	if !slices.Contains(r.Actions(), action) {
		return Rollout{}, ErrAction
	}
	switch action {
	case ActionApprove:
		if by == "" {
			return Rollout{}, ErrNoName
		}
		if strings.EqualFold(by, r.By) {
			return Rollout{}, ErrSamePerson
		}
		r.ApprovedBy = by
		r.enter(RolloutRunning)
	case ActionContinue, ActionRetry:
		for i := range r.Targets {
			t := &r.Targets[i]
			switch {
			case !t.failed():
			case action == ActionRetry:
				t.enter(RolloutState{State: TargetWaiting, Since: time.Now().UTC()})
			default:
				t.State = TargetSkipped // the reason stays
			}
		}
		if r.State == RolloutPaused {
			r.Stage++
		}
		r.enter(RolloutRunning)
	case ActionStop:
		r.enter(RolloutStopped)
	case ActionUndo:
		r.enter(RolloutUndoing)
	case ActionEnd:
		r.enter(RolloutEnded)
	}
	if err := rs.save(&r); err != nil {
		return Rollout{}, err
	}
	rs.list[i] = &r
	return r.clone(), nil
}

// look goes on with every rollout that is not over.
func (rs *Rollouts) look() {
	servers := map[string]Server{}
	for _, s := range rs.hub.Servers() {
		servers[s.ID] = s
	}
	rs.mu.Lock()
	var news []Rollout
	for _, r := range rs.list {
		if r.State == RolloutWaiting {
			continue
		}
		before := r.clone()
		r.update(servers)
		send := r.step(servers)
		if r.State != before.State || !slices.EqualFunc(r.Targets, before.Targets, func(a, b Target) bool { a.asked = b.asked; return a == b }) || r.Stage != before.Stage {
			if err := rs.save(r); err != nil {
				// Nothing goes out that the hub would not know after a restart.
				slog.Error("a rollout cannot go on, its state cannot be written", "rollout", r.ID, "err", err)
				*r = before
				continue
			}
		}
		if r.State != before.State {
			news = append(news, r.clone())
		}
		for id, m := range send {
			go rs.hub.tell(id, m)
		}
	}
	rs.mu.Unlock()
	if rs.onState != nil {
		for _, r := range news {
			rs.onState(r)
		}
	}
}

// update takes over what the servers report, also when it is over: a server
// that was away may still say how it went.
func (r *Rollout) update(servers map[string]Server) {
	for i := range r.Targets {
		t := &r.Targets[i]
		s, ok := servers[t.ID]
		switch {
		case !ok && t.State != TargetGone && !(r.Over() && !t.active()):
			t.enter(RolloutState{State: TargetGone, Since: time.Now().UTC()})
		case ok && t.Attempt > 0 && !t.out() && t.State != TargetWaiting && s.Status != nil && s.Status.Rollout != nil && s.Status.Rollout.ID == r.offerID(t):
			t.enter(*s.Status.Rollout)
		}
	}
}

// step decides what comes next and returns what to send to which server.
func (r *Rollout) step(servers map[string]Server) map[string]message {
	send := map[string]message{}
	now := time.Now()
	if r.State == RolloutUndoing {
		open := false
		for i := range r.Targets {
			t := &r.Targets[i]
			if !t.active() && t.State != OnDone {
				continue
			}
			s := servers[t.ID]
			if s.Online && s.Status != nil {
				switch reported := s.Status.Rollout; {
				case reported != nil && reported.ID != r.offerID(t) && (reported.State == OnDone || reported.State == OnTrial):
					t.enter(RolloutState{State: TargetSkipped, Reason: "later", Since: now.UTC()})
					continue
				case t.State == TargetSent && now.Sub(t.asked) > askAgain:
					t.enter(RolloutState{State: TargetSkipped, Since: now.UTC()}) // it never got it
					continue
				}
				if t.State != TargetSent && now.Sub(t.asked) > askAgain || t.asked.IsZero() || t.asked.Before(r.Since) {
					t.asked = now
					send[t.ID] = message{Type: typeUndo, ID: r.offerID(t)}
				}
			}
			open = true
		}
		if !open {
			r.enter(RolloutUndone)
		}
		return send
	}
	if r.State != RolloutRunning {
		return nil
	}
	done, active := 0, 0
	for i := range r.Targets {
		switch t := &r.Targets[i]; {
		case t.failed():
			if r.enter(RolloutStopped); r.UndoAll {
				r.enter(RolloutUndoing)
			}
			return nil
		case t.State == OnDone:
			done++
		case t.active():
			active++
		}
	}
	goal := r.Goal()
	if done >= goal && active == 0 {
		switch {
		case r.Stage >= len(r.Stages) || done == r.all():
			if r.enter(RolloutDone); done == 0 {
				r.enter(RolloutEnded)
			}
			return nil
		case r.Pause:
			r.enter(RolloutPaused)
			return nil
		}
		r.Stage++
		goal = r.Goal()
	}
	for i := range r.Targets {
		t := &r.Targets[i]
		s := servers[t.ID]
		if !s.Online || s.Status == nil || !s.Status.Allow.Rollout {
			continue
		}
		switch {
		case t.State == TargetWaiting && done+active < goal:
			t.Attempt++
			active++
			t.enter(RolloutState{State: TargetSent, Since: now.UTC()})
		case t.State == TargetSent && now.Sub(t.asked) > askAgain:
		default:
			continue
		}
		t.asked = now
		send[t.ID] = message{Type: typeRollout, Rollout: &Offer{ID: r.offerID(t), By: r.By, Hash: r.Hash, Seconds: r.Seconds, MaxErrors: r.MaxErrors, Overwrite: r.Overwrite}}
	}
	return send
}

// all is how many servers it is for.
func (r *Rollout) all() int {
	n := 0
	for i := range r.Targets {
		if !r.Targets[i].out() {
			n++
		}
	}
	return n
}

// Content answers a GET of ContentPath: a server fetches what it was offered.
func (rs *Rollouts) Content(w http.ResponseWriter, r *http.Request) {
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	server := rs.hub.member(secret)
	if server == "" {
		http.Error(w, "this server is not in the fleet", http.StatusUnauthorized)
		return
	}
	id := r.URL.Query().Get("rollout")
	rs.mu.Lock()
	name := ""
	for _, x := range rs.list {
		for i := range x.Targets {
			if t := &x.Targets[i]; t.ID == server && t.Attempt > 0 && x.offerID(t) == id && x.State != RolloutUndoing {
				name = x.ID
			}
		}
	}
	content := rs.content[name]
	rs.mu.Unlock()
	if name != "" && rs.dir != "" {
		var err error
		if content, err = os.ReadFile(filepath.Join(rs.dir, name+contentSuffix)); err != nil {
			slog.Error("the flows of a rollout cannot be read", "rollout", name, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	if name == "" {
		http.Error(w, "there is no such rollout for this server", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(content)
}
