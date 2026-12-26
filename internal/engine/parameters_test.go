package engine

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func paramSet(t *testing.T, list ...parameters.Parameter) *parameters.Set {
	t.Helper()
	set, err := parameters.New(list)
	require.NoError(t, err)
	return set
}

func text(name, value string) parameters.Parameter {
	return parameters.Parameter{Name: name, Kind: parameters.Text, Value: value}
}

func secret(name, value string) parameters.Parameter {
	return parameters.Parameter{Name: name, Kind: parameters.Secret, Value: value}
}

type deviceNode struct{ configured func(map[string]any) }

func (n deviceNode) SetConfig(c map[string]any) error                           { n.configured(c); return nil }
func (deviceNode) Receive(context.Context, registry.Msg, registry.Output) error { return nil }

// deviceEngine has a node type "device" and returns the configuration the
// node of each address was last created with.
func deviceEngine(t *testing.T) (*FlowEngine, func(id string) map[string]any) {
	t.Helper()
	var mu sync.Mutex
	got := map[string]map[string]any{}
	reg := registry.NewNodeRegistry()
	register(t, reg, "device", registry.NodeMetadata{
		Inputs: []registry.Port{{ID: "input"}},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"id": {Type: "string"}, "host": {Type: "string"}, "port": {Type: "number"},
			"password": {Type: "string", Widget: registry.WidgetCredential},
		}},
	}, func() registry.Node {
		return deviceNode{func(c map[string]any) {
			mu.Lock()
			defer mu.Unlock()
			got[c["id"].(string)] = c
		}}
	})
	e := newTestEngine(reg)
	t.Cleanup(func() { _ = e.Stop() })
	return e, func(id string) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return got[id]
	}
}

func device(id string, config map[string]any) *Node {
	config["id"] = id
	return &Node{ID: id, Type: "device", Config: config}
}

func deviceFlow(id string, config map[string]any) *Flow {
	f := NewFlow(id, id)
	f.Nodes[id] = device(id, config)
	return f
}

func TestParameters_FillInTheSettingsOfANode(t *testing.T) {
	e, got := deviceEngine(t)
	e.SetParameters(paramSet(t, text("HOST", "10.0.0.7"), parameters.Parameter{Name: "PORT", Kind: parameters.Number, Value: 502.0}, secret("PASS", "hunter2")))
	f := deviceFlow("a", map[string]any{"host": "${HOST}", "port": "${PORT}", "password": "${PASS}"})
	f.Config.Environment = map[string]string{"HOST": "default", "OTHER": "from the flow"}
	require.NoError(t, e.Deploy(f))
	assert.Equal(t, map[string]any{"id": "a", "host": "10.0.0.7", "port": 502.0, "password": "hunter2"}, got("a"), "the parameter wins over the flow")

	def, err := e.GetFlow("a")
	require.NoError(t, err)
	assert.Equal(t, "${PASS}", def.Nodes["a"].Config["password"], "a reference is no secret")
	exported, err := e.ExportFlow("a")
	require.NoError(t, err)
	assert.Equal(t, "${PASS}", exported.Nodes["a"].Config["password"])

	g := deviceFlow("b", map[string]any{"host": "${OTHER}"})
	g.Config.Environment = map[string]string{"OTHER": "from the flow"}
	require.NoError(t, e.Deploy(g))
	assert.Equal(t, "from the flow", got("b")["host"])
}

func TestParameters_WhatCannotBeFilledInStopsTheDeploy(t *testing.T) {
	e, _ := deviceEngine(t)
	e.SetParameters(paramSet(t, text("HOST", "x"), secret("PASS", "hunter2")))
	for want, config := range map[string]map[string]any{
		"host: this server has no parameter NOWHERE": {"host": "${NOWHERE}"},
		"port: ${HOST} is not a number":              {"port": "${HOST}"},
		"host: the parameter PASS is a secret":       {"host": "${PASS}"},
	} {
		err := e.Deploy(deviceFlow("a", config))
		assert.ErrorIs(t, err, ErrNodeInit)
		assert.ErrorContains(t, err, want)
		assert.NotContains(t, err.Error(), "hunter2")
	}
}

func TestParameters_ASecretFromAFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plc"), []byte("from a file\n"), 0o600))
	before, err := hostguard.SetPolicy(hostguard.Policy{Secrets: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = hostguard.SetPolicy(before) })
	e, got := deviceEngine(t)
	e.SetParameters(paramSet(t, secret("PASS", "${secret:plc}")))
	require.NoError(t, e.Deploy(deviceFlow("a", map[string]any{"password": "${PASS}"})))
	assert.Equal(t, "from a file", got("a")["password"])
}

// A subflow can take a value under a name of its own; its nodes see no secret.
func TestParameters_InSubflows(t *testing.T) {
	e, got := deviceEngine(t)
	register(t, e.registry, "tag", oneInOneOut, tagNode)
	sink := &captureSinkNode{}
	registerSink(t, e.registry, "sink", sink)
	e.SetParameters(paramSet(t, text("LINE", "7"), secret("PASS", "hunter2")))
	sf := newTestSubflow("sf", 1, map[string]string{"a": "tag"}, wire(SubflowInputNode, "", "a"),
		NodeConnection{SourceNode: "a", SourcePort: "output", TargetNode: SubflowOutputNode, TargetPort: "0"})
	sf.Nodes["d"] = device("d", map[string]any{"host": "${WHERE}", "password": "${KEY}"})
	sf.Env = []EnvVar{{Name: "WHERE", Type: "str", Value: "default"}, {Name: "KEY", Type: "env", Value: "PASS"}}
	_, err := e.CreateSubflow(sf)
	require.NoError(t, err)
	f := newFlow("f", map[string]string{"inst": "subflow:sf", "end": "sink"}, wire("inst", "0", "end"))
	f.Nodes["inst"].Config = map[string]any{"env": []any{map[string]any{"name": "WHERE", "type": "str", "value": "${LINE}"}}}
	require.NoError(t, e.Deploy(f))
	assert.Equal(t, map[string]any{"id": "d", "host": "7", "password": "hunter2"}, got("d"))

	rt := runtimeOf(e, "f").nodes()["inst/a"].rt
	where, _ := rt.Env("WHERE")
	assert.Equal(t, "7", where)
	for _, name := range []string{"PASS", "KEY"} {
		_, ok := rt.Env(name)
		assert.False(t, ok, name)
	}

	e.SetParameters(paramSet(t, text("LINE", "7"), secret("PASS", "new")))
	require.Len(t, e.RestartOutdated(), 1)
	assert.Equal(t, "new", got("d")["password"])
}

func TestParameters_AChangeWaitsForARestart(t *testing.T) {
	e, got := deviceEngine(t)
	e.SetParameters(paramSet(t, text("HOST", "one"), text("OTHER", "x")))
	require.NoError(t, e.Deploy(deviceFlow("a", map[string]any{"host": "${HOST}"})))
	require.NoError(t, e.Deploy(deviceFlow("b", map[string]any{"host": "${OTHER}"})))
	b := runtimeOf(e, "b")

	e.SetParameters(paramSet(t, text("HOST", "two"), text("OTHER", "x"), text("NEW", "y")))
	assert.Equal(t, "one", got("a")["host"])
	assert.Equal(t, []Container{{ID: "a", Name: "a"}}, e.OutdatedFlows())

	_, err := e.UpdateFlow("a", func(f *Flow) error { f.Nodes["a"].Config["port"] = 5.0; return nil })
	require.NoError(t, err)
	assert.Equal(t, []DeployResult{{FlowID: "a"}}, e.RestartOutdated())
	assert.Equal(t, map[string]any{"id": "a", "host": "two"}, got("a"), "as deployed, without the edit")
	assert.Empty(t, e.OutdatedFlows())
	assert.Same(t, b, runtimeOf(e, "b"))
	def, err := e.GetFlow("a")
	require.NoError(t, err)
	assert.Equal(t, FlowStatusActive, def.Status)
	assert.True(t, def.UpdatedAt.After(def.DeployedAt), "the edit still waits for its deploy")

	was := runtimeOf(e, "a")
	e.SetParameters(paramSet(t, text("OTHER", "x")))
	results := e.RestartOutdated()
	require.Len(t, results, 1)
	assert.ErrorContains(t, results[0].Err, "no parameter HOST")
	assert.Same(t, was, runtimeOf(e, "a"), "it goes on with the old values")
	assert.Equal(t, "a", e.OutdatedFlows()[0].ID)

	// The setting that needed it is gone from the draft.
	_, err = e.UpdateFlow("a", func(f *Flow) error { f.Nodes["a"].Config["host"] = "fixed"; return nil })
	require.NoError(t, err)
	require.NoError(t, e.DeployFlowMode("a", DeployNodes))
	assert.Empty(t, e.OutdatedFlows())
}

// A deploy of changed nodes only must not mix old and new values.
func TestParameters_ADeployOfChangedNodesTakesTheNewValues(t *testing.T) {
	e, got := deviceEngine(t)
	f := deviceFlow("a", map[string]any{"host": "${HOST}"})
	f.Nodes["b"] = device("b", map[string]any{})
	f.Nodes["c"] = device("c", map[string]any{"host": "x"})
	e.SetParameters(paramSet(t, text("HOST", "one")))
	require.NoError(t, e.Deploy(f))

	e.SetParameters(paramSet(t, text("HOST", "one"), text("NEW", "n")))
	_, err := e.UpdateFlow("a", func(f *Flow) error { f.Nodes["b"].Config["host"] = "${NEW}"; return nil })
	require.NoError(t, err)
	assert.Empty(t, e.OutdatedFlows(), "what runs does not use it")
	require.NoError(t, e.DeployFlowMode("a", DeployNodes))
	assert.Equal(t, "n", got("b")["host"])

	e.SetParameters(paramSet(t, text("HOST", "two"), text("NEW", "n")))
	require.NoError(t, e.DeployFlowMode("a", DeployNodes))
	assert.Equal(t, "two", got("a")["host"])

	c := runtimeOf(e, "a").nodes()["c"]
	require.NoError(t, e.DeployFlowMode("a", DeployNodes))
	assert.Same(t, c, runtimeOf(e, "a").nodes()["c"], "nothing changed")
}

func TestParameters_SharedNodesRestartWithTheirUsers(t *testing.T) {
	for name, restart := range map[string]func(*FlowEngine) error{
		"all outdated":            func(e *FlowEngine) error { return e.RestartOutdated()[0].Err },
		"a deploy of a user":      func(e *FlowEngine) error { return e.DeployFlowMode("f", DeployNodes) },
		"a deploy of the shared":  func(e *FlowEngine) error { return e.DeployFlowMode(SharedFlowID, DeployNodes) },
		"a full deploy of a user": func(e *FlowEngine) error { return e.DeployFlow("f") },
	} {
		t.Run(name, func(t *testing.T) {
			e, sink, _ := sharedEngine(t)
			e.SetParameters(paramSet(t, text("BROKER", "one")))
			setShared(t, e, conn("c", "${BROKER}"), conn("d", "other"))
			require.NoError(t, e.Deploy(userFlow("f", "c")))
			require.NoError(t, e.Deploy(userFlow("g", "c")))
			require.NoError(t, e.Deploy(userFlow("h", "d")))
			assert.Equal(t, "one", ask(t, e, sink, "g")["conn"])

			e.SetParameters(paramSet(t, text("BROKER", "two")))
			assert.Equal(t, "one", ask(t, e, sink, "g")["conn"])
			assert.Equal(t, []Container{{ID: SharedFlowID}}, e.OutdatedFlows())
			require.NoError(t, e.DeployFlow("h"))
			assert.Equal(t, "one", ask(t, e, sink, "g")["conn"], "h has nothing to do with it")
			h := runtimeOf(e, "h").nodes()["u"]

			require.NoError(t, restart(e))
			assert.Equal(t, "two", ask(t, e, sink, "f")["conn"])
			assert.Equal(t, "two", ask(t, e, sink, "g")["conn"])
			assert.Same(t, h, runtimeOf(e, "h").nodes()["u"])
			assert.Empty(t, e.OutdatedFlows())
		})
	}
}

func TestParameterUses(t *testing.T) {
	e, _ := deviceEngine(t)
	e.SetParameters(paramSet(t, text("HOST", "x"), text("IDLE", "y")))
	f := deviceFlow("a", map[string]any{"host": "${HOST}", "port": "${PORT}"})
	f.Nodes["b"] = device("b", map[string]any{"host": "${HOST}", "note": "env.get('SOFT')", "own": "${OWN}", "flow": "${GR_FLOW}", "nr": "${NR_FLOW_ID}"})
	f.Nodes["off"] = device("off", map[string]any{"host": "${OFF}"})
	f.Nodes["off"].Disabled = true
	f.Config.Environment = map[string]string{"OWN": "1"}
	require.NoError(t, e.AddFlow(f))
	in := func(nodes int) []ContainerUse {
		return []ContainerUse{{Container: Container{ID: "a", Name: "a"}, Nodes: nodes}}
	}
	assert.Equal(t, []ParameterUse{
		{Name: "GR_FLOW", In: in(1), Missing: true},
		{Name: "HOST", In: in(2)},
		{Name: "PORT", In: in(1), Missing: true},
	}, e.ParameterUses())
}
