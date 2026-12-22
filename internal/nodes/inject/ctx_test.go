package inject

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Start must return promptly when the flow context ends, whatever it is
// waiting for: the once delay, an interval or a far-away cron occurrence.
func TestStartReturnsOnCancel(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"manual":     {},
		"once delay": {"injectOnce": true, "onceDelay": 3600000.0},
		"interval":   {"interval": 3600000.0},
		"time":       {"repeat": "time", "at": "03:00", "days": "0"},
		"cron":       {"repeat": "cron", "crontab": "0 0 1 1 *"},
		"impossible": {"repeat": "cron", "crontab": "0 0 31 2 *"},
	} {
		t.Run(name, func(t *testing.T) {
			node := NewInjectNode()
			require.NoError(t, node.SetConfig(cfg))
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- node.Start(ctx, make(chanOutput, 1)) }()
			time.Sleep(10 * time.Millisecond)
			cancel()
			select {
			case err := <-done:
				assert.NoError(t, err)
			case <-time.After(time.Second):
				t.Fatal("Start did not return within 1s of cancellation")
			}
		})
	}
}

// Close stops a running Start as well (undeploy calls it after cancel).
func TestCloseStopsStart(t *testing.T) {
	node := NewInjectNode()
	require.NoError(t, node.SetConfig(map[string]any{"repeat": "cron", "crontab": "0 0 1 1 *"}))
	done := make(chan error, 1)
	go func() { done <- node.Start(context.Background(), make(chanOutput, 1)) }()
	require.NoError(t, node.Close())
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after Close")
	}
	require.NoError(t, node.Close(), "Close is idempotent")
}
