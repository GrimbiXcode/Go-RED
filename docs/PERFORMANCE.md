# Performance

Measured, not promised: the numbers below come from the benchmarks in
`internal/engine/bench_test.go`, which push messages through a real
`FlowEngine` running the real node implementations and count them at the
far end of the flow. Re-run them before repeating any throughput figure:

```bash
go test ./internal/engine -run '^$' -bench . -benchtime 20000x -count 3
```

## Results

Machine: 4 vCPU Intel Xeon @ 2.10 GHz, Linux amd64, Go 1.25, race detector
off, `-benchtime 20000x -count 3` (2026-12-07, after parity phase 1: the
rebuilt Function node).

| Benchmark | Flow | Result (per input message) |
|---|---|---|
| `BenchmarkFunctionChain` | source → function (JavaScript, `msg.count++`) → sink | 92 000 – 103 000 msg/s, ≈ 10 µs |
| `BenchmarkInjectFunctionDebug` | source → function → debug (debug sidebar ring buffer and events) | 86 000 – 91 000 msg/s, ≈ 11 µs |
| `BenchmarkSwitchFanout` | source → switch with three matching rules → three sinks | 91 000 – 113 000 msg/s in, i.e. ≈ 300 000 deliveries/s |
| `BenchmarkSplitJoin` | source → split (10 elements) → join → sink | 25 000 – 27 000 arrays/s, i.e. ≈ 260 000 part messages/s |

The same machine class varies by about ±10 % between runs (the switch
benchmark, whose code did not change, spans 91 000 – 113 000 here and
measured 101 000 – 104 000 in the phase 0 run). Run back to back on one
machine, the phase 0 Function node did 100 000 – 105 000 msg/s in
`BenchmarkFunctionChain`, the rebuilt one 92 000 – 103 000. The difference
is what the new node does per message: it copies the message into native
JavaScript objects and back (so the code may mutate it freely and arrays
grow), registers an interrupt for cancellation and the timeout (the old node
could not stop an endless loop), and checks the result for a promise. A
first version that serialized runs through a channel instead of
`x/sync/semaphore` measured 62 000 – 81 000 under the benchmark's 1 024
concurrent executions.

Phase 0 (2026-12-07, 4 vCPU Xeon @ 2.30 GHz, message-passing node API and
precomputed wiring) measured 114 000 – 121 000, 111 000 – 123 000, 101 000 – 104 000 and
24 000 – 28 700. The run before it (2026-09-20, 4 vCPU Xeon @ 2.80 GHz,
path-based routing) measured 87 000 – 93 000, 78 000 – 82 000, 60 000 –
62 000 and 22 500 – 23 500. Routing over precomputed wires instead of
scanning every connection per message, and no longer copying a growing
`path` per hop, account for most of that gain; the fan-out case gains most
because each extra target is one queue operation.

The JavaScript function node (goja) accounts for most of the cost wherever
it appears; a flow of plain Go nodes moves several hundred thousand
messages per second per core. The old README claim of "> 100,000
messages/second" is therefore true for simple Go-node flows and false for
flows with a function node on one core; the table is what to quote.

## JSONata

`internal/jsonata` runs the reference JSONata implementation (npm
`jsonata` 2.3.3) in goja. Measured with

```bash
go test ./internal/jsonata -run '^$' -bench . -benchtime 2000x
```

on the machine above (2026-12-16), per evaluation against a small message:

| Expression | Result |
|---|---|
| `payload.temp` (plain path, resolved in Go without a runtime) | ≈ 18 ns |
| `payload.temp * 2` | ≈ 140 µs |
| `$sum(payload.items.price)` | ≈ 240 µs |
| `$uppercase(payload.name) & "!"` | ≈ 210 µs |
| `payload.items[price > 10].{"n": name}` | ≈ 610 µs |
| a new runtime with the library loaded (`BenchmarkNewVM`) | ≈ 3 ms |

So a node that evaluates a JSONata expression per message manages a few
thousand messages per second per core, an order of magnitude below the
Function node: the library is an interpreter written in JavaScript that
evaluates asynchronously, interpreted again by goja. The depth guard that
stops non-terminating recursion (entry and exit hooks on every evaluation
step) accounts for about a third of the figures above; without it the same
expressions measured 94, 157, 141 and 453 µs.

The choice against a Go port was made on coverage. Of 38 expressions taken
from Node-RED flows (paths, filters, the parent operator `%`, the `@` and
`#` bindings, `$eval`, date, number and string functions), the reference
implementation in goja evaluated 36 (37 once `btoa`/`atob` were supplied),
`github.com/xiatechs/jsonata-go` 1.8.8 30 and `github.com/blues/jsonata-go`
1.5.4 29. The ports are 50 to 100 times faster (1 – 5 µs for the four
expressions above) but fail on exactly the constructs that make existing
flows not portable. Loading the library per runtime is why evaluations
share a pool of runtimes instead of one per node.

## How the engine spends its time

Per delivery the engine does one queue send (a buffered channel per flow),
one goroutine start bounded by the flow's execution slots, one context with
timeout and the counters behind `/metrics` and `flow:metrics`. The targets of
a send are precomputed at deploy; the first target gets the message itself,
each further target a deep copy. Flows with a Catch or Complete node pay one
extra deep copy per execution (the message as it arrived, for those nodes).
There is no engine-wide worker pool and no lock per message on the hot path.

The benchmarks are closed-loop: the producer keeps at most 256 messages
outstanding, because the engine drops rather than blocks when a flow queue
(`-max-messages`, default 1000) overflows. Bursts larger than the queue lose
messages by design (`gored_messages_dropped_total` counts them); size the
queue and the concurrency cap (`-max-inflight`, or the flow's
`maxConcurrency`) for the burst you expect.

## Reading the numbers

- `msg/s` is input messages per second through the whole flow, measured
  wall-clock from the first inject to the last arrival; `ns/op` is the
  same figure per message.
- Nodes that wait inside `Receive` (http request, tcp request, exec) hold a
  goroutine and an execution slot for the time they wait, so throughput on
  such flows is bounded by `maxConcurrency / wait time`, not by the engine.
  Delay defers its messages (`registry.Defer`) and holds no slot.
- `go test -race` roughly halves every figure; CI runs the benchmarks for
  one iteration only, to catch breakage, not to measure.
