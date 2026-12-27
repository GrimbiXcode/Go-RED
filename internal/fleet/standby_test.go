package fleet

import (
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

// line is a network connection that can stop without ending.
type line struct {
	net.Listener
	to     string
	frozen atomic.Bool
}

func newLine(t *testing.T, to string) *line {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	l := &line{Listener: ln, to: to}
	go func() {
		for {
			a, err := ln.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", to)
			if err != nil {
				_ = a.Close()
				continue
			}
			go l.pass(a, b)
			go l.pass(b, a)
		}
	}()
	return l
}

func (l *line) pass(from, to net.Conn) {
	born := l.frozen.Load()
	stuck := born // a connection that was once cut off never works again
	buf := make([]byte, 32<<10)
	for {
		n, err := from.Read(buf)
		if stuck = stuck || l.frozen.Load(); !stuck && n > 0 {
			_, _ = to.Write(buf[:n])
		}
		if err != nil {
			if !stuck {
				_ = to.Close()
			}
			_, _ = io.Copy(io.Discard, from)
			_ = from.Close()
			return
		}
	}
}

// flows is the Switch of a server. All of a test share together, which
// counts how many of them run.
type flows struct {
	runs     atomic.Bool
	fenced   atomic.Bool
	slow     atomic.Int64 // how long stopping takes
	together *together
	name     string
}

type together struct {
	mu    sync.Mutex
	runs  map[string]bool
	twice bool
	mayBe bool // two may run now
}

func (w *together) set(name string, runs bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if delete(w.runs, name); runs {
		w.runs[name] = true
	}
	w.twice = w.twice || len(w.runs) > 1 && !w.mayBe
}

func (w *together) who() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var names []string
	for name := range w.runs {
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

func (f *flows) SetActive(active bool, still func() bool) {
	if !active {
		time.Sleep(time.Duration(f.slow.Load()))
	} else if !still() {
		return
	}
	f.runs.Store(active)
	f.together.set(f.name, active)
}
func (f *flows) Fence() { f.fenced.Store(true) }

type standbyServer struct {
	id, dir string
	flows   *flows
	agent   *Agent
	line    *line
	secrets *memory
}

type standbyPlant struct {
	*Standbys
	hub      *Hub
	server   *httptest.Server
	dir      string
	servers  []*standbyServer
	together *together
	mu       sync.Mutex
	events   []string
}

func (p *standbyPlant) event(e StandbyEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, short(e.Was)+">"+short(e.Active))
}

func short(id string) string { return id[max(0, len(id)-1):] }

// newStandbyPlant has n servers. A lease of MinLease lasts ten times unit.
func newStandbyPlant(t *testing.T, n int, unit time.Duration) *standbyPlant {
	tick, u, g, idle, sw, wait := dutyTick, leaseUnit, grace, askIdle, switchTime, releaseWait
	dutyTick, leaseUnit, grace, askIdle, switchTime, releaseWait = 2*time.Millisecond, unit, 200*time.Millisecond, 50*time.Millisecond, time.Second, 200*time.Millisecond
	was := instance.Current()
	t.Cleanup(func() {
		dutyTick, leaseUnit, grace, askIdle, switchTime, releaseWait = tick, u, g, idle, sw, wait
		instance.Set(was)
	})
	p := &standbyPlant{dir: t.TempDir(), together: &together{runs: map[string]bool{}, mayBe: true}}
	p.openHub(t)
	for i := range n {
		s := &standbyServer{id: "cccccccc-0000-4000-8000-00000000000" + string(rune('0'+i)), dir: t.TempDir(), secrets: &memory{}}
		s.flows = &flows{together: p.together, name: string(rune('0' + i))}
		s.line = newLine(t, p.server.Listener.Addr().String())
		p.servers = append(p.servers, s)
		p.start(t, i)
		instance.Set(instance.Identity{ID: s.id, Name: "Server " + string(rune('0'+i))})
		require.NoError(t, s.agent.Join(t.Context(), "http://"+s.line.Addr().String(), invite(t, p.hub), ""))
		require.NoError(t, s.agent.Allow(Access{Standby: true}, false))
		eventually(t, func() bool { return p.hub.ready(s.id) })
	}
	return p
}

func (p *standbyPlant) openHub(t *testing.T) {
	p.hub = newHub(t, filepath.Join(p.dir, "fleet.json"))
	var err error
	p.Standbys, err = OpenStandbys(filepath.Join(p.dir, "standby.json"), p.hub, p.event)
	require.NoError(t, err)
	p.server = serveHub(t, p.hub)
}

// start starts a server as main does.
func (p *standbyPlant) start(t *testing.T, i int) {
	s := p.servers[i]
	path := filepath.Join(s.dir, "duty.json")
	s.flows.fenced.Store(false)
	s.flows.runs.Store(!Held(path))
	p.together.set(s.flows.name, !Held(path))
	var err error
	s.agent, err = OpenAgent(AgentOptions{Path: filepath.Join(s.dir, "hub.json"), DutyPath: path, Secrets: s.secrets, Status: status, Switch: s.flows})
	require.NoError(t, err)
	t.Cleanup(s.agent.Close)
}

// crash ends a server without a goodbye.
func (p *standbyPlant) crash(i int) {
	s := p.servers[i]
	d := s.agent.duty
	close(d.quit)
	d.done.Wait()
	d.closed = true
	p.together.set(s.flows.name, false)
	s.agent.Close()
}

func (p *standbyPlant) create(t *testing.T, active int) StandbyGroup {
	var ids []string
	for _, s := range p.servers {
		ids = append(ids, s.id)
	}
	g, err := p.Create(" Pumpen ", "anna", ids, ids[active], MinLease)
	require.NoError(t, err)
	p.active(t, active)
	eventually(t, func() bool { return p.servers[active].agent.Duty().Held })
	p.together.mu.Lock()
	p.together.mayBe = false
	p.together.mu.Unlock()
	return g
}

func (p *standbyPlant) active(t *testing.T, i int) {
	t.Helper()
	assert.Eventually(t, func() bool { return p.together.who() == p.servers[i].flows.name }, 10*time.Second, time.Millisecond)
	require.Equal(t, p.servers[i].flows.name, p.together.who())
	eventually(t, func() bool { return p.servers[i].agent.Duty().Active })
}

func (p *standbyPlant) once(t *testing.T) {
	t.Helper()
	p.together.mu.Lock()
	defer p.together.mu.Unlock()
	assert.False(t, p.together.twice, "never two at the same time")
}

func TestStandbyOneRuns(t *testing.T) {
	p := newStandbyPlant(t, 3, 30*time.Millisecond)
	assert.Equal(t, 3, len(strings.Fields(p.together.who())))
	g := p.create(t, 1)
	assert.Equal(t, "Pumpen", g.Name)
	assert.Equal(t, 25, g.TakeoverSeconds())
	time.Sleep(600 * time.Millisecond) // longer than a lease
	p.active(t, 1)
	p.once(t)

	d := p.servers[0].agent.Duty()
	assert.Equal(t, []any{true, false, "Pumpen", DutyReserve}, []any{d.Held, d.Active, d.Group, d.Reason})
	assert.NotEmpty(t, d.Holder)
	assert.True(t, p.servers[0].flows.fenced.Load(), "they stop at once")
	d = p.servers[1].agent.Duty()
	assert.Equal(t, []any{true, true, "Pumpen", ""}, []any{d.Held, d.Active, d.Group, d.Reason})
	is := p.List()[0]
	assert.Equal(t, []any{p.servers[1].id, false, "", ""}, []any{is.Holder, is.Lost, is.Alone, is.Wanted})

	_, err := p.Remove(p.servers[1].id)
	assert.ErrorIs(t, err, ErrMember)
}

func (p *standbyPlant) Remove(id string) (Server, error) { return p.hub.Remove(id) }

func TestStandbyTakesOverAfterACrash(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	p.create(t, 0)
	crashed := time.Now()
	p.crash(0)
	p.active(t, 1)
	assert.Greater(t, time.Since(crashed), 400*time.Millisecond, "the lease has to run out")
	p.start(t, 0)
	time.Sleep(700 * time.Millisecond)
	p.active(t, 1)
	assert.Equal(t, DutyReserve, p.servers[0].agent.Duty().Reason, "it does not take it back")
	p.once(t)
	assert.Equal(t, []string{">0", "0>1"}, p.events)
}

func TestStandbyAServerThatStopsHandsOver(t *testing.T) {
	p := newStandbyPlant(t, 2, time.Second) // so that it does not run out
	p.create(t, 0)
	p.servers[0].agent.Close()
	p.active(t, 1)
	p.once(t)
	assert.Equal(t, []string{">0", "0>", ">1"}, p.events)
}

func TestStandbyACutLine(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	p.create(t, 0)
	p.servers[0].flows.slow.Store(int64(50 * time.Millisecond))
	p.servers[0].line.frozen.Store(true)
	eventually(t, func() bool { return !p.servers[0].agent.Duty().Active })
	assert.Equal(t, DutyHub, p.servers[0].agent.Duty().Reason)
	p.active(t, 1)
	p.once(t)

	p.servers[0].line.frozen.Store(false)
	eventually(t, func() bool { return p.servers[0].agent.Duty().Reason == DutyReserve })
	p.active(t, 1)
	p.once(t)
}

func TestStandbyWithoutTheHub(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	p.create(t, 0)
	for _, s := range p.servers {
		s.line.frozen.Store(true)
	}
	eventually(t, func() bool { return p.together.who() == "" })
	assert.True(t, p.List()[0].Lost || p.List()[0].Holder == p.servers[0].id)
	p.servers[0].line.frozen.Store(false)
	p.active(t, 0) // the one that was active goes on
	p.servers[1].line.frozen.Store(false)
	time.Sleep(400 * time.Millisecond)
	p.active(t, 0)
	p.once(t)
}

func TestStandbyAShortBreakChangesNothing(t *testing.T) {
	p := newStandbyPlant(t, 2, 200*time.Millisecond)
	p.create(t, 0)
	p.servers[0].flows.fenced.Store(false)
	p.servers[0].line.frozen.Store(true)
	time.Sleep(100 * time.Millisecond)
	p.servers[0].line.frozen.Store(false) // the old connection stays dead
	time.Sleep(3 * time.Second)
	p.active(t, 0)
	assert.False(t, p.servers[0].flows.fenced.Load())
	p.once(t)
}

func TestStandbyTheHubStartsAgain(t *testing.T) {
	p := newStandbyPlant(t, 2, 300*time.Millisecond)
	p.create(t, 0)
	p.servers[0].flows.fenced.Store(false)
	address := p.server.Listener.Addr().String()
	p.hub.Close()
	p.server.CloseClientConnections()
	p.server.Close()
	p.hub = newHub(t, filepath.Join(p.dir, "fleet.json"))
	var err error
	p.Standbys, err = OpenStandbys(filepath.Join(p.dir, "standby.json"), p.hub, p.event)
	require.NoError(t, err)
	next := httptest.NewUnstartedServer(p.server.Config.Handler)
	ln, err := net.Listen("tcp", address)
	require.NoError(t, err)
	_ = next.Listener.Close()
	next.Listener = ln
	handler := serveHub(t, p.hub)
	next.Config.Handler = handler.Config.Handler
	next.Start()
	t.Cleanup(func() { p.hub.Close(); next.Close() })
	eventually(t, func() bool { return p.hub.ready(p.servers[0].id) && p.hub.ready(p.servers[1].id) })
	time.Sleep(3500 * time.Millisecond)
	p.active(t, 0)
	assert.False(t, p.servers[0].flows.fenced.Load(), "the flows ran on")
	p.once(t)
}

func TestStandbySwitchOver(t *testing.T) {
	p := newStandbyPlant(t, 2, time.Second)
	g := p.create(t, 0)
	p.servers[0].flows.slow.Store(int64(100 * time.Millisecond))
	is, err := p.SwitchTo(g.ID, p.servers[1].id)
	require.NoError(t, err)
	assert.Equal(t, p.servers[1].id, is.Wanted)
	p.active(t, 1)
	p.once(t)
	assert.Empty(t, p.List()[0].Wanted)

	p.crash(0)
	eventually(t, func() bool { _, err := p.SwitchTo(g.ID, p.servers[0].id); return err != nil })
	_, err = p.SwitchTo(g.ID, p.servers[0].id)
	assert.ErrorIs(t, err, ErrNotReady)
	_, err = p.SwitchTo("x", p.servers[1].id)
	assert.ErrorIs(t, err, ErrNoGroup)
}

func TestStandbyDeletedGroup(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	g := p.create(t, 0)
	_, err := p.Delete(g.ID)
	require.NoError(t, err)
	eventually(t, func() bool { return !p.servers[0].agent.Duty().Held && p.servers[1].agent.Duty().Reason == DutyOrphan })
	time.Sleep(500 * time.Millisecond)
	p.active(t, 0)
	assert.NoFileExists(t, filepath.Join(p.servers[0].dir, "duty.json"))

	p.crash(1)
	p.start(t, 1)
	time.Sleep(100 * time.Millisecond)
	p.active(t, 0)
	p.once(t)

	// A new group takes it in again.
	eventually(t, func() bool { return p.hub.ready(p.servers[1].id) })
	p.create(t, 1)
	p.once(t)
}

func TestStandbyOnItsOwn(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	g := p.create(t, 0)
	a := p.servers[0].agent
	assert.ErrorIs(t, a.Allow(Access{Log: true}, false), ErrHeld)
	_, err := a.Leave(false)
	assert.ErrorIs(t, err, ErrHeld)
	require.NoError(t, a.Allow(Access{Log: true, Standby: true}, false))
	require.NoError(t, a.Allow(Access{}, true))
	eventually(t, func() bool { return p.List()[0].Alone == p.servers[0].id })
	time.Sleep(700 * time.Millisecond)
	p.active(t, 0) // the other one does not take over
	p.once(t)
	assert.Equal(t, Duty{Active: true, Since: a.Duty().Since}, a.Duty())

	p.together.mu.Lock()
	p.together.mayBe = true
	p.together.mu.Unlock()
	_, err = p.SwitchTo(g.ID, p.servers[1].id)
	require.NoError(t, err)
	eventually(t, func() bool { return p.servers[1].agent.Duty().Active })
	told, err := p.servers[1].agent.Leave(true)
	require.NoError(t, err)
	assert.True(t, told)
	assert.Equal(t, p.servers[1].id, p.List()[0].Alone)
}

func TestStandbyCreate(t *testing.T) {
	p := newStandbyPlant(t, 2, 30*time.Millisecond)
	a, b := p.servers[0].id, p.servers[1].id
	for want, try := range map[error]func() (StandbyGroup, error){
		ErrGroupName:  func() (StandbyGroup, error) { return p.Create(" ", "", []string{a, b}, a, 30) },
		ErrGroupSize:  func() (StandbyGroup, error) { return p.Create("x", "", []string{a, a}, a, 30) },
		ErrGroupTime:  func() (StandbyGroup, error) { return p.Create("x", "", []string{a, b}, a, 9) },
		ErrNotAllowed: func() (StandbyGroup, error) { return p.Create("x", "", []string{a, "someone"}, a, 30) },
	} {
		_, err := try()
		assert.ErrorIs(t, err, want)
	}
	p.create(t, 0)
	_, err := p.Create("y", "", []string{a, b}, a, 30)
	assert.ErrorIs(t, err, ErrInGroup)
}

// slowFlows needs a while to start and is of no use after a Fence until it
// was stopped, like the engine.
type slowFlows struct {
	mu       sync.Mutex
	started  chan struct{}
	proceed  chan struct{}
	runs, ok bool
}

func (f *slowFlows) SetActive(active bool, _ func() bool) {
	f.mu.Lock()
	f.runs = active
	if !active {
		f.ok = true
	}
	f.mu.Unlock()
	if active {
		f.started <- struct{}{}
		<-f.proceed
	}
}

func (f *slowFlows) Fence() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ok = false
}

func TestStandbyLostAndBackDuringTheStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "duty.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion":1,"group":"g","name":"x","seconds":30}`), 0o600))
	f := &slowFlows{ok: true, started: make(chan struct{}), proceed: make(chan struct{})}
	d := openDuty(path, f, func() bool { return true }, nil)
	give := func(active bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.until = time.Now().Add(time.Hour)
		d.wantLocked(active, DutyReserve)
		if active {
			d.until = time.Now().Add(time.Hour)
		}
	}
	give(true)
	<-f.started
	give(false)
	give(true)
	assert.False(t, d.state().Active, "what started is of no use")
	f.proceed <- struct{}{}
	<-f.started // once more
	f.proceed <- struct{}{}
	eventually(t, func() bool { return d.state().Active })
	f.mu.Lock()
	assert.True(t, f.runs && f.ok)
	f.mu.Unlock()
	give(false)
	d.close()
}

func TestHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "duty.json")
	assert.False(t, Held(path))
	require.NoError(t, os.WriteFile(path, []byte("{damaged"), 0o600))
	assert.True(t, Held(path), "better none than two")
}

func TestExpiredOnEitherClock(t *testing.T) {
	now := time.Now()
	assert.False(t, expired(now.Add(time.Second), now))
	assert.True(t, expired(now, now))
	slept := now.Round(0).Add(time.Hour) // only the wall clock went on
	assert.True(t, expired(now.Add(time.Minute), slept))
}

func TestLeadsLooksAtTheClock(t *testing.T) {
	d := &duty{is: true, want: true}
	assert.True(t, d.leads(), "without a group")
	d.held = true
	assert.False(t, d.leads(), "it ran out and nobody noticed yet")
	d.until = time.Now().Add(time.Hour)
	assert.True(t, d.leads())
	d.fenced = true
	assert.False(t, d.leads())
}
