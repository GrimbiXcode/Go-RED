package trigger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An already-cancelled per-message context must be honored: Receive
// returns an error wrapping context.Canceled, sends nothing, and leaves no
// second-send timer behind.
func TestNode_Receive_CancelledContext_Errors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	n := &Node{
		FirstPayload:  typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"},
		SecondPayload: typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"},
		DelayMs:       5,
	}
	rec, err := nodetest.Run(ctx, n, map[string]interface{}{"payload": "x"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "error should wrap context.Canceled, got: %v", err)

	n.mu.Lock()
	assert.Empty(t, n.waits, "no second send should have been scheduled")
	n.mu.Unlock()

	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, 0, rec.Len(), "nothing may be sent for a cancelled message")
	require.NoError(t, n.Close())
}

// A repeated message that waits for room in the flow must not outlive the node.
func TestNode_RepeatEndsWithTheNode(t *testing.T) {
	n := configured(t, map[string]any{"mode": "repeat", "delayMs": 1.0})
	out := nodetest.NewFullFlow()
	require.NoError(t, n.Receive(context.Background(), map[string]any{"payload": 1.0}, out))
	time.Sleep(20 * time.Millisecond) // the second one waits
	require.NoError(t, n.Close())
	time.Sleep(20 * time.Millisecond)
	out.Open()
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, out.Len())
}
