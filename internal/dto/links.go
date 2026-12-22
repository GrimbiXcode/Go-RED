package dto

import "github.com/GrimbiXcode/Go-RED/internal/engine"

// LinkTarget is a Link In node at the top level of a flow (GET
// /api/links): a Link Out or Link Call node of another flow targets it as
// "flowId:nodeId".
type LinkTarget struct {
	FlowID   string `json:"flowId"`
	FlowName string `json:"flowName"`
	NodeID   string `json:"nodeId"`
	Name     string `json:"name,omitempty"`
}

// LinkTargetsToWire converts the engine's link targets; never nil.
func LinkTargetsToWire(targets []engine.LinkTarget) []LinkTarget {
	out := make([]LinkTarget, len(targets))
	for i, t := range targets {
		out[i] = LinkTarget(t)
	}
	return out
}
