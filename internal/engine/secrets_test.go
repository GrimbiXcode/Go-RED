package engine

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// secretNode records the config it was deployed with.
type secretNode struct {
	mu     *sync.Mutex
	config *map[string]any
}

func (n secretNode) SetConfig(c map[string]any) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	*n.config = c
	return nil
}
func (secretNode) Receive(context.Context, registry.Msg, registry.Output) error { return nil }

func secretEngine(t *testing.T) (*FlowEngine, func() map[string]any, *memoryFlowStore) {
	t.Helper()
	var mu sync.Mutex
	var deployed map[string]any
	reg := registry.NewNodeRegistry()
	register(t, reg, "login", registry.NodeMetadata{
		Inputs: []registry.Port{{ID: "input"}},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"user":     {Type: "string", Widget: registry.WidgetText},
			"password": {Type: "string", Widget: registry.WidgetCredential},
		}},
	}, func() registry.Node { return secretNode{mu: &mu, config: &deployed} })
	e := newTestEngine(reg)
	store := newMemoryFlowStore()
	e.SetFlowStore(store)
	t.Cleanup(func() { e.Stop() })
	return e, func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return deployed
	}, store
}

func loginFlow(password any) *Flow {
	f := newFlow("s", map[string]string{"n": "login"})
	f.Nodes["n"].Config = map[string]any{"user": "bob", "password": password}
	return f
}

func TestSecretsAreMaskedOnRead(t *testing.T) {
	e, deployed, store := secretEngine(t)
	require.NoError(t, e.AddFlow(loginFlow("hunter2")))

	got, err := e.GetFlow("s")
	require.NoError(t, err)
	assert.Equal(t, registry.SecretPlaceholder, got.Nodes["n"].Config["password"])
	assert.Equal(t, "bob", got.Nodes["n"].Config["user"])
	assert.Equal(t, registry.SecretPlaceholder, e.GetAllFlows()[0].Nodes["n"].Config["password"])

	saved, err := store.LoadFlow("s")
	require.NoError(t, err)
	assert.Equal(t, "hunter2", saved.Nodes["n"].Config["password"], "the flow store gets the value (it encrypts it)")

	require.NoError(t, e.DeployFlow("s"))
	assert.Equal(t, "hunter2", deployed()["password"], "deploy uses the value")

	exported, err := e.ExportFlow("s")
	require.NoError(t, err)
	assert.NotContains(t, exported.Nodes["n"].Config, "password")
	assert.Equal(t, "bob", exported.Nodes["n"].Config["user"])
	_, err = e.ExportFlow("nope")
	assert.ErrorIs(t, err, ErrFlowNotFound)
}

func TestSecretsSurviveAnUpdateWithThePlaceholder(t *testing.T) {
	e, deployed, _ := secretEngine(t)
	require.NoError(t, e.AddFlow(loginFlow("hunter2")))

	// The editor writes back what it read: the placeholder keeps the value.
	read, err := e.GetFlow("s")
	require.NoError(t, err)
	updated, err := e.UpdateFlow("s", func(f *Flow) error {
		f.Nodes = read.Nodes
		f.Nodes["n"].Config["user"] = "alice"
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, registry.SecretPlaceholder, updated.Nodes["n"].Config["password"])
	require.NoError(t, e.DeployFlow("s"))
	assert.Equal(t, "hunter2", deployed()["password"])
	assert.Equal(t, "alice", deployed()["user"])

	// A new value replaces it, an empty one clears it.
	_, err = e.UpdateFlow("s", func(f *Flow) error { f.Nodes["n"].Config["password"] = "new"; return nil })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlow("s"))
	assert.Equal(t, "new", deployed()["password"])

	cleared, err := e.UpdateFlow("s", func(f *Flow) error { f.Nodes["n"].Config["password"] = ""; return nil })
	require.NoError(t, err)
	assert.Equal(t, "", cleared.Nodes["n"].Config["password"], "an empty secret is shown as empty")
}

func TestPlaceholderWithoutValueIsDropped(t *testing.T) {
	e, deployed, _ := secretEngine(t)
	require.NoError(t, e.AddFlow(loginFlow(registry.SecretPlaceholder)))
	require.NoError(t, e.DeployFlow("s"))
	assert.NotContains(t, deployed(), "password", "an imported placeholder has no value to keep")

	// Deploy of a full definition keeps the stored secret for a placeholder.
	_, err := e.UpdateFlow("s", func(f *Flow) error { f.Nodes["n"].Config["password"] = "pw"; return nil })
	require.NoError(t, err)
	require.NoError(t, e.Deploy(loginFlow(registry.SecretPlaceholder)))
	assert.Equal(t, "pw", deployed()["password"])
}
