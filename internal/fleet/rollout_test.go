package fleet

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

// machine is an Installer that keeps one text as its flows.
type machine struct {
	mu                               sync.Mutex
	runs, trouble                    string
	refuse, failInstall, failUndoing error
	installed                        []Offer
}

func (m *machine) set(fn func()) { m.mu.Lock(); defer m.mu.Unlock(); fn() }
func (m *machine) now() string   { m.mu.Lock(); defer m.mu.Unlock(); return m.runs }
func (m *machine) Prepare(_ Offer, _, _ json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, _ := json.Marshal(m.runs)
	return record, m.refuse
}
func (m *machine) Install(o Offer, content, record json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs, m.installed = string(content), append(m.installed, o)
	return record, m.failInstall
}
func (m *machine) Trouble(Offer, json.RawMessage) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trouble
}
func (m *machine) Undo(_ Offer, record json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failUndoing != nil {
		return nil, m.failUndoing
	}
	return nil, json.Unmarshal(record, &m.runs)
}

func fast(t *testing.T) {
	tick, roll, ask, retry := trialTick, rolloutTick, askAgain, fetchRetry
	trialTick, rolloutTick, askAgain, fetchRetry = 5*time.Millisecond, 5*time.Millisecond, 200*time.Millisecond, time.Millisecond
	t.Cleanup(func() { trialTick, rolloutTick, askAgain, fetchRetry = tick, roll, ask, retry })
}

// plant is a hub with servers that take its rollouts.
type plant struct {
	*Rollouts
	hub      *Hub
	ids      []string
	machines []*machine
	agents   []*Agent

	mu    sync.Mutex
	heard []string
}

func (p *plant) hear(r Rollout) { p.mu.Lock(); defer p.mu.Unlock(); p.heard = append(p.heard, r.State) }

func newPlant(t *testing.T, dir string, n int) *plant {
	fast(t)
	was := instance.Current()
	t.Cleanup(func() { instance.Set(was) })
	p := &plant{hub: newHub(t, "")}
	var err error
	p.Rollouts, err = OpenRollouts(dir, p.hub, p.hear)
	require.NoError(t, err)
	t.Cleanup(func() { p.Close() })
	server := serveHub(t, p.hub)
	server.Config.Handler.(*http.ServeMux).HandleFunc("GET "+ContentPath, func(w http.ResponseWriter, r *http.Request) { p.Content(w, r) })
	for i := range n {
		id := "cccccccc-0000-4000-8000-00000000000" + string(rune('0'+i))
		instance.Set(instance.Identity{ID: id, Name: "Linie " + string(rune('0'+i))})
		m := &machine{runs: "old"}
		a, err := OpenAgent(AgentOptions{Secrets: &memory{}, Status: status, Installer: m, TrialPath: filepath.Join(t.TempDir(), "r.json")})
		require.NoError(t, err)
		t.Cleanup(a.Close)
		require.NoError(t, a.Join(t.Context(), server.URL, invite(t, p.hub), ""))
		eventually(t, func() bool { return p.server(id).Status != nil })
		require.NoError(t, a.Allow(Access{Rollout: true}, false))
		eventually(t, func() bool { return p.server(id).Status.Allow.Rollout })
		p.ids, p.machines, p.agents = append(p.ids, id), append(p.machines, m), append(p.agents, a)
	}
	return p
}

func (p *plant) server(id string) Server {
	for _, s := range p.hub.Servers() {
		if s.ID == id {
			return s
		}
	}
	return Server{}
}

func (p *plant) states() []string {
	var out []string
	for _, t := range p.List()[0].Targets {
		text := t.State
		if t.Reason != "" {
			text += " " + t.Reason
		}
		out = append(out, text)
	}
	return out
}

func (p *plant) is(t *testing.T, state string, servers ...string) {
	t.Helper()
	assert.Eventually(t, func() bool { return p.List()[0].State == state }, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, state, p.List()[0].State, "%v", p.states())
	assert.Equal(t, servers, p.states())
}

func TestRolloutInStages(t *testing.T) {
	dir := t.TempDir()
	p := newPlant(t, dir, 3)
	r, err := p.Create(RolloutPlan{Name: "x", By: "anna", Stages: []Stage{{Count: 1}, {Percent: 50}}, Pause: true, MaxErrors: 3}, []byte(`"new"`), p.ids)
	require.NoError(t, err)
	assert.Equal(t, 1, r.Goal())
	p.is(t, RolloutPaused, OnDone, TargetWaiting, TargetWaiting)
	assert.Equal(t, []string{`"new"`, "old", "old"}, []string{p.machines[0].now(), p.machines[1].now(), p.machines[2].now()})
	assert.Equal(t, Offer{ID: r.ID + ".1", By: "anna", Hash: r.Hash, MaxErrors: 3}, p.machines[0].installed[0])
	_, err = p.Create(RolloutPlan{}, []byte("1"), p.ids[2:])
	assert.ErrorIs(t, err, ErrInRollout)
	_, err = p.Act(r.ID, ActionApprove, "bob")
	assert.ErrorIs(t, err, ErrAction)
	_, err = p.Act(r.ID, ActionContinue, "anna")
	require.NoError(t, err)
	p.is(t, RolloutPaused, OnDone, OnDone, TargetWaiting)

	// The hub starts again in between.
	p.Rollouts.Close()
	p.Rollouts, err = OpenRollouts(dir, p.hub, p.hear)
	require.NoError(t, err)
	_, err = p.Act(r.ID, ActionContinue, "anna")
	require.NoError(t, err)
	p.is(t, RolloutDone, OnDone, OnDone, OnDone)
	assert.Equal(t, []string{ActionUndo}, ptr(p.List()[0]).Actions())

	_, err = p.Act(r.ID, ActionUndo, "anna")
	require.NoError(t, err)
	p.is(t, RolloutUndone, OnUndone+" asked", OnUndone+" asked", OnUndone+" asked")
	for _, m := range p.machines {
		assert.Equal(t, "old", m.now())
		assert.Len(t, m.installed, 1, "once")
	}
	eventually(t, func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.heard) == 4 })
	assert.Equal(t, []string{RolloutPaused, RolloutPaused, RolloutDone, RolloutUndone}, p.heard)
}

func ptr[T any](v T) *T { return &v }

func TestRolloutStopsAtAFault(t *testing.T) {
	p := newPlant(t, "", 3)
	p.machines[1].trouble = "too hot"
	r, err := p.Create(RolloutPlan{Name: "x", Stages: []Stage{{Count: 1}, {Count: 2}}, Seconds: 0, MaxErrors: -1}, []byte("1"), p.ids)
	require.NoError(t, err)
	p.is(t, RolloutStopped, OnDone, OnUndone+" trouble", TargetWaiting)
	assert.Equal(t, "too hot", p.List()[0].Targets[1].Text)
	assert.Equal(t, []string{"1", "old", "old"}, []string{p.machines[0].now(), p.machines[1].now(), p.machines[2].now()})

	p.machines[1].set(func() { p.machines[1].trouble, p.machines[1].refuse = "", &Refusal{ReasonChanged, "Presse"} })
	_, err = p.Act(r.ID, ActionRetry, "")
	require.NoError(t, err)
	p.is(t, RolloutStopped, OnDone, OnRefused+" changed", TargetWaiting)
	assert.Equal(t, 2, p.List()[0].Targets[1].Attempt)
	_, err = p.Act(r.ID, ActionContinue, "")
	require.NoError(t, err)
	p.is(t, RolloutDone, OnDone, TargetSkipped+" changed", OnDone)

	p.machines[2].set(func() { p.machines[2].failInstall = errors.New("no broker") })
	_, err = p.Create(RolloutPlan{Name: "y", UndoAll: true, Stages: []Stage{{Percent: 34}}}, []byte("2"), []string{p.ids[0], p.ids[2]})
	require.NoError(t, err)
	p.is(t, RolloutUndone, OnUndone+" asked", OnUndone+" failed")
	assert.Equal(t, "1", p.machines[0].now(), "back to the rollout before")
}

func TestRolloutNeedsAnApproval(t *testing.T) {
	p := newPlant(t, "", 1)
	_, err := p.Create(RolloutPlan{Approval: true}, []byte("1"), p.ids)
	assert.ErrorIs(t, err, ErrNoName)
	r, err := p.Create(RolloutPlan{Approval: true, By: "anna"}, []byte("1"), p.ids)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, "old", p.machines[0].now())
	_, err = p.Act(r.ID, ActionApprove, "Anna")
	assert.ErrorIs(t, err, ErrSamePerson)
	_, err = p.Act(r.ID, ActionApprove, "")
	assert.ErrorIs(t, err, ErrNoName)
	_, err = p.Act(r.ID, ActionApprove, "bob")
	require.NoError(t, err)
	p.is(t, RolloutDone, OnDone)
	assert.Equal(t, "bob", p.List()[0].ApprovedBy)
}

func TestRolloutOnlyWhereItIsAllowed(t *testing.T) {
	p := newPlant(t, "", 1)
	require.NoError(t, p.agents[0].Allow(Access{Log: true}, false))
	eventually(t, func() bool { return !p.server(p.ids[0]).Status.Allow.Rollout })
	r, err := p.Create(RolloutPlan{}, []byte("1"), p.ids)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	p.is(t, RolloutRunning, TargetWaiting)

	// The server does not trust the hub to look first.
	p.hub.tell(p.ids[0], message{Type: typeRollout, Rollout: &Offer{ID: "other.1", Hash: hash("1")}})
	eventually(t, func() bool {
		s := p.agents[0].Rollout()
		return s != nil && s.State == OnRefused && s.Reason == ReasonDenied
	})
	assert.Equal(t, "old", p.machines[0].now())
	_, err = p.Act(r.ID, ActionStop, "")
	require.NoError(t, err)
	_, err = p.Act(r.ID, ActionEnd, "")
	require.NoError(t, err)
	p.is(t, RolloutEnded, TargetWaiting)

	// It fetches nothing that was not for it.
	_, err = p.agents[0].fetch(t.Context(), Offer{ID: r.ID + ".1", Hash: r.Hash})
	assert.ErrorContains(t, err, "404")
}

func TestRolloutPlans(t *testing.T) {
	p := newPlant(t, "", 1)
	for _, stages := range [][]Stage{{{}}, {{Count: 1, Percent: 1}}, {{Count: -1}}, {{Percent: 101}}, {{Count: 2}, {Count: 2}}, {{Percent: 20}, {Percent: 10}}, {{Percent: 10}, {Count: 5}}, make([]Stage, 11)} {
		_, err := p.Create(RolloutPlan{Stages: stages}, nil, p.ids)
		assert.ErrorIs(t, err, ErrStages, "%v", stages)
	}
	for _, servers := range [][]string{nil, {"x"}, {p.ids[0], p.ids[0]}} {
		_, err := p.Create(RolloutPlan{}, nil, servers)
		assert.ErrorIs(t, err, ErrTargets)
	}
	_, err := p.Create(RolloutPlan{}, make([]byte, MaxContent+1), p.ids)
	assert.ErrorIs(t, err, ErrTooLarge)
	assert.Equal(t, []int{1, 1, 2, 3}, []int{Stage{Count: 1}.of(3), Stage{Percent: 10}.of(3), Stage{Percent: 34}.of(3), Stage{Count: 9}.of(3)})
}

// trialOf opens a server with a trial file, without a hub.
func trialOf(t *testing.T, path string, m *machine, has, connected bool) (*trials, func() RolloutState) {
	x, err := openTrials(path, &trials{installer: m, changed: func(Offer, RolloutState) {}, hub: func() (bool, bool) { return has, connected },
		fetch: nil})
	require.NoError(t, err)
	return x, func() RolloutState {
		if s := x.state(); s != nil {
			return *s
		}
		return RolloutState{}
	}
}

func TestTrialSurvivesTheEndOfTheServer(t *testing.T) {
	fast(t)
	path := filepath.Join(t.TempDir(), "r.json")
	write := func(f trialFile) {
		f.SchemaVersion, f.State.ID, f.Offer.ID, f.RecordOf, f.Record = trialSchema, "x.1", "x.1", "x.1", json.RawMessage(`"old"`)
		data, err := json.Marshal(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	// It crashed.
	write(trialFile{State: RolloutState{State: OnTrial}, Ends: time.Now().Add(time.Hour)})
	assert.JSONEq(t, `"old"`, string(Interrupted(path)))
	m := &machine{runs: "new"}
	x, state := trialOf(t, path, m, true, true)
	eventually(t, func() bool { s := state(); return s.State == OnUndone && s.Reason == ReasonCrash })
	x.close()
	assert.Equal(t, "old", m.now())
	assert.Nil(t, Interrupted(path))

	// It was shut down: the trial goes on.
	write(trialFile{State: RolloutState{State: OnTrial}, Stopped: true, Ends: time.Now().Add(-time.Hour)})
	assert.Nil(t, Interrupted(path))
	m = &machine{runs: "new"}
	x, state = trialOf(t, path, m, true, true)
	eventually(t, func() bool { return state().State == OnDone })
	x.close()
	assert.Equal(t, "new", m.now())

	// The hub does not come back.
	was := reconnectTime
	t.Cleanup(func() { reconnectTime = was })
	reconnectTime = 100 * time.Millisecond
	write(trialFile{State: RolloutState{State: OnTrial}, Stopped: true})
	x, state = trialOf(t, path, m, true, false)
	eventually(t, func() bool { s := state(); return s.State == OnUndone && s.Reason == ReasonHub })
	x.close()

	// Without a hub nobody waits for it.
	write(trialFile{State: RolloutState{State: OnTrial}, Stopped: true})
	x, state = trialOf(t, path, m, false, false)
	eventually(t, func() bool { return state().State == OnDone })
	x.close()

	write(trialFile{State: RolloutState{State: OnTrial}})
	m.failUndoing = errors.New("the disk is full")
	x, state = trialOf(t, path, m, true, true)
	eventually(t, func() bool { return state().State == OnStuck })
	x.close()
	assert.Equal(t, "the disk is full", state().Text)
}
