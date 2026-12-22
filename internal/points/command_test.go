package points

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

func operable(t *testing.T, c Control) (*Manager, chan registry.PointCommand, func()) {
	t.Helper()
	m := NewManager()
	require.NoError(t, m.Put(Definition{Path: "p", Control: &c}))
	got := make(chan registry.PointCommand, 100)
	stop := m.ListenPoint("p", src, func(c registry.PointCommand) bool { got <- c; return true })
	return m, got, stop
}

func status(m *Manager) CommandStatus {
	p, _ := m.Get("p")
	if p.Command == nil {
		return ""
	}
	return p.Command.Status
}

func TestCommandIsConfirmedByTheReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, got, _ := operable(t, Control{Kind: ControlSwitch})
		require.NoError(t, m.WritePoint("p", false, src))
		sub := m.Subscribe()
		sub.Watch([]string{"p"})

		p, err := m.Operate("p", true, "ada")
		require.NoError(t, err)
		assert.Equal(t, false, p.Value, "the point keeps its actual value")
		assert.Equal(t, CommandPending, p.Command.Status)
		c := <-got
		assert.Equal(t, true, c.Value)
		assert.Equal(t, "ada", c.User)
		require.Len(t, sub.Take(), 1)

		// The device reports its old state once more before it switches.
		require.NoError(t, m.WritePoint("p", false, src))
		assert.Equal(t, CommandPending, status(m))
		require.NoError(t, m.WritePoint("p", "on", src))
		assert.Equal(t, CommandConfirmed, status(m))
		time.Sleep(time.Minute)
		assert.Equal(t, CommandConfirmed, status(m))
		assert.Empty(t, got, "a report never causes a command")
	})
}

func TestCommandWithoutReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := operable(t, Control{Kind: ControlSwitch, Timeout: 2})
		require.NoError(t, m.WritePoint("p", false, src))
		_, err := m.Operate("p", true, "")
		require.NoError(t, err)
		sub := m.Subscribe()
		sub.Watch([]string{"p"})
		time.Sleep(1900 * time.Millisecond)
		assert.Equal(t, CommandPending, status(m))
		time.Sleep(200 * time.Millisecond)
		assert.Equal(t, CommandUnconfirmed, status(m))
		assert.Len(t, sub.Take(), 1, "dashboards hear about it")
		p, _ := m.Get("p")
		assert.Equal(t, false, p.Value)
		require.NoError(t, m.WritePoint("p", true, src))
		assert.Equal(t, CommandConfirmed, status(m), "late, but it did switch")
	})
}

func TestTwoClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, got, _ := operable(t, Control{Kind: ControlSlider, Max: 100, Step: 1})
		// The same command from many at once reaches the device once.
		var ok, pending atomic.Int32
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				switch _, err := m.Operate("p", 40.0, ""); err {
				case nil:
					ok.Add(1)
				case ErrPending:
					pending.Add(1)
				}
			})
		}
		wg.Wait()
		assert.EqualValues(t, 1, ok.Load())
		assert.EqualValues(t, 19, pending.Load())
		assert.Len(t, got, 1)

		// Another value replaces it, with a wait of its own.
		time.Sleep(4 * time.Second)
		_, err := m.Operate("p", 60.0, "")
		require.NoError(t, err)
		require.NoError(t, m.WritePoint("p", 40.0, src))
		assert.Equal(t, CommandPending, status(m), "the report of the first command does not confirm the second")
		time.Sleep(4 * time.Second)
		assert.Equal(t, CommandPending, status(m))
		require.NoError(t, m.WritePoint("p", 60.4, src))
		assert.Equal(t, CommandConfirmed, status(m), "the device rounds")
	})
}

func TestCommandsAreNeverKept(t *testing.T) {
	m, got, stop := operable(t, Control{Kind: ControlSwitch})
	stop()
	_, err := m.Operate("p", true, "")
	assert.ErrorIs(t, err, ErrNoListener)
	m.ListenPoint("p", src, func(c registry.PointCommand) bool { got <- c; return true })
	assert.Empty(t, got)
	assert.Empty(t, status(m))

	// A flow that stops in this moment does not take it either.
	n, _, stopN := operable(t, Control{Kind: ControlSwitch, NoFeedback: true})
	stopN()
	n.ListenPoint("p", src, func(registry.PointCommand) bool { return false })
	_, err = n.Operate("p", true, "")
	assert.ErrorIs(t, err, ErrNoListener)
	p, _ := n.Get("p")
	assert.Nil(t, p.Value)
	assert.Nil(t, p.Command)
}

func TestNoFeedback(t *testing.T) {
	m, _, stop := operable(t, Control{Kind: ControlSelect, Options: []Option{{Value: "1"}, {Value: "2"}}, NoFeedback: true})
	p, err := m.Operate("p", "2", "")
	require.NoError(t, err)
	assert.Equal(t, "2", p.Value)
	assert.Equal(t, KindText, p.Shows)
	assert.Equal(t, CommandSent, p.Command.Status)
	assert.True(t, p.Active, "the listening flow is the source")
	stop()
	p, _ = m.Get("p")
	assert.False(t, p.Active)
	assert.False(t, p.Listening)
}

func TestButton(t *testing.T) {
	m, got, _ := operable(t, Control{Kind: ControlButton})
	require.NoError(t, m.WritePoint("p", "closed", src))
	_, err := m.Operate("p", nil, "")
	require.NoError(t, err)
	assert.Equal(t, true, (<-got).Value)
	_, err = m.Operate("p", nil, "")
	assert.ErrorIs(t, err, ErrPending, "a double tap")
	require.NoError(t, m.WritePoint("p", "closed", src))
	assert.Equal(t, CommandPending, status(m))
	require.NoError(t, m.WritePoint("p", "opening", src))
	assert.Equal(t, CommandConfirmed, status(m))
}

func TestReportFasterThanOperate(t *testing.T) {
	m := NewManager()
	require.NoError(t, m.Put(Definition{Path: "p", Control: &Control{Kind: ControlSwitch}}))
	m.ListenPoint("p", src, func(c registry.PointCommand) bool { return m.WritePoint("p", c.Value, src) == nil })
	p, err := m.Operate("p", true, "")
	require.NoError(t, err)
	assert.Equal(t, CommandConfirmed, p.Command.Status)
}

func TestOperateRefuses(t *testing.T) {
	m, got, _ := operable(t, Control{Kind: ControlSlider, Min: 5, Max: 10, Step: 1})
	for _, v := range []any{nil, "7", true, 4.0, 11.0} {
		_, err := m.Operate("p", v, "")
		assert.ErrorIs(t, err, ErrValue, "%v", v)
	}
	_, err := m.Operate("nope", 7.0, "")
	assert.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, m.Put(Definition{Path: "p"}))
	_, err = m.Operate("p", 7.0, "")
	assert.ErrorIs(t, err, ErrNoControl)
	assert.Empty(t, got)
}

func TestChangedControlEndsTheCommand(t *testing.T) {
	m, _, _ := operable(t, Control{Kind: ControlSwitch})
	_, err := m.Operate("p", true, "")
	require.NoError(t, err)
	require.NoError(t, m.Put(Definition{Path: "p", Name: "Lamp", Control: &Control{Kind: ControlSwitch}}))
	assert.Equal(t, CommandPending, status(m), "a new name does not matter")
	require.NoError(t, m.Put(Definition{Path: "p", Control: &Control{Kind: ControlButton}}))
	assert.Empty(t, status(m))
	require.NoError(t, m.WritePoint("p", 1.0, src))
}

func TestValidateControl(t *testing.T) {
	for name, d := range map[string]Definition{
		"kind":          {Control: &Control{Kind: "knob"}},
		"other kind":    {Kind: KindText, Control: &Control{Kind: ControlSwitch}},
		"range":         {Control: &Control{Kind: ControlSlider, Min: 1, Max: 1, Step: 1}},
		"step":          {Control: &Control{Kind: ControlSlider, Max: 1}},
		"no options":    {Control: &Control{Kind: ControlSelect}},
		"empty option":  {Control: &Control{Kind: ControlSelect, Options: []Option{{Value: " "}}}},
		"double option": {Control: &Control{Kind: ControlSelect, Options: []Option{{Value: "a"}, {Value: "a"}}}},
		"timeout":       {Control: &Control{Kind: ControlButton, Timeout: -1}},
		"guard":         {Control: &Control{Kind: ControlButton, Guard: "pin"}},
	} {
		d.Path = "p"
		assert.ErrorIs(t, d.Validate(), ErrInvalid, name)
	}
	d := Definition{Path: "p", Control: &Control{Kind: ControlSlider, Max: 1, Step: 0.1}}
	require.NoError(t, d.Validate())
	assert.Equal(t, KindNumber, d.Kind)
}

func TestReadsVersion1(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	old := `{"schemaVersion":1,"points":[{"path":"p","kind":"number","limits":{}}]}`
	require.NoError(t, os.WriteFile(data.Points(), []byte(old), 0o600))
	m, err := Open(data)
	require.NoError(t, err)
	require.Len(t, m.List(), 1)
	require.NoError(t, m.Put(Definition{Path: "s", Control: &Control{Kind: ControlSwitch}}))
	raw, err := os.ReadFile(data.Points())
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"schemaVersion": 5`)
	m, err = Open(data)
	require.NoError(t, err)
	p, _ := m.Get("s")
	require.NotNil(t, p.Control)
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(data.Points()), "quarantine", "*"))
	assert.Empty(t, left)
}

func TestCommandsAreLogged(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	h, err := timeline.Open(data)
	require.NoError(t, err)
	defer h.Close()
	m := NewManager()
	m.SetHistory(h)
	require.NoError(t, m.Put(Definition{Path: "p", Control: &Control{Kind: ControlSlider, Max: 100, Step: 1}}))
	take := true
	defer m.ListenPoint("p", src, func(registry.PointCommand) bool { return take })()

	_, err = m.Operate("p", 10.0, "ada")
	require.NoError(t, err)
	_, err = m.Operate("p", 20.0, "bob")
	require.NoError(t, err)
	require.NoError(t, m.WritePoint("p", 20, src))
	take = false
	_, err = m.Operate("p", 30.0, "eve")
	require.ErrorIs(t, err, ErrNoListener)

	log, err := h.Commands("p", 10)
	require.NoError(t, err)
	require.Len(t, log, 2, "what no flow took is not in the log")
	assert.Equal(t, []string{"bob", "ada"}, []string{log[0].User, log[1].User})
	assert.EqualValues(t, CommandConfirmed, log[0].Status)
	assert.EqualValues(t, CommandReplaced, log[1].Status)
}
