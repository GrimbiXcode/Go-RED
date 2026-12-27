package fleetstatus

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// plant is a fleet whose time and servers a test changes.
type plant struct {
	now     time.Time
	servers []fleet.Server
}

func newPlant(t *testing.T) *plant {
	p := &plant{now: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	SetSource(Source{Servers: func() []fleet.Server { return p.servers }, Version: "2.1.0"})
	t.Cleanup(func() { source.Store(nil) })
	return p
}

func (p *plant) server(id, name string) *fleet.Server {
	p.servers = append(p.servers, fleet.Server{ID: id, Name: name, Version: "2.1.0", Joined: p.now, Since: p.now, Online: true, Labels: map[string]string{"plant": "north"}, Status: &fleet.Status{Ready: true}})
	return &p.servers[len(p.servers)-1]
}

func (p *plant) open(t *testing.T, config map[string]any, store registry.ContextStore) (*Node, *string) {
	t.Helper()
	n := &Node{now: func() time.Time { return p.now }}
	require.NoError(t, n.SetConfig(config))
	status := ""
	require.NoError(t, n.Open(nodetest.Runtime(nil, registry.RuntimeOptions{NodeContext: store, Status: func(s registry.Status) { status = s.Text }})))
	return n, &status
}

// look is what the node sends now, on its first two outputs.
func look(n *Node) (problems, solved []string) {
	send, _ := n.look()
	for _, m := range send {
		text := m.msg["topic"].(string) + " | " + m.msg["payload"].(string)
		if m.port == outProblem {
			problems = append(problems, text)
		} else {
			solved = append(solved, text)
		}
	}
	return problems, solved
}

func TestOffline(t *testing.T) {
	p := newPlant(t)
	store := registry.NewMemoryContext()
	p.servers = make([]fleet.Server, 0, 4) // the pointers stay good
	a, b := p.server("a", "Line 1"), p.server("b", "Line 2")
	n, _ := p.open(t, nil, store)
	problems, solved := look(n)
	assert.Empty(t, problems)
	assert.Empty(t, solved)

	p.now = p.now.Add(time.Hour)
	a.Online, a.Since = false, p.now
	b.Online, b.Since, b.Stopped = false, p.now, true
	p.now = p.now.Add(119 * time.Second)
	problems, _ = look(n)
	assert.Empty(t, problems)
	p.now = p.now.Add(time.Second)
	problems, _ = look(n)
	assert.Equal(t, []string{"Line 1 offline | Line 1: offline for 2 min", "Line 2 offline | Line 2: shut down 2 min ago"}, problems)
	problems, _ = look(n)
	assert.Empty(t, problems, "once is enough")

	// This server starts again: what was told is told, and nothing is solved
	// before the others are back.
	n, _ = p.open(t, nil, store)
	problems, solved = look(n)
	assert.Empty(t, problems)
	assert.Empty(t, solved)
	p.now = p.now.Add(time.Minute)
	a.Online, a.Since, a.Status = true, p.now, nil
	problems, solved = look(n)
	assert.Empty(t, problems)
	assert.Equal(t, []string{"Line 1 offline | Line 1: online again after 3 min"}, solved)
	p.servers = p.servers[:1]
	_, solved = look(n)
	assert.Equal(t, []string{"Line 2 offline | Line 2: not watched any more"}, solved)
}

func TestTheOthersGetTimeAfterAStart(t *testing.T) {
	p := newPlant(t)
	a := p.server("a", "Line 1")
	a.Online = false
	p.now = p.now.Add(time.Hour)
	n, _ := p.open(t, nil, nil)
	problems, _ := look(n)
	assert.Empty(t, problems)
	p.now = p.now.Add(2 * time.Minute)
	problems, _ = look(n)
	assert.Equal(t, []string{"Line 1 offline | Line 1: offline for 1 h 2 min"}, problems)
}

func TestShutDownsCanBeLeftOut(t *testing.T) {
	p := newPlant(t)
	a := p.server("a", "Line 1")
	a.Online, a.Stopped = false, true
	n, status := p.open(t, map[string]any{"shutDown": false, "offline": 0}, nil)
	problems, _ := look(n)
	assert.Empty(t, problems)
	assert.Equal(t, "1 of 1 servers away", *status)
}

func TestFaultsAndVersions(t *testing.T) {
	p := newPlant(t)
	a := p.server("a", "Line 1")
	a.Version = "2.0.5"
	a.Status.Flows = []fleet.Flow{{ID: "f", Name: "Press", Status: "error"}, {ID: "g", Name: "Oven", Status: "running"}}
	a.Status.Faults = []fleet.Fault{{Flow: "g", Node: "PLC", Topic: "oven", Text: "81 °C is too hot", Since: p.now}}
	n, status := p.open(t, nil, nil)
	problems, _ := look(n)
	assert.Equal(t, []string{
		"Line 1 PLC oven | Line 1: PLC oven: 81 °C is too hot",
		"Line 1 Press | Line 1: the flow Press could not start",
		"Line 1 version | Line 1: has version 2.0.5, not 2.1.0",
	}, problems)
	assert.Equal(t, "1 of 1 servers with problems", *status)
	a.Status.Faults[0].Text = "82 °C is too hot"
	problems, _ = look(n)
	assert.Empty(t, problems, "the same fault")

	// While it is away nothing is solved.
	saved := a.Status
	a.Online, a.Status = false, nil
	problems, solved := look(n)
	assert.Empty(t, append(problems, solved...))
	a.Online, a.Status, a.Version = true, saved, "2.1.0"
	a.Status.Faults, a.Status.Flows[0].Status = nil, "running"
	_, solved = look(n)
	assert.Equal(t, []string{
		"Line 1 PLC oven | Solved: Line 1: PLC oven: 81 °C is too hot",
		"Line 1 Press | Solved: Line 1: the flow Press could not start",
		"Line 1 version | Line 1: has version 2.1.0 now",
	}, solved)
	assert.Equal(t, "1 servers ok", *status)

	a.Version, a.Twice = "2.0", true
	n, _ = p.open(t, map[string]any{"faults": false, "version": "2.0.0"}, nil)
	problems, _ = look(n)
	assert.Empty(t, problems)
}

func TestOnlySomeServersAndNamesThatAreNotUnique(t *testing.T) {
	p := newPlant(t)
	p.servers = make([]fleet.Server, 0, 4)
	a, b, c := p.server("aaaaaaaa-1", "Line"), p.server("bbbbbbbb-2", "Line"), p.server("c", "Other")
	c.Labels = map[string]string{"plant": "south"}
	for _, x := range []*fleet.Server{a, b, c} {
		x.Online = false
	}
	n, _ := p.open(t, map[string]any{"offline": 0, "servers": "PLANT=north  line"}, nil)
	problems, _ := look(n)
	assert.Equal(t, []string{"Line (aaaaaaaa) offline | Line (aaaaaaaa): offline for 0 s", "Line (bbbbbbbb) offline | Line (bbbbbbbb): offline for 0 s"}, problems)
}

func TestOverview(t *testing.T) {
	p := newPlant(t)
	p.servers = make([]fleet.Server, 0, 4)
	a, b := p.server("a", "Line 1"), p.server("b", "")
	a.Status.Flows, a.Status.Queued = []fleet.Flow{{ID: "f", Status: "running"}, {ID: "g", Status: "draft"}}, 3
	b.Online = false
	n, _ := p.open(t, nil, nil)
	rec, err := nodetest.Run(t.Context(), n, registry.Msg{"topic": "x"})
	require.NoError(t, err)
	msg := rec.Port(outOverview)[0]
	assert.Equal(t, map[string]any{"servers": 2, "online": 1, "offline": 1}, msg["fleet"])
	assert.Equal(t, "x", msg["topic"])
	list := msg["payload"].([]any)
	assert.Equal(t, map[string]any{"id": "a", "name": "Line 1", "labels": map[string]any{"plant": "north"}, "version": "2.1.0", "online": true, "stopped": false, "since": "2026-12-01T08:00:00.000Z",
		"ready": true, "flows": 2, "running": 1, "faults": 0, "queued": 3, "failed": 0}, list[0])
	assert.Equal(t, "b", list[1].(map[string]any)["name"])
}

func TestWithoutAFleet(t *testing.T) {
	source.Store(nil)
	p := &plant{now: time.Now()}
	n, status := p.open(t, nil, nil)
	rec, err := nodetest.Run(t.Context(), n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{}, rec.Port(outOverview)[0]["payload"])
	assert.Equal(t, "no fleet", *status)
}

func TestStartLooksAgainAndStops(t *testing.T) {
	was := lookEvery
	lookEvery = 5 * time.Millisecond
	t.Cleanup(func() { lookEvery = was })
	p := newPlant(t)
	p.server("a", "Line 1").Online = false
	n, _ := p.open(t, map[string]any{"offline": 0}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	rec, done := &nodetest.Recorder{}, make(chan error, 1)
	go func() { done <- n.Start(ctx, rec) }()
	require.Eventually(t, func() bool { return len(rec.Port(outProblem)) == 1 }, 5*time.Second, time.Millisecond)
	info := rec.Port(outProblem)[0]["fleet"].(map[string]any)
	assert.Equal(t, []any{"problem", true, "offline", "a"}, []any{info["event"], info["problem"], info["reason"], info["id"]})
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the node does not stop")
	}
}

func TestSettings(t *testing.T) {
	for _, config := range []map[string]any{{"offline": -1}, {"offline": 1e9}, {"version": "new"}} {
		assert.Error(t, (&Node{}).SetConfig(config), "%v", config)
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"2.0.9", "2.1.0", true}, {"2.9", "2.10", true}, {"v2.1", "2.1.0", false}, {"3.0.0", "2.1.0", false},
		{"2.1.0-rc1", "2.1.0", true}, {"2.1.0", "2.1.0-rc1", false}, {"2.1.0-5-gab12cd", "2.1.0", false},
		{"2.1.0+x", "2.1.0", false}, {"dev", "2.1.0", false}, {"1234567", "2000000.0", false}, {"2.0.0", "dev", false}, {"", "2.1.0", false},
	} {
		assert.Equal(t, c.want, older(c.a, c.b), "%s before %s", c.a, c.b)
	}
}
