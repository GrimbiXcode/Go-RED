package websocketin

import (
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The OnMessage handler outlives Start (it stays registered on the shared
// config node), so once the flow context is cancelled Start must return
// promptly and a message arriving afterwards must not be sent.
func TestNode_Start_StopsSendingAfterCancel(t *testing.T) {
	fs := &fakeServer{}
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, &Node{Server: "s1"}, runtimeWith(fs), rec)

	require.Eventually(t, fs.registered, time.Second, 5*time.Millisecond)

	fs.fire([]byte("before"), true)
	assert.Equal(t, 1, rec.Len())

	stop() // fails the test unless Start returns within 1s

	fs.fire([]byte("after"), true)
	assert.Equal(t, 1, rec.Len(), "nothing should be sent after the flow context ended")
}
