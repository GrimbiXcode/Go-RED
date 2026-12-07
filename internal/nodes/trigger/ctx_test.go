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
	assert.Empty(t, n.timers, "no second send should have been scheduled")
	n.mu.Unlock()

	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, 0, rec.Len(), "nothing may be sent for a cancelled message")
	require.NoError(t, n.Close())
}
