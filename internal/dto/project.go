package dto

// ProjectVersion is a saved version of all flows and subflows (a commit).
type ProjectVersion struct {
	Hash string `json:"hash"`
	// Parent is the version before it; empty for the first.
	Parent  string `json:"parent,omitempty"`
	Message string `json:"message"`
	Author  string `json:"author"`
	Time    string `json:"time"`
}

// ProjectContent answers GET /api/project/versions/{version}: the flows and
// subflows of a version, or of the current drafts ("current", without
// Version). They hold neither secrets nor what is not part of a version
// (status, times, revision).
type ProjectContent struct {
	Version  *ProjectVersion `json:"version,omitempty"`
	Flows    []Flow          `json:"flows"`
	Subflows []Subflow       `json:"subflows"`
	// Dashboards have no revision here. Points are all definitions.
	Dashboards []Dashboard       `json:"dashboards"`
	Points     []PointDefinition `json:"points"`
}

// SaveVersionRequest is the body of POST /api/project/versions.
type SaveVersionRequest struct {
	Message string `json:"message"`
}

// RestoreRequest is the body of POST /api/project/restore: the flow or
// subflow to bring back as it was in a version.
type RestoreRequest struct {
	Version string `json:"version"`
	Kind    string `json:"kind"` // "flow", "subflow" or "dashboard"
	ID      string `json:"id"`
}
