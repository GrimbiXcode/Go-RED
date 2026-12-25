package mqttin

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
)

// Cancelling the node's context ends the subscription on the shared
// connection, and nothing that arrives afterwards is sent.
func TestNode_Start_CancelEndsTheSubscription(t *testing.T) {
	broker := &fakeBroker{}
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), runtimeWith("b1", broker)))
	defer cancel()
	rec := &nodetest.Recorder{}
	done := make(chan error, 1)
	go func() { done <- (&Node{Broker: "b1", Topic: "sensors/temp"}).Start(ctx, rec) }()
	sub := broker.wait(t)

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return within 1s of cancellation")
	}
	assert.True(t, broker.ended)

	late, end := message(mqttbroker.Publication{Topic: "sensors/temp"})
	sub.Message(late)
	assert.Equal(t, "back", soon(t, end))
	assert.Zero(t, rec.Len(), "nothing should be sent after the context ended")
}
