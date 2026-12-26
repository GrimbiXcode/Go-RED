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

Further stores are separate types in this package next to `FlowStore`, each
with its own interface on the consumer side, its own entry in `DataDir` and
writes through `WriteFileAtomic`. They do not grow `engine.FlowStore`:

- `FileContextStorage` (`context.go`) implements `registry.ContextStorage`
  (the `localfilesystem` context module).
- `CredentialStore` (`credentials.go`) keeps node secrets encrypted;
  `CredentialFlowStore` (`credflowstore.go`) implements `engine.FlowStore`
  on top of `FlowStore` and `CredentialStore` and is what `cmd/go-red` hands
  the engine.

## Files

| File | Contents |
|---|---|
| `datadir.go` | `DataDir` (layout of the data directory: `Flows`, `Backups`, `Quarantine`, `Subflows`, `SubflowBackups`, `SubflowQuarantine`, `Library`, `Project`, `Points`, `Dashboards`, `Context`; `QuarantineFile`), `OpenDataDir`, `WriteFileAtomic` |
| `library.go` | `Library`, `NewLibrary`, `List`, `Get`, `Put`, `Delete`; path rules that keep every entry inside its folder |
| `docstore.go` | `docStore[T]`: path check, `save`/`write` (backup optional), `load`, `decode` (migrate + fill), `loadAll` with quarantine, `remove`, backup naming, rotation and pruning |
| `context.go` | `FileContextStorage`, `NewFileContextStorage`, `DefaultContextFlushInterval` |
| `credentials.go` | `CredentialStore`, `OpenCredentialStore`, `CredentialOptions`, `Credentials`, `ErrCredentialSecret` |
| `scrub.go` | `ScrubSecrets`: one-off removal of clear-text secrets from backups and quarantine |
| `parked.go` | `Park`, `Parked`, `Unpark`: secrets of nodes that another version of the project does not have |
| `credflowstore.go` | `CredentialFlowStore`, `NewCredentialFlowStore`, `CredentialSubflowStore` (secrets under `subflow:<id>`), `NewCredentialSubflowStore`, `SecretFields` |
| `deploystate.go` | `EncodeDeploy`, `DecodeDeploy` (with migrations), `DeploySecrets`, `SecretNames`; their secrets are under `deployed:<flowID>` |
| `parameters.go` | `ParameterStore`: `parameters.json` with a revision; secrets under `parameters:` in the credential store |
| `flowstore.go` | `Options`, `DefaultOptions`, `FlowStore`, `NewFlowStore`, `NewFlowStoreWithOptions`, `SaveFlow`, `LoadFlow`, `LoadAllFlows`, `DeleteFlow`, `Backups`, `ErrCorruptFlowFile`, `ErrSchemaVersionTooNew` |
| `subflowstore.go` | `SubflowStore`, `NewSubflowStore`, `SaveSubflow`, `LoadAllSubflows`, `DeleteSubflow` |
| `migrate.go` | `schemaVersionKey`, `currentSchemaVersion`, `CurrentSchemaVersion`, `migrations`, `migrateV1`–`migrateV6`, `migrate`, `Migrate` |
| `*_test.go` | tests (`backup_test.go` covers the docStore backups through `FlowStore`) |

## Layout on disk

```
<basePath>/
├── flows/<flowID>.json                    live flows
├── subflows/<id>.json                      live subflows
├── library/<kind>/<path>.json              library entries (flows, functions, templates)
├── project/                               Git repository with versions (internal/history)
├── points.json                             definitions of data points (internal/points)
├── audit.db                                who did what (internal/audit, 0600)
├── deploys.db                              what each deploy made run (internal/deploys, 0600)
├── parameters.json                         parameters of this server, without secrets (0600)
├── instance.json                           ID of this server (instance.go)
├── certificate/                            certificate and key this server shows to machines (internal/appcert, key 0600)
├── dashboards/<id>.json                    dashboards (internal/dashboard)
├── backups/<flowID>.<UTC stamp>.json      earlier versions, rotated by SaveFlow
├── backups/subflows/<id>.<UTC stamp>.json earlier subflow versions
├── quarantine/<flowID>.<UTC stamp>.json   files LoadAllFlows could not parse
├── quarantine/subflows/<id>.<UTC stamp>.json
├── credentials.json                        CredentialStore, encrypted (0600); flows by ID, subflows as subflow:<id>
├── .credential-secret                      generated key when no credentialSecret is set (0600)
├── .secrets-scrubbed                       ScrubSecrets has cleaned backups and quarantine
└── context/<store>/                        FileContextStorage (dirs 0700, files 0600)
    ├── global.json
    ├── flow/<flowID>.json                  subflow instances: "<flowID>/<instance>", encoded
    └── node/<flowID>/<nodeID>.json        IDs outside the flow ID alphabet: "~" + hex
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

- `currentSchemaVersion` is 7. Files without the key (or with 0) count as version 1.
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
- `migrateV5`: a `tls-config` with `certType: "pem"` moves its PEM key from
  `config.key` to the secret `config.keyPem` (an existing `keyPem` wins);
  `CredentialFlowStore` then moves it out of the file on load.
- `Migrate(raw)` runs the same chain for a Go-RED export at import
  (`cmd/go-red`, `decodeGoREDExport`); `CurrentSchemaVersion()` is stamped into
  exports. Migrations may only touch keys the flow file and the export share
  (`nodes[].type/config`, `connections[]`, `config`).
- To change the on-disk shape: bump `currentSchemaVersion`, add `migrations[old]`,
  add a test in the style of `migrate_v1_test.go`, and update the history comment in
  `migrate.go` and `docs/PROTOCOL.md` if the wire shape changes too.
- `currentSchemaVersion` and `migrations` are variables only so `migrate_test.go` can
  swap in a longer chain; production code never assigns them.

## Context files (`FileContextStorage`)

`NewFileContextStorage(dataDir, name, flushInterval)` (name: flow ID
alphabet; interval <= 0 means `DefaultContextFlushInterval`, 30 s). `Open`
loads a scope instance's file once and keeps it in memory; `Set`/`Get` deep-
copy values (`registry.CloneValue`), `Set`/`Delete` mark the instance dirty.
A ticker goroutine flushes dirty instances; `Flush` does it now, `Close`
stops the ticker and flushes (idempotent). One flush per instance at a time
(`writeMu`); a failed write marks it dirty again. An empty instance removes
its file, `Delete(scope, id)` removes values and file. Values JSON cannot
encode stay in memory only (warning); a broken file is logged and the
instance starts empty.

## Credentials

`OpenCredentialStore(dataDir, CredentialOptions{Secret})` returns the store
and whether a generated key is used. `credentials.json` is
`{"version": 1, "cipher": "aes-256-gcm", "data": base64(nonce || ciphertext)}`
over the JSON `flowID -> nodeID -> property -> value`; the key is SHA-256 of
`credentialSecret`, or of a random key created once in `.credential-secret`.
A secret that cannot decrypt the file falls back to the generated key and,
if that works, re-encrypts with the secret and removes the generated key;
otherwise `ErrCredentialSecret` and the file stays untouched. `SetFlow`
replaces a flow's secrets and writes at once (only when they changed), an
empty store removes the file.

`CredentialFlowStore` splits every property in `SecretFields(nodeType)` out
of a flow on `SaveFlow` (credentials first, then the stripped flow; a
`registry.SecretPlaceholder` keeps the stored value, empty values are
dropped) and merges them back on `LoadFlow`/`LoadAllFlows`. A loaded flow
file that still holds secrets in the clear (written before this store
existed) has them moved into the credential store and is rewritten without
them through `saveFlow(flow, false)`, without a backup, so no schema
migration is needed. `DeleteFlow` drops the flow's secrets too. A type that is
not registered at the moment cannot name its secrets: `Learn`
(`registry.LearnSecrets`) takes them from the credential store on loading.

`ScrubSecrets` (`scrub.go`) does the same once for `backups/`,
`quarantine/` and their `subflows/` parts, which the stores never load:
`cmd/go-red` calls it at startup; it migrates the raw JSON to the current
schema version (so `migrateV5`'s `keyPem` counts), moves a secret into the
credential store only where that holds none for the node yet (the ID comes
from the file name), rewrites the file atomically under its name and writes
`scrubVersion` into `.secrets-scrubbed` after a run without errors, so later
starts skip it until a build raises `scrubVersion` (do that whenever a
property becomes secret that files may already hold in the clear). Files
that are not JSON objects, or too new to migrate, are logged and left.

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
