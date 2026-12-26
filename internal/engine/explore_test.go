package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// lookout answers with its own configuration.
type lookout struct {
	all    *lookouts
	config map[string]any
	rt     *registry.NodeRuntime
}

type lookouts struct {
	mu           sync.Mutex
	made, closed int
	err          error
	block        chan struct{}
}

func (l *lookouts) count() (made, closed int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.made, l.closed
}

func (n *lookout) SetConfig(c map[string]any) error {
	n.config = c
	if c["broken"] == true {
		return errors.New("broken settings")
	}
	return nil
}

func (n *lookout) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	n.all.mu.Lock()
	defer n.all.mu.Unlock()
	n.all.made++
	return nil
}

func (n *lookout) Close() error {
	n.all.mu.Lock()
	defer n.all.mu.Unlock()
	n.all.closed++
	return nil
}

func (n *lookout) Explore(ctx context.Context, q registry.ExploreQuery) (*registry.ExploreResult, error) {
	n.all.mu.Lock()
	err, block := n.all.err, n.all.block
	n.all.mu.Unlock()
	if block != nil {
		<-block
	}
	if err != nil {
		return nil, err
	}
	out := &registry.ExploreResult{}
	for _, key := range []string{"url", "password"} {
		text, _ := n.config[key].(string)
		out.Items = append(out.Items, registry.ExploreItem{ID: key, Name: text})
	}
	if id, _ := n.config["tls"].(string); id != "" {
		if other, ok := n.rt.GetNode(id); ok {
			out.Items = append(out.Items, registry.ExploreItem{ID: "tls", Name: other.(*helper).text})
		}
	}
	return out, nil
}

type helper struct{ text string }

func (h *helper) SetConfig(c map[string]any) error { h.text, _ = c["text"].(string); return nil }

func exploreEngine(t *testing.T) (*FlowEngine, *lookouts) {
	all := &lookouts{}
	reg := registry.NewNodeRegistry()
	register(t, reg, "lookout", registry.NodeMetadata{Category: ConfigCategory, ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
		"password": {Type: "string", Widget: registry.WidgetCredential}}}}, func() registry.Node { return &lookout{all: all} })
	register(t, reg, "helper", registry.NodeMetadata{Category: ConfigCategory}, func() registry.Node { return &helper{} })
	e := newTestEngine(reg)
	t.Cleanup(func() { _ = e.Stop() })
	flow := newFlow("f", map[string]string{"plc": "lookout", "tls": "helper", "other": "helper"})
	flow.Config.Environment = map[string]string{"HOST": "press"}
	flow.Nodes["plc"].Config = map[string]any{"url": "${HOST}", "password": "secret", "tls": "tls"}
	flow.Nodes["tls"].Config = map[string]any{"text": "${HOST}"}
	require.NoError(t, e.AddFlow(flow))
	return e, all
}

func found(r *registry.ExploreResult) map[string]string {
	out := map[string]string{}
	for _, item := range r.Items {
		out[item.ID] = item.Name
	}
	return out
}

var items = registry.ExploreQuery{Kind: registry.ExploreItems}

func TestExploreUsesTheFormOrTheDraft(t *testing.T) {
	e, all := exploreEngine(t)
	r, fresh, err := e.Explore(context.Background(), "f", "plc", nil, items)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, map[string]string{"url": "press", "password": "secret", "tls": "press"}, found(r))

	// The next question goes to the same instance.
	_, fresh, err = e.Explore(context.Background(), "f", "plc", nil, items)
	require.NoError(t, err)
	assert.False(t, fresh)
	made, closed := all.count()
	assert.Equal(t, []int{1, 0}, []int{made, closed})

	// What the form has counts, with the secret it only knows as a placeholder.
	r, fresh, err = e.Explore(context.Background(), "f", "plc", map[string]any{"url": "other", "password": registry.SecretPlaceholder}, items)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, map[string]string{"url": "other", "password": "secret"}, found(r))
	flow, err := e.GetFlow("f")
	require.NoError(t, err)
	assert.Equal(t, "${HOST}", flow.Nodes["plc"].Config["url"], "the draft stays as it is")

	require.NoError(t, e.Stop())
	require.Eventually(t, func() bool { made, closed := all.count(); return made == closed }, 2*time.Second, time.Millisecond)
	_, _, err = e.Explore(context.Background(), "f", "plc", nil, items)
	assert.ErrorIs(t, err, ErrExplore)
}

func TestExploreFindsSharedNodes(t *testing.T) {
	e, _ := exploreEngine(t)
	setShared(t, e, &Node{ID: "line", Type: "lookout", Config: map[string]any{"url": "shared"}})
	for _, container := range []string{"f", SharedFlowID} {
		r, _, err := e.Explore(context.Background(), container, "line", nil, items)
		require.NoError(t, err)
		assert.Equal(t, "shared", found(r)["url"])
	}
}

func TestExploreErrors(t *testing.T) {
	e, all := exploreEngine(t)
	ask := func(flow, node string, config map[string]any) error {
		_, _, err := e.Explore(context.Background(), flow, node, config, items)
		return err
	}
	assert.ErrorIs(t, ask("nobody", "plc", nil), ErrFlowNotFound)
	assert.ErrorIs(t, ask("f", "nobody", nil), ErrNodeNotFound)
	assert.ErrorIs(t, ask("f", "tls", nil), ErrInvalidFlow, "nothing to look at")
	err := ask("f", "plc", map[string]any{"broken": true})
	assert.ErrorIs(t, err, ErrNodeInit)
	assert.ErrorContains(t, err, "broken settings")

	// After an error the next question connects anew.
	away := errors.New("nobody answers")
	all.mu.Lock()
	all.err = away
	all.mu.Unlock()
	err = ask("f", "plc", nil)
	assert.ErrorIs(t, err, ErrExplore)
	assert.ErrorIs(t, err, away)
	all.mu.Lock()
	all.err = nil
	all.mu.Unlock()
	_, fresh, err := e.Explore(context.Background(), "f", "plc", nil, items)
	require.NoError(t, err)
	assert.True(t, fresh)
	require.Eventually(t, func() bool { _, closed := all.count(); return closed == 1 }, 2*time.Second, time.Millisecond)
}

// Not more connections than maxExplorers stay open, and none is closed while
// somebody uses it.
func TestExploreKeepsFewInstances(t *testing.T) {
	e, all := exploreEngine(t)
	block := make(chan struct{})
	all.block = block
	done := make(chan error, 1)
	go func() {
		_, _, err := e.Explore(context.Background(), "f", "plc", nil, items)
		done <- err
	}()
	require.Eventually(t, func() bool { made, _ := all.count(); return made == 1 }, 2*time.Second, time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	all.mu.Lock()
	all.block = nil
	all.mu.Unlock()
	for i := range maxExplorers {
		_, _, err := e.Explore(context.Background(), "f", "plc", map[string]any{"url": string(rune('a' + i))}, items)
		require.NoError(t, err)
	}
	_, closed := all.count()
	assert.Zero(t, closed, "the oldest is in use")
	close(block)
	require.NoError(t, <-done)
	require.Eventually(t, func() bool { _, closed := all.count(); return closed == 1 }, 2*time.Second, time.Millisecond)
	assert.Len(t, e.exploring.open, maxExplorers)
}
