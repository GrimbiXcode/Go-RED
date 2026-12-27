package dto

// LibraryEntry is one entry of a library (GET /api/library/{kind}). Path
// is its name, with "/" between folders.
type LibraryEntry struct {
	Path string `json:"path"`
	// UpdatedAt is missing for an example.
	UpdatedAt string `json:"updatedAt,omitempty"`
	// Example marks a flow that comes with the program. It cannot be deleted;
	// an entry saved under the same path takes its place.
	Example bool `json:"example,omitempty"`
}

// LibraryItem is the content of a library entry: nodes and the connections
// between them (kind "flows"), or a text (kinds "functions" and
// "templates").
type LibraryItem struct {
	Nodes       []Node       `json:"nodes,omitempty"`
	Connections []Connection `json:"connections,omitempty"`
	Text        string       `json:"text,omitempty"`
}
