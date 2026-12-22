# internal/flowmerge

Three-way merge of project files by meaning. Imports no other internal package.

- `flowmerge.go`: API, whole files. `value.go`: JSON, equality, `hasShape`.
  `merger.go`: conflicts, records, items by ID, keyed lists, `order`.
  `kinds.go`: flows, subflows, points. `dashboard.go`: tiles. `text.go`: diff3.
- A `mergeFunc` merges one property; without one a property is a single value
  (`atom`). A new part of a file that merges inside needs an entry in the map
  of its record, layout goes into the `*Layout` lists.
- `absent` is "not there", unlike null. A conflict over a property that one
  side dropped has nil there; `Removed` is only for items and whole files.
- Unchanged files are returned as they are; only a real merge is encoded, like
  `projectFile` in `cmd/go-red`, and cleaned of loose wires and members.
- `hasShape` guards the type assertions: files come from foreign repositories.
  A file without the shape is merged by lines, and only if the result has it.
- Dependent properties (`together`: control/kind, custom/point) come from one
  side when a mix would not be valid.
- If a removed node or group stays, so do its wires and memberships.
- Settling conflicts must not create new ones (`TestMergeProperties`): paths
  may not depend on resolutions.
- `go test ./internal/flowmerge -fuzz FuzzMerge -fuzzminimizetime 10x` after a change.
