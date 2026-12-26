package dto

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// FlowDeploy is a state of a flow that a deploy made run. Kind is "deploy",
// "rollback" (From is the deploy it went back to), "start" (what ran when the
// server began to keep this) or "draft": edits that never ran and that a
// rollback replaced.
type FlowDeploy struct {
	ID   int64  `json:"id"`
	Time string `json:"time"`
	// By is who deployed, empty if nobody had to sign in.
	By   string `json:"by,omitempty"`
	Kind string `json:"kind"`
	From int64  `json:"from,omitempty"`
	// Running marks what the flow runs with now.
	Running bool `json:"running,omitempty"`
	// Version is the version of the project with the same flow and subflows.
	Version *ProjectVersion `json:"version,omitempty"`
}

// DeployDependency is a subflow or a shared config node (Kind "subflow" or
// "shared") that a kept state has in another version than there is now.
type DeployDependency struct {
	// Key goes into RollbackRequest.Restore.
	Key  string `json:"key"`
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Missing means that it was deleted. A rollback always brings it back.
	Missing bool `json:"missing,omitempty"`
	// UsedBy are the names of the other flows that use it.
	UsedBy []string `json:"usedBy"`
}

// FlowDeployState answers GET /api/flows/{id}/deploys/{deploy}. Secrets are
// masked.
type FlowDeployState struct {
	Deploy       FlowDeploy         `json:"deploy"`
	Flow         Flow               `json:"flow"`
	Dependencies []DeployDependency `json:"dependencies"`
}

// RollbackRequest is the body of POST /api/flows/{id}/rollback. Mode is as for
// a deploy.
type RollbackRequest struct {
	Deploy int64  `json:"deploy"`
	Mode   string `json:"mode,omitempty"`
	// Restore are the keys of the dependencies to put back, too.
	Restore []string `json:"restore,omitempty"`
}

// DeployToWire converts a kept state's description.
func DeployToWire(e engine.DeployEntry) FlowDeploy {
	return FlowDeploy{ID: e.ID, Time: e.At.Format(time.RFC3339), By: e.By, Kind: string(e.Kind), From: e.From}
}

// DependenciesToWire converts dependencies; never nil.
func DependenciesToWire(deps []engine.Dependency) []DeployDependency {
	out := make([]DeployDependency, 0, len(deps))
	for _, d := range deps {
		kind := "shared"
		if d.Subflow {
			kind = "subflow"
		}
		out = append(out, DeployDependency{Key: d.Key(), Kind: kind, ID: d.ID, Name: d.Name, Missing: d.Missing, UsedBy: d.UsedBy})
	}
	return out
}
