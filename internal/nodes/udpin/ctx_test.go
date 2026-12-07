package udpin

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
)

// Start blocks reading datagrams; cancelling its context must close the
// socket and make Start return promptly.
func TestNode_Start_ReturnsAfterCancel(t *testing.T) {
	n := &Node{Port: freePort(t), Datatype: "utf8"}
	stop := nodetest.Start(t, n, nil, &nodetest.Recorder{})
	stop()
}
