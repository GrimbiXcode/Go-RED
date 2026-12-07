package batch

import (
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When the flow context ends, Start must return within 1s and drop the
// messages still buffered for the next flush, so an undeployed flow holds
// nothing.
func TestNode_Start_IntervalMode_DropsBufferOnCancel(t *testing.T) {
	n := &Node{Mode: "interval", IntervalMs: 60000} // effectively never flushes
	_, _ = nodetest.Run(nil, n, registry.Msg{"payload": "a"})
	_, _ = nodetest.Run(nil, n, registry.Msg{"payload": "b"})

	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nil, rec)
	time.Sleep(20 * time.Millisecond)
	stop() // asserts Start returns within 1s

	n.mu.Lock()
	assert.Empty(t, n.buffer, "the pending buffer should be released when the flow context ends")
	n.mu.Unlock()
	assert.Zero(t, rec.Len(), "nothing should have been flushed")

	// Close is also safe on an already-drained node.
	require.NoError(t, n.Close())
}
