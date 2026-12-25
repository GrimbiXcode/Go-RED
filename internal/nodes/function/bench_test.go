package function

import (
	"context"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

type discard struct{}

func (discard) Send(int, registry.Msg) {}

// benchRows is a payload of 1000 rows, about what a database query or a CSV
// file yields.
func benchRows() []any {
	rows := make([]any, 1000)
	for i := range rows {
		rows[i] = map[string]any{"id": float64(i), "name": "sensor", "value": 21.5}
	}
	return rows
}

// BenchmarkReceive runs one message through the node, without an engine,
// for code that touches more or less of the message.
func BenchmarkReceive(b *testing.B) {
	rows := registry.Msg{"topic": "t", "payload": benchRows()}
	nested := registry.Msg{"topic": "t", "payload": map[string]any{"status": "ok", "rows": benchRows()}}
	for _, bc := range []struct {
		name, code string
		msg        registry.Msg
	}{
		{"small", "msg.count = 1; return msg;", registry.Msg{"topic": "t", "payload": 1.0}},
		{"rows/untouched", "msg.topic = 'x'; return msg;", rows},
		{"rows/nested-status", "msg.topic = msg.payload.status; return msg;", nested},
		{"rows/replaced", "let s = 0; for (const r of msg.payload) s += r.value; msg.payload = s; return msg;", rows},
		{"rows/changed", "for (const r of msg.payload) r.value *= 2; return msg;", rows},
		{"bytes-1MB/untouched", "msg.topic = 'x'; return msg;", registry.Msg{"payload": make([]byte, 1<<20)}},
		{"bytes-16/read", "msg.payload = msg.payload[3]; return msg;", registry.Msg{"payload": make([]byte, 16)}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			n := New()
			if err := n.SetConfig(map[string]any{"code": bc.code}); err != nil {
				b.Fatal(err)
			}
			defer n.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := n.Receive(context.Background(), bc.msg, discard{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
