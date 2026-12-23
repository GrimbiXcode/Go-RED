package mqttout

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/mqttbroker"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockingToken never completes - it stands in for a publish the broker
// never acknowledges.
type blockingToken struct{}

func (blockingToken) Wait() bool                       { select {} }
func (blockingToken) WaitTimeout(d time.Duration) bool { time.Sleep(d); return false }
func (blockingToken) Done() <-chan struct{}            { return make(chan struct{}) }
func (blockingToken) Error() error                     { return nil }

// blockingClient is a fakeClient whose Publish never completes.
type blockingClient struct{ fakeClient }

func (c *blockingClient) Publish(string, byte, bool, interface{}) mqtt.Token { return blockingToken{} }

// blockingBroker is a fakeBroker that hands out a blockingClient.
type blockingBroker struct{ client *blockingClient }

func (b *blockingBroker) Client() mqtt.Client                           { return b.client }
func (b *blockingBroker) Refused() error                                { return nil }
func (b *blockingBroker) Ready(context.Context) error                   { return nil }
func (b *blockingBroker) Reserve(context.Context, byte) (func(), error) { return func() {}, nil }
func (b *blockingBroker) Subscribe(mqttbroker.Subscription) func()      { return func() {} }
func (b *blockingBroker) SetConfig(map[string]any) error                { return nil }

// A publish that the broker never acknowledges must not hold Receive for
// the full publishTimeout (10s) once the per-message context is cancelled:
// Receive returns promptly with an error wrapping context.Canceled.
func TestNode_Receive_CancelledContext_DoesNotWaitForPublish(t *testing.T) {
	broker := &blockingBroker{client: &blockingClient{}}
	rt := registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: "f1", NodeID: "mqttout-1", NodeType: "mqtt out", GetNode: func(nodeID string) (registry.Node, bool) {
		if nodeID == "b1" {
			return broker, true
		}
		return nil, false
	}})
	ctx, cancel := context.WithCancel(registry.WithRuntime(context.Background(), rt))
	defer cancel()

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	n := &Node{Broker: "b1", Topic: "t"}
	start := time.Now()
	_, err := nodetest.Single(t, ctx, n, registry.Msg{"payload": "x"})
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "error should wrap context.Canceled, got: %v", err)
	assert.Less(t, elapsed, time.Second)
}
