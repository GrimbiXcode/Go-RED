package dto

import (
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlowStatusFromEngine(t *testing.T) {
	cases := map[engine.FlowStatus]FlowStatus{
		engine.FlowStatusInactive: FlowStatusDraft,
		engine.FlowStatusActive:   FlowStatusRunning,
		engine.FlowStatusError:    FlowStatusError,
	}
	for in, want := range cases {
		assert.Equal(t, want, FlowStatusFromEngine(in))
	}
}

func TestToWireAndSummary(t *testing.T) {
	flow := engine.NewFlow("flow-1", "Flow 1")
	flow.Nodes["n1"] = &engine.Node{ID: "n1", Type: "inject", X: 10, Y: 20, Config: map[string]interface{}{"a": 1}}
	flow.Connections = append(flow.Connections, engine.NodeConnection{ID: "c1", SourceNode: "n1", TargetNode: "n1"})
	flow.Config.MaxConcurrency = 3
	flow.Config.Environment["HOST"] = "example"

	wire := ToWire(flow)
	assert.Equal(t, "flow-1", wire.ID)
	assert.Equal(t, FlowStatusDraft, wire.Status)
	require.Contains(t, wire.Nodes, "n1")
	assert.Equal(t, Position{X: 10, Y: 20}, wire.Nodes["n1"].Position)
	assert.Equal(t, 3, wire.Config.MaxConcurrency)
	assert.Equal(t, "example", wire.Config.Environment["HOST"])

	summary := ToWireSummary(flow)
	assert.Equal(t, "flow-1", summary.ID)
	assert.Equal(t, 1, summary.NodeCount)
	assert.Equal(t, FlowStatusDraft, summary.Status)
}

func TestFlowUpdateRequestApplyTo(t *testing.T) {
	flow := engine.NewFlow("flow-1", "Flow 1")
	flow.Nodes["n1"] = &engine.Node{ID: "n1", Type: "inject"}

	newName := "Renamed"
	req := &FlowUpdateRequest{
		Name: &newName,
		Nodes: map[string]Node{
			"n1": {Type: "inject", Position: Position{X: 5, Y: 6}},
			"n2": {Type: "debug", Position: Position{X: 1, Y: 2}},
		},
		Config: &FlowConfig{MaxConcurrency: 42, Environment: map[string]string{"A": "1"}},
	}
	req.ApplyTo(flow)

	assert.Equal(t, "Renamed", flow.Name)
	require.Contains(t, flow.Nodes, "n1")
	require.Contains(t, flow.Nodes, "n2")
	assert.Equal(t, float64(5), flow.Nodes["n1"].X)
	assert.Equal(t, "1", flow.Config.Environment["A"])
	assert.Equal(t, 42, flow.Config.MaxConcurrency)
}

func TestPopulateFromWire(t *testing.T) {
	flow := engine.NewFlow("flow-1", "Imported")
	wire := Flow{
		Description: "an import",
		Nodes: map[string]Node{
			"n1": {Type: "inject", Position: Position{X: 1, Y: 2}},
		},
		Connections: []Connection{{ID: "c1", SourceNode: "n1", TargetNode: "n1"}},
		Config:      FlowConfig{MaxConcurrency: 7},
	}
	PopulateFromWire(flow, wire)

	assert.Equal(t, "an import", flow.Description)
	require.Contains(t, flow.Nodes, "n1")
	assert.Len(t, flow.Connections, 1)
	assert.Equal(t, 7, flow.Config.MaxConcurrency)
}

func TestSubflowAndGroupsRoundTrip(t *testing.T) {
	sf := engine.NewSubflow("sf", "Sub")
	sf.Nodes["n"] = &engine.Node{ID: "n", Type: "change", Config: map[string]any{"a": 1.0}}
	sf.Connections = []engine.NodeConnection{{ID: "c", SourceNode: engine.SubflowInputNode, TargetNode: "n"}}
	sf.Groups = map[string]*engine.Group{"g": {ID: "g", Name: "G", Nodes: []string{"n"}, Style: map[string]any{"fill": "#fff"}, Env: []engine.EnvVar{{Name: "A", Value: "1"}}, W: 10, H: 5}}
	sf.Env = []engine.EnvVar{{Name: "X", Type: "num", Value: "2"}}

	back := SubflowFromWire(SubflowToWire(sf))
	assert.Equal(t, sf.Nodes, back.Nodes)
	assert.Equal(t, sf.Connections, back.Connections)
	assert.Equal(t, sf.Groups, back.Groups)
	assert.Equal(t, sf.Env, back.Env)
	assert.Equal(t, sf.Inputs, back.Inputs)
	assert.Equal(t, sf.Outputs, back.Outputs)

	flow := engine.NewFlow("f", "F")
	req := FlowUpdateRequest{Groups: map[string]Group{"g": {Nodes: nil}}}
	req.ApplyTo(flow)
	require.Contains(t, flow.Groups, "g")
	assert.Equal(t, "g", flow.Groups["g"].ID, "the map key is the ID")
	assert.Equal(t, []string{}, flow.Groups["g"].Nodes)

	req = FlowUpdateRequest{Groups: map[string]Group{}}
	req.ApplyTo(flow)
	assert.Nil(t, flow.Groups, "an empty map removes every group")
}

func TestDeliverySettingsRoundTrip(t *testing.T) {
	flow := engine.NewFlow("f", "F")
	flow.Nodes["n"] = &engine.Node{ID: "n", Type: "debug", Processing: engine.ProcessingTopic}
	flow.Config.Overflow = engine.OverflowDrop
	flow.Config.KeepFailed = engine.KeepFailedAll
	wire := ToWire(flow)
	assert.Equal(t, "topic", wire.Nodes["n"].Processing)
	assert.Equal(t, "drop", wire.Config.Overflow)
	assert.Equal(t, "all", wire.Config.KeepFailed)

	imported := engine.NewFlow("g", "G")
	PopulateFromWire(imported, wire)
	assert.Equal(t, engine.ProcessingTopic, imported.Nodes["n"].Processing)
	assert.Equal(t, engine.OverflowDrop, imported.Config.Overflow)
	assert.Equal(t, engine.KeepFailedAll, imported.Config.KeepFailed)

	(&FlowUpdateRequest{Config: &FlowConfig{}}).ApplyTo(imported)
	assert.Equal(t, engine.OverflowWait, imported.Config.Overflow)
	assert.Equal(t, engine.KeepFailedOff, imported.Config.KeepFailed)
}

// An edit in the second of the deploy must not look deployed.
func TestTimesTellAnEditFromTheDeployBeforeIt(t *testing.T) {
	deployed := time.Date(2026, 1, 2, 3, 4, 5, 100_000_000, time.UTC)
	flow := &engine.Flow{ID: "f", CreatedAt: deployed, DeployedAt: deployed, UpdatedAt: deployed.Add(300 * time.Millisecond)}
	full, summary := ToWire(flow), ToWireSummary(flow)
	assert.Equal(t, []string{"2026-01-02T03:04:05.1Z", "2026-01-02T03:04:05.4Z"}, []string{full.DeployedAt, full.UpdatedAt})
	assert.Equal(t, []string{full.DeployedAt, full.UpdatedAt}, []string{summary.DeployedAt, summary.UpdatedAt})
}
