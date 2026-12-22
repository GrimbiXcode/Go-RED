# internal/jsonata — JSONata in Go

A port of the reference JSONata implementation (npm `jsonata` 2.3.3, MIT,
`LICENSE.jsonata`) to Go. Users: `internal/typedvalue` (`Value.Resolve`,
`Evaluate`, `Validate` through `Cached`) and, through it, Switch, Change,
Inject, Join (reduce) and Sort. The public API is `Compile`, `MustCompile`,
`Cached`, `(*Expr).Eval`, `Bindings` and `*Error`; nothing else is exported.

## Files

| File | Contents (reference file it ports) |
|---|---|
| `jsonata.go` | public API, plain-path fast path, `Bindings` → variables (`$flowContext`, `$globalContext`, `$env`, `$clone`) |
| `engine.go` | `evaluate`: one evaluation (root frame, `$`, depth limit, panic → `*Error`) |
| `value.go` | value model (undefined = nil, `jnull`, `*array` with sequence flags, ordered `*object`), `norm` (caller data → values, lazily), `export` (values → `map[string]any`/`[]any`/`int64`/`float64`), JavaScript number text, JSON writer/reader |
| `parser.go` | tokenizer, Pratt parser, AST post-processing, tail-call thunks, parent slots (`parser.js`) |
| `eval.go` | evaluator: paths, tuple streams, filters, grouping, sort, transform, functions, partial application, trampoline (`jsonata.js`) |
| `functions.go` | built-in functions and their registration (`functions.js`, end of `jsonata.js`) |
| `format.go` | `$formatNumber`, decimal digit helpers (`functions.js`, `utils.js`) |
| `datetime.go` | `$formatInteger`, `$parseInteger`, `$fromMillis`, `$now`, `$toMillis` (`datetime.js`) |
| `signature.go` | function signatures and argument validation (`signature.js`) |
| `regex.go` | regex literals with `regexp2` in ECMAScript mode, matcher objects, UTF-16 offsets |
| `errors.go` | `Error`, message templates of the reference's error codes |
| `testsuite_test.go` | the official test suite (`testdata/test-suite`, see its README) — must stay fully green |
| `reference_test.go` | the reference in goja (`testdata/jsonata.min.js`), test code only |
| `compare_test.go` | random expressions, Go engine vs. reference |
| `jsonata_test.go`, `ctx_test.go`, `engine_test.go` | API, cancellation, regression tests and benchmarks |

## Rules

- Behave like the reference. When changing evaluation, read the matching
  function in jsonata-js 2.3.3 first and keep the port close to it (same
  structure, same names); `TestOfficialSuite` and
  `TestRandomExpressionsMatchTheReference` decide. Known deviations are listed
  in `docs/NODE_RED_PARITY_PLAN.md`, Phase 4.1.
- Exceptions become error results; an `*Error` is mutated in flight where the
  reference adds a position or token to a thrown error.
- Shared state must stay read-only: built-ins are global (`native.global`,
  call sites are passed as `callSite`, never stored on them); lambdas and other
  function values are per evaluation.
- Values walked recursively go through `tooDeep` so that a value containing
  itself fails instead of overflowing the stack.
- `goja` and `jsonata.min.js` stay out of the non-test build
  (`go list -deps ./internal/jsonata | grep goja` must be empty).
- Benchmarks: `go test ./internal/jsonata -run '^$' -bench . -benchtime 20000x -benchmem`;
  numbers in `docs/PERFORMANCE.md`.
