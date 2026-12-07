// Flow types for the editor.
//
// The wire-format types are generated from the Go backend (see
// internal/dto) via `go generate ./internal/dto/...`; do not hand-describe
// their shape here. `FlowNode` and `NodeConnection` are the established
// editor names for the generated `Node` and `Connection`.
export type { Connection as NodeConnection, Flow, Node as FlowNode } from './generated';

import type { NodeMetadata } from './generated';

/** Node type name to its metadata, as `FlowCanvas` looks it up per node. */
export type NodeRegistry = Record<string, NodeMetadata>;
