# internal/state — persistence

`state` owns everything the server keeps on disk. Today that is two stores,
`FlowStore` (implements `engine.FlowStore`) and `SubflowStore` (implements
`engine.SubflowStore`), both defined in `internal/engine/engine.go` and both
thin wrappers around the generic `docStore[T]` in `docstore.go`, which holds
saving, loading, migration, backups and quarantine once for every kind of
document. It imports `internal/engine` for `engine.Flow`, `engine.Subflow`,
the not-found sentinels and `engine.ValidateFlowID`; nothing in `engine`
imports it back. The engine's tests use their own in-memory store.

```go
type FlowStore interface {             // engine package
    SaveFlow(flow *Flow) error
    LoadFlow(flowID string) (*Flow, error)
    LoadAllFlows() ([]*Flow, error)
    DeleteFlow(flowID string) error
}

type SubflowStore interface {          // engine package
    SaveSubflow(sf *Subflow) error
    LoadAllSubflows() ([]*Subflow, error)
    DeleteSubflow(id string) error
}
```

Further stores (encrypted credentials, persistent context; parity plan phase
3) are separate types in this package next to `FlowStore`, each with its own
interface on the consumer side (the engine's `EngineConfig.NewContext` for
context), its own entry in `DataDir` and writes through `WriteFileAtomic`.
They do not grow `engine.FlowStore`.

## Files

| File | Contents |
|---|---|
| `datadir.go` | `DataDir` (layout of the data directory: `Flows`, `Backups`, `Quarantine`, `Subflows`, `SubflowBackups`, `SubflowQuarantine`; reserved names for later stores), `OpenDataDir`, `WriteFileAtomic` |
| `docstore.go` | `docStore[T]`: path check, `save`, `load`, `decode` (migrate + fill), `loadAll` with quarantine, `remove`, backup naming, rotation and pruning |
| `flowstore.go` | `Options`, `DefaultOptions`, `FlowStore`, `NewFlowStore`, `NewFlowStoreWithOptions`, `SaveFlow`, `LoadFlow`, `LoadAllFlows`, `DeleteFlow`, `Backups`, `ErrCorruptFlowFile`, `ErrSchemaVersionTooNew` |
| `subflowstore.go` | `SubflowStore`, `NewSubflowStore`, `SaveSubflow`, `LoadAllSubflows`, `DeleteSubflow` |
| `migrate.go` | `schemaVersionKey`, `currentSchemaVersion`, `CurrentSchemaVersion`, `migrations`, `migrateV1`–`migrateV4`, `migrate`, `Migrate` |
| `*_test.go` | tests (`backup_test.go` covers the docStore backups through `FlowStore`) |

## Layout on disk

```
<basePath>/
├── flows/<flowID>.json                    live flows
├── subflows/<id>.json                      live subflows
├── backups/<flowID>.<UTC stamp>.json      earlier versions, rotated by SaveFlow
├── backups/subflows/<id>.<UTC stamp>.json earlier subflow versions
├── quarantine/<flowID>.<UTC stamp>.json   files LoadAllFlows could not parse
└── quarantine/subflows/<id>.<UTC stamp>.json
```

`<basePath>` is `cmd/go-red`'s `DataDir` (`-data-dir`, `GORED_DATA_DIR`, default `data`).
`fileTimeLayout` (`20060102T150405Z`) is fixed width, so names sort chronologically.
Flow IDs pass `engine.ValidateFlowID` in `flowPath`, so an ID can never escape the
directory and never contains a dot (which makes `<flowID>.` an unambiguous backup
prefix).

Subflow IDs follow the same rule. A subflow file is the `engine.Subflow`
JSON object plus `schemaVersion` (`subflowFile`); it shares the version
number and the migration chain with flow files.

A flow file is the `engine.Flow` JSON object with one extra top-level key,
`schemaVersion` (`flowFile` struct). It is the internal representation, not the wire
format of `internal/dto`: `time.Duration` fields are raw nanoseconds, `status` is the
engine enum. Do not hand-describe or hand-edit it as if it were the REST shape.

## Constructors and options

- `NewFlowStore(basePath)` = `NewFlowStoreWithOptions(basePath, DefaultOptions())`.
  Both open the `DataDir` and create `flows/` with `MkdirAll`; a missing directory is
  not an error, a path blocked by a file is.
- `Options{BackupKeep int, BackupMinInterval time.Duration}`; defaults 5 and 10 min.
  `BackupKeep` 0 disables backups; negative values count as 0. `cmd/go-red` fills them
  from `-backup-keep`/`-backup-interval` (`GORED_BACKUP_KEEP`, `GORED_BACKUP_INTERVAL`).
- `FlowStore.now` is the clock for backup and quarantine names; tests replace it.

## Behaviour

**SaveFlow** (write lock): marshal `flowFile{SchemaVersion: currentSchemaVersion,
Flow}` with indentation, back up the existing file (`backupLocked`), then
`WriteFileAtomic(path, data, 0o644)`: temp file in the same directory, `Sync`, chmod, `Rename` over
the target. A crash mid-write never leaves a truncated flow. A failed backup is logged
and does not stop the save.

**Backups** (`docstore.go`): skipped when there is no previous file, when `BackupKeep <= 0`,
or when the newest backup is younger than `BackupMinInterval` (SaveFlow runs on every
autosave, so without the interval a burst of keystrokes would rotate every useful backup
out). After writing, the oldest backups beyond `BackupKeep` are removed.
`Backups(flowID)` lists a flow's backups oldest first; no backups is an empty list, not
an error. `DeleteFlow` keeps backups so a deletion can be undone by hand.

**LoadFlow** (read lock): missing file → `engine.ErrFlowNotFound`; not valid JSON or not
an object → `ErrCorruptFlowFile` (file left in place); newer `schemaVersion` than this
build → `ErrSchemaVersionTooNew` (file left untouched, so a downgrade loses nothing).
Older versions are migrated in memory; the file is rewritten on the next `SaveFlow`.
`decodeFlowFile` decodes with `UseNumber`, runs `migrate`, re-encodes, then unmarshals
into `engine.Flow`; a missing `id` is filled from the file name and a nil `nodes` map is
initialised.

**LoadAllFlows**: every `*.json` in `flows/` (dot-files skipped). One bad file never
takes the others down: corrupt files are moved to `quarantine/` and logged, too-new
files are logged and skipped, other read errors are logged and skipped. The return
value only errors when the directory cannot be read.

All errors from this package are wrapped with `%w`, so callers use `errors.Is`.

## Schema versions and migrations

- `currentSchemaVersion` is 5. Files without the key (or with 0) count as version 1.
- `migrations` maps version `v` to the function that upgrades a raw
  `map[string]any` in place from `v` to `v+1`; `migrate` runs the chain from the file's
  version to the current one and stamps the new version.
- `migrateV1`: version 1 files carry the never-enforced placeholder
  `config.maxConcurrency: 100`; it becomes 0 ("engine default"). Any other value stays.
- `migrateV2`: drops the never-read `version`, `config.timeout` and
  `config.retryPolicy`.
- `migrateV3`: Function nodes get numbered ports: wires from their port `output`
  (or an empty port) move to `"0"`; a missing `config.useMsg` is written as `false`
  (it used to mean the legacy mode, now `true` is the default).
- `migrateV4`: no-op. Version 5 adds `groups` to flows and the subflow
  files; older files simply have neither.
- `Migrate(raw)` runs the same chain for a Go-RED export at import
  (`cmd/go-red`, `decodeGoREDExport`); `CurrentSchemaVersion()` is stamped into
  exports. Migrations may only touch keys the flow file and the export share
  (`nodes[].type/config`, `connections[]`, `config`).
- To change the on-disk shape: bump `currentSchemaVersion`, add `migrations[old]`,
  add a test in the style of `migrate_v1_test.go`, and update the history comment in
  `migrate.go` and `docs/PROTOCOL.md` if the wire shape changes too.
- `currentSchemaVersion` and `migrations` are variables only so `migrate_test.go` can
  swap in a longer chain; production code never assigns them.

## Locking

One `sync.RWMutex` per store (in `docStore`): save and remove take the write
lock, load, loadAll and backupList the read lock. `*Locked` helpers
(`loadLocked`, `backupLocked`, `listBackupsLocked`) assume the caller holds it.
The engine additionally calls `SaveFlow` under its own `e.mu`, so the flow it hands in
is stable during serialization.

## Testing patterns

- `t.TempDir()` (or `os.MkdirTemp` + `RemoveAll`) per test; never the server's real
  data directory.
- `newBackupTestManager` installs a `fakeClock` on `manager.now` and advances it instead
  of sleeping through `BackupMinInterval`.
- `migrate_test.go` writes raw JSON files by hand (old versions, future versions,
  invalid `schemaVersion` values) and checks what `LoadFlow`/`LoadAllFlows` do with
  them; `TestFlowStoreQuarantine` covers the move to `quarantine/`.
- `TestFlowStoreConcurrentOperations` hammers save/load from goroutines; run
  with `go test -race ./internal/state/...`.
