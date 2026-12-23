package queuenode

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A message under way that nobody confirms holds a stop up for a moment only.
func TestNode_StopsWhileAMessageIsUnderWay(t *testing.T) {
	f := run(t, newStore(t), nil)
	require.NoError(t, f.put(registry.Msg{"payload": "a"}))
	f.next()
	start := time.Now()
	f.stop()
	assert.Less(t, time.Since(start), 2*stopWait)
	assert.Equal(t, 1, f.store.len(), "it stays on disk")
}

func TestNode_ReceiveHonorsItsContext(t *testing.T) {
	f := run(t, newStore(t), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = f.node.Receive(ctx, registry.Msg{"payload": "a"}, f) // must return
}
