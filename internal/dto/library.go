package dto

// LibraryEntry is one entry of a library (GET /api/library/{kind}). Path
// is its name, with "/" between folders.
type LibraryEntry struct {
	Path      string `json:"path"`
	UpdatedAt string `json:"updatedAt"`
}

// LibraryItem is the content of a library entry: nodes and the connections
// between them (kind "flows"), or a text (kinds "functions" and
// "templates").
type LibraryItem struct {
	Nodes       []Node       `json:"nodes,omitempty"`
	Connections []Connection `json:"connections,omitempty"`
	Text        string       `json:"text,omitempty"`
}
