package registry

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEventBus(t *testing.T) {
	t.Run("PublishError calls every registered error handler", func(t *testing.T) {
		bus := NewEventBus()
		var calls []NodeErrorEvent
		bus.OnError(func(evt NodeErrorEvent) { calls = append(calls, evt) })
		bus.OnError(func(evt NodeErrorEvent) { calls = append(calls, evt) })

		bus.PublishError(NodeErrorEvent{NodeID: "n1", Err: errors.New("boom")})

		assert.Len(t, calls, 2)
		assert.Equal(t, "n1", calls[0].NodeID)
	})

	t.Run("PublishStatus calls every registered status handler", func(t *testing.T) {
		bus := NewEventBus()
		var calls []NodeStatusEvent
		bus.OnStatus(func(evt NodeStatusEvent) { calls = append(calls, evt) })

		bus.PublishStatus(NodeStatusEvent{NodeID: "n1", Status: Status{Fill: "green", Text: "connected"}})

		assert.Len(t, calls, 1)
		assert.Equal(t, "connected", calls[0].Status.Text)
	})

	t.Run("PublishComplete calls every registered complete handler", func(t *testing.T) {
		bus := NewEventBus()
		var calls []NodeCompleteEvent
		bus.OnComplete(func(evt NodeCompleteEvent) { calls = append(calls, evt) })

		bus.PublishComplete(NodeCompleteEvent{NodeID: "n1", Msg: map[string]interface{}{"a": 1}})

		assert.Len(t, calls, 1)
		assert.Equal(t, map[string]interface{}{"a": 1}, calls[0].Msg)
	})

	t.Run("PublishError with no handlers registered does not panic", func(t *testing.T) {
		bus := NewEventBus()
		assert.NotPanics(t, func() { bus.PublishError(NodeErrorEvent{}) })
	})

	t.Run("error/status/complete handlers are independent", func(t *testing.T) {
		bus := NewEventBus()
		errorCalls, statusCalls, completeCalls := 0, 0, 0
		bus.OnError(func(evt NodeErrorEvent) { errorCalls++ })
		bus.OnStatus(func(evt NodeStatusEvent) { statusCalls++ })
		bus.OnComplete(func(evt NodeCompleteEvent) { completeCalls++ })

		bus.PublishError(NodeErrorEvent{})
		assert.Equal(t, 1, errorCalls)
		assert.Equal(t, 0, statusCalls)
		assert.Equal(t, 0, completeCalls)

		bus.PublishStatus(NodeStatusEvent{})
		assert.Equal(t, 1, errorCalls)
		assert.Equal(t, 1, statusCalls)
		assert.Equal(t, 0, completeCalls)

		bus.PublishComplete(NodeCompleteEvent{})
		assert.Equal(t, 1, errorCalls)
		assert.Equal(t, 1, statusCalls)
		assert.Equal(t, 1, completeCalls)
	})
}

func TestEventBusHasHandlers(t *testing.T) {
	bus := NewEventBus()
	assert.False(t, bus.HasErrorHandlers())
	assert.False(t, bus.HasCompleteHandlers())
	bus.OnError(func(NodeErrorEvent) {})
	bus.OnComplete(func(NodeCompleteEvent) {})
	assert.True(t, bus.HasErrorHandlers())
	assert.True(t, bus.HasCompleteHandlers())
}

func TestEventBusSubscribeWhilePublishing(t *testing.T) {
	bus := NewEventBus()
	calls := 0
	bus.OnStatus(func(NodeStatusEvent) {
		calls++
		bus.OnStatus(func(NodeStatusEvent) {}) // must not deadlock
	})
	bus.PublishStatus(NodeStatusEvent{})
	assert.Equal(t, 1, calls)
}

func TestEventBus_Unsubscribe(t *testing.T) {
	bus := NewEventBus()
	var a, b int
	subA := bus.OnError(func(NodeErrorEvent) { a++ })
	bus.OnError(func(NodeErrorEvent) { b++ })
	subStatus := bus.OnStatus(func(NodeStatusEvent) { a++ })

	bus.Unsubscribe(subA, subStatus)
	bus.PublishError(NodeErrorEvent{})
	bus.PublishStatus(NodeStatusEvent{})
	assert.Equal(t, 0, a)
	assert.Equal(t, 1, b)
	assert.True(t, bus.HasErrorHandlers())
}

func TestNodeRuntime_UnsubscribeDropsItsHandlers(t *testing.T) {
	bus := NewEventBus()
	rt := NewNodeRuntime(RuntimeOptions{Events: bus})
	other := NewNodeRuntime(RuntimeOptions{Events: bus})
	var mine, theirs int
	rt.OnError(func(NodeErrorEvent) { mine++ })
	rt.OnComplete(func(NodeCompleteEvent) { mine++ })
	other.OnError(func(NodeErrorEvent) { theirs++ })

	rt.Unsubscribe()
	bus.PublishError(NodeErrorEvent{})
	bus.PublishComplete(NodeCompleteEvent{})
	assert.Equal(t, 0, mine)
	assert.Equal(t, 1, theirs)
	assert.False(t, bus.HasCompleteHandlers())
}

// The strongest answer counts, whoever gives it first.
func TestEventBus_Handle(t *testing.T) {
	var bus EventBus
	assert.Equal(t, Unhandled, bus.PublishError(NodeErrorEvent{}))
	bus.OnError(func(evt NodeErrorEvent) { evt.Handle(Kept) })
	bus.OnError(func(evt NodeErrorEvent) { evt.Handle(Caught) })
	bus.OnError(func(NodeErrorEvent) {})
	assert.Equal(t, Kept, bus.PublishError(NodeErrorEvent{}))
	assert.Equal(t, Unhandled, bus.PublishFailure(NodeErrorEvent{}), "a list of its own")
	NodeErrorEvent{}.Handle(Kept) // an event nobody asks about
}
