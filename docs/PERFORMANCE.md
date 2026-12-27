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

Traces (2026-12-27, 4 vCPU, `-benchtime 40000x`, three runs back to back):
`BenchmarkFunctionChain` without a collector 78 000 – 83 000 msg/s, the same as
before there were traces (77 000 – 83 000); `BenchmarkFunctionChainTraced` with one
trace in a hundred 69 000 – 71 000, with all 53 000 – 58 000. In the last case the
exporter gave up a fifth to a quarter of the 160 000 steps a second.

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

### With the scheduler (2026-12-22)

Since a node's messages run in order and sources wait instead of losing
messages, `internal/engine/scheduler.go` replaces the dispatcher that started
one goroutine per message. Both versions back to back on one machine (4 vCPU,
Go 1.27, slower than the one above, so compare the columns, not the tables):

| Benchmark | Before | After |
|---|---|---|
| `BenchmarkFunctionChain` | 64 000 – 71 000 msg/s | 77 000 – 80 000 msg/s |
| `BenchmarkInjectFunctionDebug` | 56 000 – 60 000 msg/s | 76 000 – 79 000 msg/s |
| `BenchmarkSwitchFanout` | 72 000 – 83 000 msg/s | 73 000 – 77 000 msg/s |
| `BenchmarkSplitJoin` | 17 400 – 18 400 arrays/s | 21 200 – 21 700 arrays/s |

A node that calculates for long uses one core now, unless its order is set to
"at the same time" (`processing` `parallel`).

## Function node and large messages

The Function node copies a message into JavaScript on demand: a property
holding a large map, array or buffer (32 values or 4 KB and more) is
converted when the code first reads it. What the code never reads is copied
from Go to Go on the way out. The node alone, without an engine, with a
payload of 1000 rows of three fields (2026-12-22, 4 vCPU Xeon @ 2.30 GHz,
`-benchtime 0.4s -count 4`):

```bash
go test ./internal/nodes/function -run '^$' -bench Receive
```

| Code | Everything copied (before) | On demand |
|---|---|---|
| changes `msg.topic`, payload untouched | 2.1 ms | 0.35 ms |
| reads `msg.payload.status` next to the rows | 2.1 – 2.3 ms | 0.35 ms |
| sums up the rows, replaces the payload by the sum | 2.0 – 2.2 ms | 1.8 – 2.0 ms |
| changes every row | 2.6 – 3.1 ms | 2.8 – 3.1 ms |
| small message | 2.5 – 2.8 µs | 2.3 – 2.6 µs |

An array is converted as a whole, so code that reads one row of
`msg.payload` pays for all of them. Values from `flow.get` and `global.get`
are still converted right away, because the context store may share them.

## Extensions

Nodes in another process (`docs/EXTENSIONS.md`), small messages, source →
extension node → sink (2026-12-21, 4 vCPU, `-count 3`):

```bash
go test ./internal/extension -run '^$' -bench . -benchtime 20000x -count 3
```

| Extension | Many messages in flight | One at a time |
|---|---|---|
| Go | 65 000 – 72 000 msg/s | 115 – 132 µs per message |
| Node.js | 67 000 – 72 000 msg/s | 124 – 139 µs per message |

## JSONata

Seit Parity-Phase 4.1 ist `internal/jsonata` eine Go-Portierung der
JSONata-Referenzimplementierung (npm `jsonata` 2.3.3); die Referenz selbst
läuft nur noch in den Tests. Gemessen mit

```bash
go test ./internal/jsonata -run '^$' -bench . -benchtime 20000x -benchmem
```

auf 4 vCPU Intel Xeon @ 2,30 GHz, Go 1.25 (2026-12-16), je Auswertung gegen
eine kleine Nachricht; zum Vergleich die Werte der goja-Lösung (Phase 4,
gleicher Benchmark, Maschine wie oben):

| Ausdruck | Go-Engine (Phase 4.1) | Allokationen | goja (Phase 4) |
|---|---|---|---|
| `payload.temp` (einfacher Pfad, direkt aufgelöst) | ≈ 18 ns | 0 | ≈ 18 ns |
| `payload.temp * 2` | ≈ 0,8 µs | 13 | ≈ 140 µs |
| `$sum(payload.items.price)` | ≈ 1,3 µs | 25 | ≈ 240 µs |
| `$uppercase(payload.name) & "!"` | ≈ 1,1 µs | 23 | ≈ 210 µs |
| `payload.items[price > 10].{"n": name}` | ≈ 2,9 µs | 58 | ≈ 610 µs |

Das ist 170- bis 210-mal schneller: Ein Node, der je Nachricht einen
JSONata-Ausdruck auswertet, zahlt dafür wenige Mikrosekunden, deutlich
weniger als die Engine selbst je Zustellung (≈ 10 µs, siehe Results). Es gibt
keinen Laufzeit-Pool und keine Startkosten mehr; `BenchmarkNewVM` (≈ 3 ms)
misst jetzt das Laden der Referenz in goja für die Vergleichstests, nichts,
was der Server tut. Ein Ausdruck wird einmal kompiliert (`Cached` hält bis
zu 1024).

Die alten Werte der goja-Lösung (2026-12-16) bleiben zum Vergleich stehen:
Eine neue Laufzeit mit geladener Bibliothek brauchte ≈ 3 ms, deshalb teilten
sich die Auswertungen einen Pool; die Tiefengrenze (Hooks bei jedem
Auswertungsschritt) machte etwa ein Drittel der Zeiten in der Tabelle aus.
Die Wahl der Referenz gegen die Go-Ports in Phase 4 fiel wegen der Abdeckung
(von 38 Ausdrücken aus Node-RED-Flows wertete die Referenz 37 aus,
`github.com/xiatechs/jsonata-go` 30, `github.com/blues/jsonata-go` 29). Die
Portierung aus Phase 4.1 behält diese Abdeckung, besteht die offizielle
Testsuite der Referenz, stimmt mit ihr bei zufällig erzeugten Ausdrücken
überein und hat das Tempo der Ports.

## History of data points

`go test ./internal/timeline -run '^$' -bench .` (same kind of machine as
above: 4 cores, 2.8 GHz), a point with a value every 10 s:

| Benchmark | Result |
|---|---|
| record a value (`BenchmarkAdd`) | 22 to 30 ns, no allocation; the disk is written every 30 s by another goroutine |
| 24 hours in 300 buckets | 9 to 14 ms |
| 30 days in 300 buckets | 9 to 14 ms |

Both queries read about 8640 rows, however often the point is written.
Through the HTTP API of a running server 30 days took 12 to 15 ms. This has
not been measured on a Raspberry Pi; run the same command there.

A row takes about 47 bytes in the file (2.45 MB for 52 000 rows), so a number
kept for a year comes to roughly 6 MB, one kept for 30 days to 1.2 MB.

## How the engine spends its time

Per delivery the engine does two queue operations under the flow's scheduler
lock, one context with timeout and the counters behind `/metrics` and `flow:metrics`. The targets of
a send are precomputed at deploy; the first target gets the message itself,
each further target a deep copy. Flows with a Catch or Complete node pay one
extra deep copy per execution (the message as it arrived, for those nodes).
There is no engine-wide worker pool and no engine-wide lock on the hot path;
a worker goroutine goes on to the next message as long as one is ready.

The benchmarks are closed-loop: the producer keeps at most 256 messages
outstanding, because the editor's inject, which they use, is refused while
the flow is full (`-max-messages`, default 1000). Sources wait then, so a
burst larger than the queue takes longer but loses nothing, unless the flow
is set to lose messages (`gored_node_dropped_total` counts them).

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
