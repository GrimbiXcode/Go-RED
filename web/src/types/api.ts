// Types of the REST client (utils/api.ts).
//
// All of them are generated from the Go backend (internal/dto) via
// `go generate ./internal/dto/...`; do not hand-describe their shape here.
export type { Flow, FlowSummary, FlowCreateRequest, FlowUpdateRequest, DeployResponse, NodeMetadata } from './generated';
