package dto

// ExploreRequest is the body of POST /api/flows/{id}/nodes/{node}/explore: a
// question to the other side of a config node (registry.ExploreQuery). Config
// is what the form has right now; without it the draft counts.
type ExploreRequest struct {
	Kind   string         `json:"kind"`
	Parent string         `json:"parent,omitempty"`
	Config map[string]any `json:"config,omitempty"`
}
