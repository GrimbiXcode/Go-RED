package fleet

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// The hub's side of standby groups; duty.go says how they work.

const (
	standbySchema = 1
	maxGroups     = 500
	maxMembers    = 5
	maxGroupName  = 100
)

// switchTime is how long the hub waits for a server somebody chose before it
// takes another one.
var switchTime = time.Minute

// Errors of standby groups.
var (
	ErrNoGroup    = errors.New("there is no such standby group")
	ErrGroupName  = errors.New("a standby group needs a name of up to 100 characters")
	ErrGroupSize  = errors.New("a standby group has two to five servers of the fleet, one of them active")
	ErrGroupTime  = errors.New("the time without the hub must be between 10 and 3600 seconds")
	ErrInGroup    = errors.New("one of the servers is in a standby group already")
	ErrNotAllowed = errors.New("each server has to be connected and has to allow this hub to decide where the flows run")
	ErrNotReady   = errors.New("this server cannot take over now")
	ErrGroupsFull = errors.New("there are too many standby groups")
	ErrMember     = errors.New("this server belongs to a standby group; delete the group first")
)

// StandbyGroup are servers of which only one runs its flows.
type StandbyGroup struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	By      string    `json:"by,omitempty"`
	Created time.Time `json:"created"`
	Members []string  `json:"members"` // IDs
	// Seconds is how long the active server goes on without the hub.
	Seconds int `json:"seconds"`
	// Holder has the lease, or had it last if it ran out; Run is which start
	// of that server. Since is when it got it.
	Holder string    `json:"holder,omitempty"`
	Run    string    `json:"run,omitempty"`
	Since  time.Time `json:"since,omitzero"`
	// Alone is a server that was active and left: it runs its flows by
	// itself, so nobody takes over until somebody says so.
	Alone string `json:"alone,omitempty"`

	// Wanted is the server somebody chose to be the next active one.
	Wanted string `json:"-"`
	// Lost says that the lease ran out and no other server took it.
	Lost bool `json:"-"`

	wantedAt time.Time
	// renewed is when the lease was last asked for; after a start of the
	// hub, that start, since it does not know better.
	renewed time.Time
	// unsure are servers that may run their flows without a lease, since the
	// group is new, and have not said that they do not.
	unsure map[string]bool
}

func (g *StandbyGroup) ends() time.Time {
	return g.renewed.Add(time.Duration(g.Seconds)*leaseUnit + grace)
}

// TakeoverSeconds is after what time at most another server takes over.
func (g *StandbyGroup) TakeoverSeconds() int { return g.Seconds + int(graceTime/time.Second) }

type standbyFile struct {
	SchemaVersion int            `json:"schemaVersion"`
	Groups        []StandbyGroup `json:"groups"`
}

// StandbyEvent is a change of who is active.
type StandbyEvent struct {
	Group StandbyGroup
	// Active is the new one; empty: Was gave the lease back or left, and no
	// other server has it yet.
	Active, Was string
}

// Standbys are the standby groups of a hub.
type Standbys struct {
	path    string
	hub     *Hub
	onEvent func(StandbyEvent)
	now     func() time.Time

	mu     sync.Mutex // before Hub.mu
	groups []*StandbyGroup
}

// OpenStandbys loads the groups at path; empty keeps them in memory. If the
// file is damaged, active servers go on and the others wait for somebody.
// onEvent must not block.
func OpenStandbys(path string, hub *Hub, onEvent func(StandbyEvent)) (*Standbys, error) {
	s := &Standbys{path: path, hub: hub, onEvent: onEvent, now: time.Now}
	f, err := readFile(path, "the standby groups are gone", standbySchema, func(f standbyFile) int { return f.SchemaVersion })
	if err != nil {
		return nil, err
	}
	for _, g := range f.Groups {
		g.renewed = s.now()
		if g.Holder == "" { // maybe the group was just made
			g.unsure = map[string]bool{}
			for _, id := range g.Members {
				g.unsure[id] = true
			}
		}
		s.groups = append(s.groups, &g)
	}
	hub.mu.Lock()
	hub.standbys = s
	hub.mu.Unlock()
	return s, nil
}

func (h *Hub) standby() *Standbys {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.standbys
}

// ready reports whether a server is connected and lets the hub decide.
func (h *Hub) ready(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.links[id] != nil && h.statuses[id] != nil && h.statuses[id].Allow.Standby
}

func (h *Hub) nameOf(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.file.Servers {
		if m.ID == id {
			return cmp.Or(m.Name, m.ID)
		}
	}
	return id
}

// askedForLease answers a server. Whatever is not in a group, or has no
// Standbys, may run.
func (h *Hub) askedForLease(id string, l *link, ask dutyAsk) {
	s := h.standby()
	if s == nil {
		return // it cannot know; servers of a group stay as they are
	}
	if answer := s.asked(id, l, ask); answer != nil {
		_ = l.send(message{Type: typeLease, Lease: answer})
	}
}

func (s *Standbys) save() error {
	if s.path == "" {
		return nil
	}
	f := standbyFile{SchemaVersion: standbySchema, Groups: []StandbyGroup{}}
	for _, g := range s.groups {
		f.Groups = append(f.Groups, *g)
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(s.path, data, 0o600)
}

func (s *Standbys) of(server string) *StandbyGroup {
	for _, g := range s.groups {
		if slices.Contains(g.Members, server) {
			return g
		}
	}
	return nil
}

func (s *Standbys) has(server string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.of(server) != nil
}

// nudge makes servers ask now.
func (s *Standbys) nudge(servers ...string) {
	for _, id := range servers {
		go s.hub.tell(id, message{Type: typeLease, Lease: &lease{}})
	}
}

func others(g *StandbyGroup, id string) []string {
	return slices.DeleteFunc(slices.Clone(g.Members), func(m string) bool { return m == id })
}

func (s *Standbys) event(g *StandbyGroup, active, was string) {
	slog.Info("standby group", "group", g.Name, "active", active, "was", was)
	if s.onEvent != nil {
		s.onEvent(StandbyEvent{Group: s.copy(g), Active: active, Was: was})
	}
}

// asked decides about the lease; nil means no answer.
func (s *Standbys) asked(id string, l *link, ask dutyAsk) *lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	// What an older connection still had on the way does not count.
	s.hub.mu.Lock()
	current := s.hub.links[id] == l
	s.hub.mu.Unlock()
	if !current {
		return nil
	}
	g := s.of(id)
	if g == nil {
		return &lease{Ref: ask.Ref}
	}
	active := s.decide(g, id, ask)
	answer := &lease{Ref: ask.Ref, Group: g.ID, Name: g.Name, Seconds: g.Seconds, Active: active, Yours: !active && g.Holder == id && g.Run == ask.Run}
	if g.Holder != "" && s.now().Before(g.ends()) {
		answer.Holder = s.hub.nameOf(g.Holder)
	}
	return answer
}

func (s *Standbys) decide(g *StandbyGroup, id string, ask dutyAsk) bool {
	now := s.now()
	if !ask.Active {
		delete(g.unsure, id)
	}
	if g.Wanted != "" && now.Sub(g.wantedAt) > switchTime {
		g.Wanted = ""
	}
	waits := g.Wanted != "" && g.Wanted != id && s.hub.ready(g.Wanted)
	// A server that started again, or a copy of it, has to wait: nobody
	// knows whether the other one has stopped.
	holds := g.Holder == id && g.Run == ask.Run
	switch {
	case holds && ask.Released:
		was := *g
		g.Holder, g.Run = "", ""
		if err := s.save(); err != nil {
			slog.Error("the standby groups cannot be written", "err", err)
			*g = was
			return false
		}
		s.event(g, "", id)
		s.nudge(others(g, id)...)
		return false
	case ask.Released, g.Alone != "", waits:
		return false
	case holds:
		g.renewed, g.Wanted = now, ""
		return true
	case g.Holder != "" && now.Before(g.ends()):
		return false
	case !ask.Active && len(g.unsure) > 0 && now.Before(g.ends()):
		return false
	}
	was := *g
	g.Holder, g.Run, g.Since, g.Wanted, g.renewed = id, ask.Run, now.UTC(), "", now
	if err := s.save(); err != nil {
		// After a restart the hub would not know who is active.
		slog.Error("no server can take over: the standby groups cannot be written", "err", err)
		*g = was
		return false
	}
	g.unsure = nil
	s.event(g, id, was.Holder)
	s.nudge(others(g, id)...)
	return true
}

// left: a server left its group by itself, so it runs its flows from now on.
func (s *Standbys) left(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.of(id)
	if g == nil {
		return
	}
	g.Members = others(g, id)
	delete(g.unsure, id)
	was := ""
	if g.Holder == id {
		g.Alone, g.Holder, g.Run, was = id, "", "", id
	}
	if err := s.save(); err != nil {
		slog.Error("the standby groups cannot be written", "err", err)
	}
	slog.Warn("a server left its standby group", "group", g.Name, "server", id, "active", was != "")
	if was != "" {
		s.event(g, "", was)
	}
}

func (s *Standbys) copy(g *StandbyGroup) StandbyGroup {
	c := *g
	c.Members, c.unsure = slices.Clone(g.Members), nil
	c.Lost = g.Holder != "" && !s.now().Before(g.ends())
	return c
}

// List returns the groups by name.
func (s *Standbys) List() []StandbyGroup {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]StandbyGroup, 0, len(s.groups))
	for _, g := range s.groups {
		out = append(out, s.copy(g))
	}
	slices.SortFunc(out, func(a, b StandbyGroup) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Create makes a group; active is the member that runs its flows first.
func (s *Standbys) Create(name, by string, members []string, active string, seconds int) (StandbyGroup, error) {
	name = strings.TrimSpace(name)
	members = slices.Compact(slices.Sorted(slices.Values(members)))
	switch {
	case name == "" || len([]rune(name)) > maxGroupName:
		return StandbyGroup{}, ErrGroupName
	case len(members) < 2 || len(members) > maxMembers || !slices.Contains(members, active):
		return StandbyGroup{}, ErrGroupSize
	case seconds < MinLease || seconds > MaxLease:
		return StandbyGroup{}, ErrGroupTime
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.groups) >= maxGroups {
		return StandbyGroup{}, ErrGroupsFull
	}
	now := s.now()
	g := &StandbyGroup{ID: randomSecret()[:12], Name: name, By: by, Created: now.UTC(), Members: members, Seconds: seconds, Wanted: active, wantedAt: now, renewed: now, unsure: map[string]bool{}}
	for _, id := range members {
		if s.of(id) != nil {
			return StandbyGroup{}, ErrInGroup
		}
		if !s.hub.ready(id) {
			return StandbyGroup{}, ErrNotAllowed
		}
		g.unsure[id] = id != active
	}
	delete(g.unsure, active)
	s.groups = append(s.groups, g)
	if err := s.save(); err != nil {
		s.groups = s.groups[:len(s.groups)-1]
		return StandbyGroup{}, err
	}
	s.nudge(members...)
	return s.copy(g), nil
}

func (s *Standbys) find(id string) (int, error) {
	i := slices.IndexFunc(s.groups, func(g *StandbyGroup) bool { return g.ID == id })
	if i < 0 {
		return i, ErrNoGroup
	}
	return i, nil
}

// SwitchTo makes another server of a group the active one, as soon as the one
// before has stopped its flows.
func (s *Standbys) SwitchTo(id, server string) (StandbyGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.find(id)
	if err != nil {
		return StandbyGroup{}, err
	}
	g := s.groups[i]
	if !slices.Contains(g.Members, server) || !s.hub.ready(server) {
		return StandbyGroup{}, ErrNotReady
	}
	if g.Alone != "" {
		alone := g.Alone
		g.Alone = ""
		if err := s.save(); err != nil {
			g.Alone = alone
			return StandbyGroup{}, err
		}
	}
	if g.Holder != server {
		g.Wanted, g.wantedAt = server, s.now()
	}
	s.nudge(g.Members...)
	return s.copy(g), nil
}

// Delete ends a group. Its active server goes on by itself, the others wait
// until somebody there says that they should run their flows.
func (s *Standbys) Delete(id string) (StandbyGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.find(id)
	if err != nil {
		return StandbyGroup{}, err
	}
	g, was := s.groups[i], s.groups
	s.groups = slices.Delete(slices.Clone(s.groups), i, i+1)
	if err := s.save(); err != nil {
		s.groups = was
		return StandbyGroup{}, err
	}
	s.nudge(g.Members...)
	return s.copy(g), nil
}
