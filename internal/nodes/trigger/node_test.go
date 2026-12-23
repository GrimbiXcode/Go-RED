package trigger

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"firstPayload":  map[string]interface{}{"type": "str", "value": "go"},
		"secondPayload": map[string]interface{}{"type": "bool", "value": "false"},
		"delayMs":       float64(500),
	}))
	assert.Equal(t, typedvalue.Value{Type: typedvalue.TypeString, Value: "go"}, n.FirstPayload)
	assert.Equal(t, typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"}, n.SecondPayload)
	assert.Equal(t, int64(500), n.DelayMs)
}

func TestNode_SetConfig_Defaults(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{}))
	assert.Equal(t, typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}, n.FirstPayload)
	assert.Equal(t, typedvalue.Value{}, n.SecondPayload)
	assert.Equal(t, int64(250), n.DelayMs)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{DelayMs: -1}).Validate())
	assert.NoError(t, (&Node{DelayMs: 0}).Validate())
}

func TestNode_Receive_FirstPayload(t *testing.T) {
	t.Run("default passthrough sends the original payload unchanged", func(t *testing.T) {
		n := &Node{FirstPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}}
		output, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": "hello", "topic": "t"})
		require.NoError(t, err)
		assert.Equal(t, "hello", output["payload"])
		assert.Equal(t, "t", output["topic"])
	})

	t.Run("a configured literal overrides the payload", func(t *testing.T) {
		n := &Node{FirstPayload: typedvalue.Value{Type: typedvalue.TypeString, Value: "fixed"}}
		output, err := nodetest.Single(t, context.Background(), n, registry.Msg{"payload": "original"})
		require.NoError(t, err)
		assert.Equal(t, "fixed", output["payload"])
	})
}

func TestNode_Receive_SecondPayload(t *testing.T) {
	t.Run("sends the second payload on the same output after the delay", func(t *testing.T) {
		n := &Node{
			FirstPayload:  typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"},
			SecondPayload: typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"},
			DelayMs:       10,
		}

		rec, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": "hello", "topic": "t"})
		require.NoError(t, err)
		first := rec.All()
		require.Len(t, first, 1, "only the immediate message is sent before the delay")
		assert.Equal(t, "hello", first[0].Msg["payload"], "the immediate send is unaffected by the scheduled second send")

		all := rec.WaitFor(t, 2, time.Second)
		assert.Equal(t, 0, all[1].Port, "the second message goes out the node's normal output")
		assert.Equal(t, false, all[1].Msg["payload"])
		assert.Equal(t, "t", all[1].Msg["topic"], "the second message carries the other properties of the trigger message")
		assert.Equal(t, "hello", all[0].Msg["payload"], "the second message does not share state with the first")
		require.NoError(t, n.Close())
	})

	t.Run("no second send is scheduled when SecondPayload is unconfigured", func(t *testing.T) {
		n := &Node{FirstPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}, DelayMs: 5}
		rec, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": "x"})
		require.NoError(t, err)

		time.Sleep(30 * time.Millisecond)
		assert.Equal(t, 1, rec.Len())
	})
}

func TestNode_Close_StopsPendingTimers(t *testing.T) {
	n := &Node{
		FirstPayload:  typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"},
		SecondPayload: typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"},
		DelayMs:       50,
	}

	rec, err := nodetest.Run(context.Background(), n, registry.Msg{})
	require.NoError(t, err)

	require.NoError(t, n.Close())

	time.Sleep(100 * time.Millisecond) // long enough for the (cancelled) timer to have fired
	assert.Equal(t, 1, rec.Len(), "Close should have stopped the pending timer before it fired")
}

func TestNode_Close_PreventsSchedulingNewTimers(t *testing.T) {
	n := &Node{FirstPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}, SecondPayload: typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"}, DelayMs: 5}
	require.NoError(t, n.Close())

	rec, err := nodetest.Run(context.Background(), n, registry.Msg{})
	require.NoError(t, err)

	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, 1, rec.Len(), "only the immediate message is sent after Close")
}

func TestNode_Receive_ConcurrentSchedulingIsSafe(t *testing.T) {
	n := &Node{FirstPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"}, SecondPayload: typedvalue.Value{Type: typedvalue.TypeBool, Value: "false"}, DelayMs: 20}
	rec := &nodetest.Recorder{}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = n.Receive(context.Background(), registry.Msg{}, rec)
		}()
	}
	wg.Wait()
	rec.WaitFor(t, 100, time.Second)
	require.NoError(t, n.Close())
}

func TestPayloadsTakenFromTheMessage(t *testing.T) {
	n := &Node{
		FirstPayload:  typedvalue.Value{Type: typedvalue.TypeMsg, Value: ""},
		SecondPayload: typedvalue.Value{Type: typedvalue.TypeMsg, Value: "payload"},
		DelayMs:       1,
	}
	rec, err := nodetest.Run(context.Background(), n, registry.Msg{"payload": map[string]any{"n": 1.0}})
	require.NoError(t, err)
	defer n.Close()
	all := rec.WaitFor(t, 2, time.Second)

	first := registry.CloneMsg(all[0].Msg) // endless if it contained itself
	assert.Equal(t, registry.Msg{"payload": map[string]any{"payload": map[string]any{"n": 1.0}}}, first)
	all[0].Msg["payload"].(map[string]any)["payload"].(map[string]any)["n"] = 2.0
	assert.Equal(t, registry.Msg{"payload": map[string]any{"n": 1.0}}, all[1].Msg, "the messages share nothing")
}
