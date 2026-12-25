package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// track sends one message from src and returns what its sender is told.
func track(t *testing.T, nodes ...func(context.Context, registry.Msg, registry.Output) error) (*FlowEngine, chan error) {
	t.Helper()
	told := make(chan error, 10)
	e := schedEngine(t, 10, nil, func(ctx context.Context, _ registry.Output) {
		rt, _ := registry.RuntimeFromContext(ctx)
		if err := rt.SendTracked(ctx, 0, registry.Msg{}, registry.Tracking{OnFailure: registry.Kept.Always(), Done: func(err error) { told <- err }}); err != nil {
			told <- err
		}
	}, nodes...)
	return e, told
}

func next(t *testing.T, told chan error) error {
	t.Helper()
	select {
	case err := <-told:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("the sender was not told")
		return nil
	}
}

func TestSendTracked_TellsWhatBecameOfTheMessage(t *testing.T) {
	broken := errors.New("broken")
	var finish func(error)
	deferred := make(chan struct{})
	block := func(ctx context.Context, _ registry.Msg, _ registry.Output) error { <-ctx.Done(); return nil }

	_, told := track(t, pass, block)
	assert.NoError(t, next(t, told), "only the next node counts")

	_, told = track(t, func(context.Context, registry.Msg, registry.Output) error { return broken })
	assert.ErrorIs(t, next(t, told), broken)

	_, told = track(t, func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		finish = registry.Defer(ctx)
		close(deferred)
		return nil
	})
	<-deferred
	assert.Empty(t, told, "not before the node is through")
	finish(broken)
	assert.ErrorIs(t, next(t, told), broken)

	_, told = track(t)
	assert.ErrorIs(t, next(t, told), registry.ErrNotWired)
}

func TestSendTracked_TellsOfEveryMessageThatIsStopped(t *testing.T) {
	for _, processing := range []Processing{ProcessingAuto, ProcessingParallel, ProcessingTopic} {
		t.Run(string(processing), func(t *testing.T) {
			told := make(chan error, 10)
			started := make(chan struct{}, 10)
			e := schedEngine(t, 10, func(f *Flow) {
				f.Config.MaxConcurrency = 1
				f.Nodes["n1"].Processing = processing
			}, func(ctx context.Context, _ registry.Output) {
				rt, _ := registry.RuntimeFromContext(ctx)
				for range 5 {
					assert.NoError(t, rt.SendTracked(ctx, 0, registry.Msg{}, registry.Tracking{OnFailure: registry.Kept.Always(), Done: func(err error) { told <- err }}))
				}
				started <- struct{}{}
			}, func(ctx context.Context, _ registry.Msg, _ registry.Output) error { <-ctx.Done(); return ctx.Err() })
			<-started
			require.NoError(t, e.Undeploy("f"))
			for range 5 {
				assert.Error(t, next(t, told))
			}
			time.Sleep(10 * time.Millisecond)
			assert.Empty(t, told, "once each")
		})
	}
}

func TestSendTracked_WaitsForEveryTarget(t *testing.T) {
	broken, release := errors.New("broken"), make(chan struct{})
	told := make(chan error, 2)
	schedEngine(t, 10, func(f *Flow) {
		for i := range f.Connections {
			f.Connections[i].SourceNode = "src"
		}
	}, func(ctx context.Context, _ registry.Output) {
		rt, _ := registry.RuntimeFromContext(ctx)
		assert.True(t, rt.Wired(0))
		assert.False(t, rt.Wired(1))
		assert.NoError(t, rt.SendTracked(ctx, 0, registry.Msg{}, registry.Tracking{OnFailure: registry.Kept.Always(), Done: func(err error) { told <- err }}))
	}, func(context.Context, registry.Msg, registry.Output) error { return broken },
		func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, told)
	close(release)
	assert.ErrorIs(t, next(t, told), broken)
}

// A deploy that replaces the target hands the message on, with its sender.
func TestSendTracked_FollowsAReplacedNode(t *testing.T) {
	first := make(chan struct{}, 1)
	calls := 0
	e, told := track(t, func(ctx context.Context, _ registry.Msg, _ registry.Output) error {
		if calls++; calls == 1 {
			first <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	<-first
	fr := runtimeOf(e, "f")
	done := make(chan error, 1)
	require.NoError(t, runtimeOf(e, "f").nodes()["src"].sendTracked(fr.ctx, 0, registry.Msg{}, registry.Tracking{OnFailure: registry.Kept.Always(), Done: func(err error) { done <- err }}))
	_, err := e.UpdateFlow("f", func(f *Flow) error { f.Nodes["n1"].Config["x"] = 1.0; return nil })
	require.NoError(t, err)
	go func() { assert.NoError(t, e.DeployFlowMode("f", DeployNodes)) }()
	assert.NoError(t, next(t, done), "handled by the successor")
	_ = told
}

func TestOnFailure_OnlyWatches(t *testing.T) {
	b := registry.NewEventBus()
	n := 0
	sub := b.OnFailure(func(registry.NodeErrorEvent) { n++ })
	assert.False(t, b.HasErrorHandlers())
	b.PublishFailure(registry.NodeErrorEvent{})
	b.Unsubscribe(sub)
	b.PublishFailure(registry.NodeErrorEvent{})
	assert.Equal(t, 1, n)
}
