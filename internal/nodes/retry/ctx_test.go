package retry

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A stop does not wait for the next attempt: the message fails at once.
func TestRetry_StopFailsWhatWaits(t *testing.T) {
	f := run(t, true, map[string]any{"pauseMs": 60000.0})
	require.NoError(t, f.send(registry.Msg{"payload": 1.0}))
	f.next().done(errors.New("x"))
	f.stop() // within a second
	assert.ErrorIs(t, f.result(), errStopped)
	assert.Zero(t, f.rec.Len(), "nobody would get it")
	assert.ErrorIs(t, f.send(registry.Msg{}), errEnding)
}
