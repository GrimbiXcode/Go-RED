package engine

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nodes do not see the server's settings, unless the flow itself defines a
// variable of that name.
func TestNodesDoNotSeeServerSettings(t *testing.T) {
	t.Setenv("GORED_AUTH_TOKEN", "secret")
	t.Setenv("GORED_CREDENTIAL_SECRET", "secret")
	reg := registry.NewNodeRegistry()
	sink := &captureSinkNode{}
	register(t, reg, "probe", registry.NodeMetadata{Inputs: []registry.Port{{ID: "input"}}, Outputs: []registry.Port{{ID: "output"}}}, func() registry.Node {
		return &funcNode{receive: func(ctx context.Context, msg registry.Msg, out registry.Output) error {
			rt, _ := registry.RuntimeFromContext(ctx)
			msg["token"], _ = rt.Env("GORED_AUTH_TOKEN")
			msg["key"], _ = rt.Env("GORED_CREDENTIAL_SECRET")
			out.Send(0, msg)
			return nil
		}}
	})
	registerSink(t, reg, "sink", sink)
	e := newTestEngine(reg)
	defer e.Stop()
	flow := newFlow("env", map[string]string{"probe": "probe", "sink": "sink"}, wire("probe", "output", "sink"))
	flow.Config.Environment = map[string]string{"GORED_AUTH_TOKEN": "of the flow"}
	require.NoError(t, e.Deploy(flow))
	require.NoError(t, e.InjectMessage("env", "probe", registry.Msg{}))
	got := sink.waitFor(t, 1)[0]
	assert.Equal(t, "of the flow", got["token"])
	assert.Equal(t, "", got["key"])
}
