// Package dto defines the canonical wire format shared between the Go
// backend and the TypeScript frontend for REST and WebSocket payloads.
//
// These types (plus internal/registry's NodeMetadata/Port/Property/Schema
// and cmd/go-red/websocket's WebSocketMessage/MessageType) are the single
// source of truth for the frontend/backend contract. web/src/types/generated.ts
// is generated from them via `go generate ./internal/dto/...` (see
// cmd/gentypes). Do not hand-describe this shape in TypeScript or in
// documentation — change it here and regenerate.
package dto

//go:generate go run ../../cmd/gentypes -out ../../web/src/types/generated.ts

// FlowStatus is the wire representation of a flow's lifecycle state.
type FlowStatus string

const (
	FlowStatusDraft   FlowStatus = "draft"
	FlowStatusRunning FlowStatus = "running"
	FlowStatusError   FlowStatus = "error"
)

// Position is a node's location on the flow editor canvas.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// NodeStatus is the small status indicator a node shows in the editor
// (Node-RED's node.status({fill, shape, text})). It is runtime state,
// pushed as node:status events and in flow:snapshot; it is not part of the
// flow definition.
type NodeStatus struct {
	// Fill is the indicator color: red, green, yellow, blue or grey.
	Fill string `json:"fill,omitempty"`
	// Shape is "dot" or "ring".
	Shape string `json:"shape,omitempty"`
	// Text is the short label next to the indicator.
	Text      string `json:"text,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// Node is the wire representation of a flow node (definition only; runtime
// status travels separately as NodeStatus events).
type Node struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
	// Description is the user's own note on this node instance (Markdown).
	Description string                 `json:"description,omitempty"`
	Position    Position               `json:"position"`
	Config      map[string]interface{} `json:"config"`
	Disabled    bool                   `json:"disabled"`
	// Processing is the order in which the node handles its messages: ""
	// (as they come, a node that waits lets others start), "ordered" (one
	// after the other), "topic" (one after the other per msg.topic) or
	// "parallel".
	Processing string `json:"processing,omitempty"`
}

// Connection is the wire representation of a connection between two nodes.
type Connection struct {
	ID         string `json:"id"`
	SourceNode string `json:"sourceNode"`
	SourcePort string `json:"sourcePort,omitempty"`
	TargetNode string `json:"targetNode"`
	TargetPort string `json:"targetPort,omitempty"`
}

// FlowConfig is the wire representation of a flow's configuration.
type FlowConfig struct {
	// MaxConcurrency bounds the flow's concurrent node executions; 0 means
	// the server default.
	MaxConcurrency int `json:"maxConcurrency"`
	// Environment holds the flow's environment variables (env typed
	// values and NodeRuntime.Env read them before the process environment).
	Environment map[string]string `json:"environment"`
	// Overflow is what happens to messages from outside while too many wait
	// in the flow: "" (their source waits) or "drop" (they are lost).
	Overflow string `json:"overflow,omitempty"`
	// KeepFailed says which failed messages are stored: "" (none),
	// "unhandled" (those no Catch node took) or "all".
	KeepFailed string `json:"keepFailed,omitempty"`
	// RunOnReserve keeps the flow running while another server of the standby
	// group is active.
	RunOnReserve bool `json:"runOnReserve,omitempty"`
}

// Flow is the canonical wire representation of a flow, used by every
// REST endpoint and WebSocket message that carries a full flow (GET/PUT/POST
// /api/flows, flow:get/flow:create/flow:update, export/import, state:sync).
type Flow struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Order       int             `json:"order,omitempty"`
	Nodes       map[string]Node `json:"nodes"`
	Connections []Connection    `json:"connections"`
	// Groups frame nodes on the canvas and give their members variables.
	Groups     map[string]Group `json:"groups,omitempty"`
	Status     FlowStatus       `json:"status"`
	Config     FlowConfig       `json:"config"`
	CreatedAt  string           `json:"createdAt"`
	UpdatedAt  string           `json:"updatedAt"`
	DeployedAt string           `json:"deployedAt,omitempty"`
	// Revision changes with every edit; send it back as baseRevision to
	// have PUT /api/flows/{id} refuse an update of a version changed since.
	Revision string `json:"revision,omitempty"`
}

// FlowSummary is the canonical wire representation of a flow listing entry,
// used by GET /api/flows and the WebSocket flow:list broadcast.
type FlowSummary struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Order       int        `json:"order,omitempty"`
	Status      FlowStatus `json:"status"`
	NodeCount   int        `json:"nodeCount"`
	CreatedAt   string     `json:"createdAt"`
	UpdatedAt   string     `json:"updatedAt"`
	DeployedAt  string     `json:"deployedAt,omitempty"`
}

// FlowCreateRequest is the request body for POST /api/flows and the
// flow:create WebSocket message.
type FlowCreateRequest struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Area puts the flow into an area. Whoever may only develop in some
	// needs one of them; the first is taken without it.
	Area string `json:"area,omitempty"`
}

// FlowUpdateRequest is the request body for PUT /api/flows/{id} and the
// flow:update WebSocket message. All fields are optional; only fields
// present in the request are applied (see ApplyTo).
type FlowUpdateRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	// Order moves the flow's tab; the editor sends it when tabs are reordered.
	Order       *int            `json:"order,omitempty"`
	Nodes       map[string]Node `json:"nodes,omitempty"`
	Connections []Connection    `json:"connections,omitempty"`
	// Groups replaces the flow's groups when present; {} removes them all.
	Groups map[string]Group `json:"groups,omitempty"`
	Config *FlowConfig      `json:"config,omitempty"`
	// BaseRevision is the revision the change was made on; when present
	// and not the current one, the update is refused with 409.
	BaseRevision *string `json:"baseRevision,omitempty"`
}

// FlowMergeRequest is the body of POST /api/flows/{id}/merge, for a save
// that was overtaken: Ours is the client's draft and Base the version it
// started from. The third version is the current one.
type FlowMergeRequest struct {
	Base Flow `json:"base"`
	Ours Flow `json:"ours"`
	// Resolutions settle conflicts, by their key.
	Resolutions map[string]ProjectResolution `json:"resolutions,omitempty"`
}

// FlowMergeResult answers POST /api/flows/{id}/merge. Nothing is saved:
// Merged, which has Ours where Conflicts are open, is to be saved on the
// revision of Current.
type FlowMergeResult struct {
	Merged    Flow              `json:"merged"`
	Current   Flow              `json:"current"`
	Conflicts []ProjectConflict `json:"conflicts"`
}

// SubflowMergeRequest is FlowMergeRequest for POST /api/subflows/{id}/merge.
type SubflowMergeRequest struct {
	Base        Subflow                      `json:"base"`
	Ours        Subflow                      `json:"ours"`
	Resolutions map[string]ProjectResolution `json:"resolutions,omitempty"`
}

// SubflowMergeResult is FlowMergeResult for subflows.
type SubflowMergeResult struct {
	Merged    Subflow           `json:"merged"`
	Current   Subflow           `json:"current"`
	Conflicts []ProjectConflict `json:"conflicts"`
}

// DeployResponse is the response body of POST /api/flows/{id}/deploy and
// POST /api/flows/{id}/undeploy: the flow's status after the operation.
type DeployResponse struct {
	FlowID     string     `json:"flowId"`
	Status     FlowStatus `json:"status"`
	UpdatedAt  string     `json:"updatedAt,omitempty"`
	DeployedAt string     `json:"deployedAt,omitempty"`
	Message    string     `json:"message,omitempty"`
}

// DeployRequest is the body of POST /api/deploy. Mode is "full" (restart
// every flow that is meant to run), "flows" (only those changed since
// their last deploy) or "nodes" (those flows, restarting only their
// modified nodes).
type DeployRequest struct {
	Mode string `json:"mode"`
}

// DeployAllResponse is the response of POST /api/deploy: one entry per
// flow deployed, a failed one with status "error" and a message.
type DeployAllResponse struct {
	Mode    string           `json:"mode"`
	Results []DeployResponse `json:"results"`
}

// ErrorResponse is the JSON body every REST error carries.
type ErrorResponse struct {
	Error string `json:"error"`
	// Code names errors the editor explains in its own words.
	Code string `json:"code,omitempty"`
}

// OnlyOrder reports whether the request moves the tab and changes nothing
// else.
func (r FlowUpdateRequest) OnlyOrder() bool {
	return r.Order != nil && r.Name == nil && r.Description == nil && r.Nodes == nil &&
		r.Connections == nil && r.Groups == nil && r.Config == nil
}
