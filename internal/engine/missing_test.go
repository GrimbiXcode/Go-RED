package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestUnknownNodeTypeRunsAsPlaceholder(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink, after, done := &captureSinkNode{}, &captureSinkNode{}, &captureSinkNode{}
	register(t, reg, "pass", oneInOneOut, passthrough)
	registerSink(t, reg, "sink", sink)
	registerSink(t, reg, "after", after)
	registerSink(t, reg, "done", done)
	registerReal(t, reg, "complete")
	e := newTestEngine(reg)
	defer e.Stop()

	flow := newFlow("m", map[string]string{"in": "pass", "x": "ui_chart", "s": "sink", "a": "after", "c": "complete", "d": "done"},
		wire("in", "output", "x"), wire("in", "output", "s"), wire("x", "2", "a"), wire("c", "output", "d"))
	flow.Nodes["c"].Config = map[string]any{"scope": []any{"x"}}
	require.NoError(t, e.Deploy(flow))

	require.Eventually(t, func() bool { return e.GetNodeStatuses("m")["x"].Text == "unknown type: ui_chart" }, 2*time.Second, time.Millisecond)

	require.NoError(t, e.InjectMessage("m", "in", registry.Msg{"payload": 1}))
	require.NoError(t, e.InjectMessage("m", "in", registry.Msg{"payload": 2}))
	sink.waitFor(t, 2)
	require.Eventually(t, func() bool { return e.GetMetrics("m")["x"].Messages == 2 }, 2*time.Second, time.Millisecond)
	require.NoError(t, e.Undeploy("m")) // waits for running executions

	assert.Zero(t, after.receivedCount(), "nothing passes the placeholder")
	assert.Zero(t, done.receivedCount(), "dropping is not completing")
	log := e.GetDebugLog("m")
	require.Len(t, log, 1, "one warning, not one per message")
	assert.Equal(t, DebugLevelWarn, log[0].Level)
}

func TestBlockedNodeTypeRunsAsPlaceholder(t *testing.T) {
	reg := registry.NewNodeRegistry()
	sink, danger := &captureSinkNode{}, &captureSinkNode{}
	register(t, reg, "pass", oneInOneOut, passthrough)
	registerSink(t, reg, "sink", sink)
	registerSink(t, reg, "danger", danger)
	require.NoError(t, reg.Block("dang*"))
	e := newTestEngine(reg)
	defer e.Stop()

	require.NoError(t, e.Deploy(newFlow("m", map[string]string{"in": "pass", "x": "danger", "s": "sink"},
		wire("in", "output", "x"), wire("in", "output", "s"))))
	require.Eventually(t, func() bool { return e.GetNodeStatuses("m")["x"].Text == "blocked on the server" }, 2*time.Second, time.Millisecond)
	require.NoError(t, e.InjectMessage("m", "in", registry.Msg{"payload": 1}))
	sink.waitFor(t, 1)
	require.NoError(t, e.InjectMessage("m", "x", registry.Msg{"payload": 1}))
	require.NoError(t, e.Undeploy("m"))
	assert.Zero(t, danger.receivedCount())
}

func TestNodeOfAPackThisBuildLacks(t *testing.T) {
	reg := registry.NewNodeRegistry()
	reg.SetAbsent(map[string]registry.AbsentType{"sql query": {Pack: "sql"}})
	e := newTestEngine(reg)
	defer e.Stop()
	require.NoError(t, e.Deploy(newFlow("m", map[string]string{"x": "sql query"})))
	require.Eventually(t, func() bool { return e.GetNodeStatuses("m")["x"].Text == "not in this build: sql query" }, 2*time.Second, time.Millisecond)
	require.NoError(t, e.InjectMessage("m", "x", registry.Msg{"payload": 1}))
	require.Eventually(t, func() bool { return len(e.GetDebugLog("m")) == 1 }, 2*time.Second, time.Millisecond)
	assert.Contains(t, fmt.Sprint(e.GetDebugLog("m")[0].Payload), "(pack sql)")
}
