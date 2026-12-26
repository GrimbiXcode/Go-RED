package deploys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// probe is a node that says with which config it runs. "fail" as its text
// keeps it from starting.
type probe struct{ config map[string]any }

func (p *probe) SetConfig(c map[string]any) error {
	if c["text"] == "fail" {
		return errors.New("does not start")
	}
	p.config = c
	return nil
}

func (p *probe) Receive(context.Context, registry.Msg, registry.Output) error { return nil }

func (p *probe) Start(ctx context.Context, _ registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	text, _ := p.config["text"].(string)
	password, _ := p.config["password"].(string)
	rt.Status(registry.Status{Fill: "green", Text: text + "/" + password})
	<-ctx.Done()
	return nil
}

func newRegistry(t *testing.T) *registry.NodeRegistry {
	t.Helper()
	reg := registry.NewNodeRegistry()
	schema := registry.Schema{Properties: map[string]registry.Property{
		"text": {Type: "string"}, "conn": {Type: "string"}, "password": {Type: "string", Widget: registry.WidgetCredential},
	}}
	for typ, category := range map[string]string{"probe": "function", "conn": engine.ConfigCategory} {
		require.NoError(t, reg.RegisterFactory(typ, func() registry.Node { return &probe{} },
			registry.NodeMetadata{ID: typ, Type: typ, Name: typ, Category: category, ConfigSchema: schema,
				Inputs: []registry.Port{{Name: "input"}}, Outputs: []registry.Port{{Name: "output"}}}))
	}
	return reg
}

// server is an engine on a data directory, as main.go sets it up.
type server struct {
	*engine.FlowEngine
	t     *testing.T
	store *Store
	creds *state.CredentialStore
	stop  func()
}

func start(t *testing.T, dir string) *server {
	t.Helper()
	reg := newRegistry(t)
	data, err := state.OpenDataDir(dir)
	require.NoError(t, err)
	flows, err := state.NewFlowStoreWithOptions(dir, state.Options{})
	require.NoError(t, err)
	subflows, err := state.NewSubflowStore(dir, state.Options{})
	require.NoError(t, err)
	creds, _, err := state.OpenCredentialStore(data, state.CredentialOptions{})
	require.NoError(t, err)
	store, err := Open(data, Options{Credentials: creds, SecretFields: reg.SecretFields, Learn: reg.LearnSecrets})
	require.NoError(t, err)

	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 10, DefaultTimeout: time.Second}, reg)
	e.SetFlowStore(state.NewCredentialFlowStore(flows, creds, reg.SecretFields))
	e.SetSubflowStore(state.NewCredentialSubflowStore(subflows, creds, reg.SecretFields))
	e.SetDeployLog(store)
	require.NoError(t, e.Start())
	require.NoError(t, e.LoadAllSubflows())
	require.NoError(t, e.LoadAllFlows())
	var stopped atomic.Bool
	s := &server{FlowEngine: e, t: t, store: store, creds: creds}
	s.stop = func() {
		if !stopped.Swap(true) {
			_ = e.Stop()
			_ = store.Close()
		}
	}
	t.Cleanup(s.stop)
	return s
}

func node(id, typ, text, password string) *engine.Node {
	n := &engine.Node{ID: id, Type: typ, Config: map[string]any{"text": text}}
	if password != "" {
		n.Config["password"] = password
	}
	return n
}

// create adds flow id with one node "n".
func (s *server) create(id, text, password string) {
	s.t.Helper()
	f := engine.NewFlow(id, "Flow "+id)
	f.Nodes["n"] = node("n", "probe", text, password)
	require.NoError(s.t, s.AddFlow(f))
}

func (s *server) edit(id string, change func(f *engine.Flow)) {
	s.t.Helper()
	time.Sleep(time.Millisecond) // edits are told from deploys by their times
	_, err := s.UpdateFlow(id, func(f *engine.Flow) error { change(f); return nil })
	require.NoError(s.t, err)
}

func (s *server) setText(id, text string) {
	s.t.Helper()
	s.edit(id, func(f *engine.Flow) { f.Nodes["n"].Config["text"] = text })
}

func (s *server) deploy(id string, by string) {
	s.t.Helper()
	require.NoError(s.t, s.DeployFlowMode(id, engine.DeployFull, engine.DeployedBy(by)))
}

// runs checks the "<text>/<password>" a node runs with.
func (s *server) runs(flow, node, want string) {
	s.t.Helper()
	require.EventuallyWithT(s.t, func(c *assert.CollectT) {
		assert.Equal(c, want, s.GetNodeStatuses(flow)[node].Text)
	}, 3*time.Second, 5*time.Millisecond)
}

func (s *server) draft(id string) *engine.Flow {
	s.t.Helper()
	f, err := s.GetFlow(id)
	require.NoError(s.t, err)
	return f
}

func (s *server) list(id string) ([]engine.DeployEntry, int64) {
	s.t.Helper()
	entries, running, err := s.store.List(id)
	require.NoError(s.t, err)
	return entries, running
}

func (s *server) rollBack(id string, entry int64, restore ...string) error {
	s.t.Helper()
	e, st, err := s.store.Get(id, entry)
	require.NoError(s.t, err)
	return s.RollBack(id, *st, engine.RollbackOptions{Mode: engine.DeployFull, By: "ria", From: entry, Restore: restore, DraftOnly: e.Kind == engine.KindDraft})
}

func modified(f *engine.Flow) bool { return f.UpdatedAt.After(f.DeployedAt) }

func TestEveryNewStateIsKept(t *testing.T) {
	s := start(t, t.TempDir())
	s.create("f", "one", "")
	s.deploy("f", "anna")
	s.deploy("f", "ben") // the same again
	s.setText("f", "two")
	s.deploy("f", "ben")

	entries, running := s.list("f")
	require.Len(t, entries, 2)
	assert.Equal(t, []string{"ben", "anna"}, []string{entries[0].By, entries[1].By})
	assert.Equal(t, engine.KindDeploy, entries[0].Kind)
	assert.Equal(t, entries[0].ID, running)
	_, st, err := s.store.Get("f", entries[1].ID)
	require.NoError(t, err)
	assert.Equal(t, "one", st.Flow.Nodes["n"].Config["text"])
	_, _, err = s.store.Get("other", entries[1].ID)
	assert.ErrorIs(t, err, ErrNotFound, "of another flow")

	require.NoError(t, s.DeleteFlow("f"))
	entries, _ = s.list("f")
	assert.Empty(t, entries)
}

func TestOldStatesGo(t *testing.T) {
	s := start(t, t.TempDir())
	s.create("f", "x", "")
	for i := range Keep + 5 {
		s.setText("f", strings.Repeat("x", i+1))
		s.deploy("f", "")
	}
	entries, running := s.list("f")
	assert.Len(t, entries, Keep)
	assert.Equal(t, entries[0].ID, running)
}

func TestRestartRunsWhatRanBefore(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	s.create("f", "deployed", "old secret")
	s.create("clean", "same", "")
	s.create("off", "never", "")
	s.deploy("f", "anna")
	s.deploy("clean", "")
	deployedAt := s.draft("f").DeployedAt
	s.edit("f", func(f *engine.Flow) {
		f.Nodes["n"].Config["text"], f.Nodes["n"].Config["password"] = "half done", "new secret"
		f.Nodes["more"] = node("more", "probe", "x", "")
	})
	s.runs("f", "n", "deployed/old secret")
	s.stop()

	for range 2 { // and the second time, too
		s = start(t, dir)
		s.runs("f", "n", "deployed/old secret")
		s.runs("clean", "n", "same/")
		assert.False(t, s.IsDeployed("off"))
		f := s.draft("f")
		assert.Equal(t, "half done", f.Nodes["n"].Config["text"], "the edits are still there")
		assert.True(t, modified(f))
		assert.True(t, deployedAt.Equal(f.DeployedAt), "it runs since its deploy")
		assert.False(t, modified(s.draft("clean")))
		d, err := s.GetDeployed("f")
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"n": {"password"}}, d.ChangedSecrets)
		s.stop()
	}

	s = start(t, dir)
	s.deploy("f", "anna")
	s.runs("f", "n", "half done/new secret")
	s.stop()
	s = start(t, dir)
	s.runs("f", "n", "half done/new secret")
}

func TestRestartWithSubflowsAndSharedNodes(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	sf := engine.NewSubflow("sub", "Sub")
	sf.Nodes["in"] = node("in", "probe", "inside", "sub secret")
	_, err := s.CreateSubflow(sf)
	require.NoError(t, err)
	s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"] = node("c", "conn", "shared", "shared secret") })
	s.create("f", "x", "")
	s.edit("f", func(f *engine.Flow) {
		f.Nodes["n"].Config["conn"] = "c"
		f.Nodes["s"] = &engine.Node{ID: "s", Type: engine.SubflowTypePrefix + "sub"}
	})
	s.deploy("f", "")
	time.Sleep(time.Millisecond)
	_, err = s.UpdateSubflow("sub", func(sf *engine.Subflow) error { sf.Nodes["in"].Config["text"] = "edited"; return nil })
	require.NoError(t, err)
	s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"].Config["text"] = "edited" })
	s.stop()

	s = start(t, dir)
	s.runs("f", "s/in", "inside/sub secret")
	s.runs(engine.SharedFlowID, "c", "shared/shared secret")
	assert.Equal(t, "edited", s.draft(engine.SharedFlowID).Nodes["c"].Config["text"])
	d, err := s.GetDeployed("f")
	require.NoError(t, err)
	assert.Len(t, d.ChangedSubflows, 1)
	s.deploy("f", "")
	s.runs("f", "s/in", "edited/sub secret")
	s.runs(engine.SharedFlowID, "c", "edited/shared secret")
	d, err = s.GetDeployed("f")
	require.NoError(t, err)
	assert.Empty(t, d.ChangedSubflows)
}

func TestRestartWithoutKeptState(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	s.create("f", "one", "")
	s.create("g", "one", "")
	s.deploy("f", "anna")
	s.deploy("g", "anna")
	s.setText("g", "two")
	s.stop()
	require.NoError(t, os.Remove(filepath.Join(dir, "deploys.db")))

	s = start(t, dir) // as after an update: the first start knows nothing
	s.runs("f", "n", "one/")
	s.runs("g", "n", "two/")
	entries, _ := s.list("f")
	require.Len(t, entries, 1)
	assert.Equal(t, engine.KindStart, entries[0].Kind)
	s.setText("f", "two")
	s.deploy("f", "")
	require.NoError(t, s.rollBack("f", entries[0].ID), "one can go back to before the first deploy")
	s.runs("f", "n", "one/")
	s.stop()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "deploys.db"), []byte(strings.Repeat("no database ", 100)), 0o600))
	s = start(t, dir)
	s.runs("f", "n", "one/")
	moved, _ := filepath.Glob(filepath.Join(dir, "quarantine", "deploys.*"))
	assert.NotEmpty(t, moved)
}

func TestRestartAfterAFailedDeployTriesTheDraft(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	s.create("f", "one", "")
	s.deploy("f", "")
	s.setText("f", "fail")
	require.Error(t, s.DeployFlow("f"))
	s.setText("f", "two")
	s.stop()
	s = start(t, dir)
	s.runs("f", "n", "two/")
}

func TestRollBack(t *testing.T) {
	s := start(t, t.TempDir())
	s.create("f", "one", "first")
	s.edit("f", func(f *engine.Flow) { f.Nodes["gone"] = node("gone", "probe", "g", "of the deleted node") })
	s.deploy("f", "anna")
	s.edit("f", func(f *engine.Flow) {
		f.Name = "Renamed"
		f.Nodes["n"].Config["text"], f.Nodes["n"].Config["password"] = "two", "second"
		delete(f.Nodes, "gone")
	})
	s.deploy("f", "ben")
	s.setText("f", "not deployed")
	entries, _ := s.list("f")

	require.NoError(t, s.rollBack("f", entries[1].ID))
	s.runs("f", "n", "one/second") // the current password: the old one may be long invalid
	s.runs("f", "gone", "g/of the deleted node")
	f := s.draft("f")
	assert.Equal(t, "Flow f", f.Name)
	assert.Equal(t, "one", f.Nodes["n"].Config["text"])
	assert.False(t, modified(f), "the next deploy of all changed flows does not bring the error back")

	after, running := s.list("f")
	require.Len(t, after, 4)
	assert.Equal(t, engine.DeployEntry{ID: running, FlowID: "f", At: after[0].At, By: "ria", Kind: engine.KindRollback, From: entries[1].ID}, after[0])
	assert.Equal(t, engine.KindDraft, after[1].Kind)
	require.NoError(t, s.rollBack("f", after[1].ID))
	s.runs("f", "n", "one/second")
	f = s.draft("f")
	assert.Equal(t, "not deployed", f.Nodes["n"].Config["text"], "the replaced edits come back as edits")
	assert.True(t, modified(f))
	_, running2 := s.list("f")
	assert.Equal(t, running, running2)
}

func TestRollBackThatFailsChangesNothing(t *testing.T) {
	for _, mode := range []engine.DeployMode{engine.DeployFull, engine.DeployNodes} {
		t.Run(string(mode), func(t *testing.T) {
			dir := t.TempDir()
			s := start(t, dir)
			s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"] = node("c", "conn", "shared one", "") })
			s.create("f", "one", "")
			s.edit("f", func(f *engine.Flow) { f.Nodes["n"].Config["conn"] = "c" })
			s.deploy("f", "")
			entries, _ := s.list("f")
			s.setText("f", "two")
			s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"].Config["text"] = "shared two" })
			s.deploy("f", "")
			s.setText("f", "edit")

			_, st, err := s.store.Get("f", entries[0].ID)
			require.NoError(t, err)
			st.Flow.Nodes["n"].Config["text"] = "fail"
			err = s.RollBack("f", *st, engine.RollbackOptions{Mode: mode, Restore: []string{"node:c"}})
			require.ErrorIs(t, err, engine.ErrNodeInit)
			check := func() {
				s.runs("f", "n", "two/")
				s.runs(engine.SharedFlowID, "c", "shared two/")
				f := s.draft("f")
				assert.Equal(t, "edit", f.Nodes["n"].Config["text"])
				assert.Equal(t, engine.FlowStatusActive, f.Status)
				assert.True(t, modified(f))
				assert.Equal(t, "shared two", s.draft(engine.SharedFlowID).Nodes["c"].Config["text"])
			}
			check()
			s.stop()
			s = start(t, dir)
			check()
		})
	}
}

func TestRollBackWithDependencies(t *testing.T) {
	s := start(t, t.TempDir())
	sf := engine.NewSubflow("sub", "Sub")
	sf.Nodes["in"] = node("in", "probe", "one", "")
	_, err := s.CreateSubflow(sf)
	require.NoError(t, err)
	s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"] = node("c", "conn", "one", "pw") })
	for _, id := range []string{"f", "g"} {
		s.create(id, "x", "")
		s.edit(id, func(f *engine.Flow) {
			f.Nodes["n"].Config["conn"] = "c"
			f.Nodes["s"] = &engine.Node{ID: "s", Type: engine.SubflowTypePrefix + "sub"}
		})
		s.deploy(id, "")
	}
	entries, _ := s.list("f")
	_, st, err := s.store.Get("f", entries[0].ID)
	require.NoError(t, err)
	assert.Empty(t, s.Dependencies("f", *st))

	time.Sleep(time.Millisecond)
	_, err = s.UpdateSubflow("sub", func(sf *engine.Subflow) error { sf.Nodes["in"].Config["text"] = "two"; return nil })
	require.NoError(t, err)
	s.edit(engine.SharedFlowID, func(f *engine.Flow) { f.Nodes["c"].Config["text"] = "two" })
	s.deploy("f", "")
	s.deploy("g", "")
	deps := s.Dependencies("f", *st)
	require.Len(t, deps, 2)
	assert.Equal(t, engine.Dependency{Subflow: true, ID: "sub", Name: "Sub", UsedBy: []string{"Flow g"}}, deps[0])
	assert.Equal(t, []string{"Flow g"}, deps[1].UsedBy)

	require.NoError(t, s.rollBack("f", entries[0].ID))
	s.runs("f", "s/in", "two/")
	s.runs(engine.SharedFlowID, "c", "two/pw")

	require.NoError(t, s.rollBack("f", entries[0].ID, "subflow:sub", "node:c"))
	s.runs("f", "s/in", "one/")
	s.runs(engine.SharedFlowID, "c", "one/pw")
	s.runs("g", "s/in", "two/")
	assert.True(t, modified(s.draft("g")), "the other flow gets the subflow with its next deploy")

	// What is gone comes back by itself, with its secrets.
	s.edit("f", func(f *engine.Flow) { delete(f.Nodes, "s"); delete(f.Nodes["n"].Config, "conn") })
	s.deploy("f", "")
	require.NoError(t, s.DeleteFlow("g"))
	require.NoError(t, s.DeleteSubflow("sub"))
	s.edit(engine.SharedFlowID, func(f *engine.Flow) { delete(f.Nodes, "c") })
	require.NoError(t, s.DeployFlow(engine.SharedFlowID))
	require.NoError(t, s.rollBack("f", entries[0].ID))
	s.runs("f", "s/in", "one/")
	s.runs(engine.SharedFlowID, "c", "one/pw")
}

func TestASecretRemovedByMistakeComesBack(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	s.create("f", "one", "pw")
	s.deploy("f", "")
	s.edit("f", func(f *engine.Flow) { delete(f.Nodes["n"].Config, "password") })
	s.deploy("f", "")
	entries, _ := s.list("f")
	require.Len(t, entries, 2, "the same but for the password")
	_, st, err := s.store.Get("f", entries[0].ID)
	require.NoError(t, err)
	assert.NotContains(t, st.Flow.Nodes["n"].Config, "password", "the running state has none, also after a restart")

	require.NoError(t, s.rollBack("f", entries[1].ID))
	s.runs("f", "n", "one/pw")
	require.NoError(t, s.rollBack("f", entries[0].ID))
	assert.NotContains(t, s.draft("f").Nodes["n"].Config, "password")
}

func TestSecretsAreNotInTheFile(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	s.create("f", "one", "top-secret-value")
	s.deploy("f", "")
	entries, _ := s.list("f")
	var packed []byte
	require.NoError(t, s.store.db.QueryRow("SELECT state FROM deploys WHERE id = ?", entries[0].ID).Scan(&packed))
	content, err := unpack(packed)
	require.NoError(t, err)
	assert.Contains(t, string(content), "one")
	assert.NotContains(t, string(content), "top-secret-value")
	info, err := os.Stat(filepath.Join(dir, "deploys.db"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// The secrets of a deleted node go with the last state that has it.
	s.edit("f", func(f *engine.Flow) { delete(f.Nodes, "n"); f.Nodes["m"] = node("m", "probe", "0", "") })
	for i := range Keep {
		assert.Contains(t, s.creds.DeployedSecrets("f"), "/n")
		s.edit("f", func(f *engine.Flow) { f.Nodes["m"].Config["text"] = strings.Repeat("m", i+1) })
		s.deploy("f", "")
	}
	assert.Empty(t, s.creds.DeployedSecrets("f"))
	s.create("h", "x", "pw")
	s.deploy("h", "")
	assert.NotEmpty(t, s.creds.DeployedSecrets("h"))
	require.NoError(t, s.DeleteFlow("h"))
	assert.Empty(t, s.creds.DeployedSecrets("h"))
}
