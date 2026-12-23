package engine

import (
	"context"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/require"
)

// stuckNode ignores its context in Start and in Receive until released.
type stuckNode struct {
	funcNode
	release chan struct{}
}

func (n *stuckNode) Start(context.Context, registry.Output) error {
	<-n.release
	return nil
}

// A node that ignores its context holds up neither undeploy nor the deploy
// of modified nodes for longer than the grace period.
func TestStuckNodeDoesNotBlockStopping(t *testing.T) {
	for name, stop := range map[string]func(*FlowEngine) error{
		"undeploy": func(e *FlowEngine) error { return e.Undeploy("stuck") },
		"modified nodes": func(e *FlowEngine) error {
			if _, err := e.UpdateFlow("stuck", func(f *Flow) error {
				f.Nodes["n"].Config = map[string]any{"changed": true}
				return nil
			}); err != nil {
				return err
			}
			return e.DeployFlowMode("stuck", DeployNodes)
		},
	} {
		t.Run(name, func(t *testing.T) {
			release, received := make(chan struct{}), make(chan struct{}, 1)
			reg := registry.NewNodeRegistry()
			register(t, reg, "stuck", registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}}, func() registry.Node {
				return &stuckNode{release: release, funcNode: funcNode{receive: func(context.Context, registry.Msg, registry.Output) error {
					received <- struct{}{}
					<-release
					return nil
				}}}
			})
			e := NewFlowEngine(EngineConfig{MessageBufferSize: 8, DefaultTimeout: 10 * time.Millisecond}, reg)
			require.NoError(t, e.Start())
			defer e.Stop()
			defer close(release)
			require.NoError(t, e.Deploy(newFlow("stuck", map[string]string{"n": "stuck"})))
			require.NoError(t, e.InjectMessage("stuck", "n", registry.Msg{}))
			<-received

			done := make(chan error, 1)
			go func() { done <- stop(e) }()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(4 * time.Second):
				t.Fatal("a stuck node blocks the engine")
			}
		})
	}
}
