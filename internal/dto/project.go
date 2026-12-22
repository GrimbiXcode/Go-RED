package dto

// ProjectVersion is a saved version of all flows and subflows (a commit).
type ProjectVersion struct {
	Hash string `json:"hash"`
	// Parent is the version before it; empty for the first.
	Parent string `json:"parent,omitempty"`
	// Merged is the version that was merged into Parent, if any.
	Merged  string `json:"merged,omitempty"`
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
	// Files are the only ones to save, such as "flows/<id>.json"; all when
	// it is missing.
	Files []string `json:"files,omitempty"`
}

// ProjectStatus answers GET /api/project: where the project stands.
type ProjectStatus struct {
	Branch string `json:"branch"`
	// Head is the newest version of the branch, empty before the first.
	Head string `json:"head"`
	// Changes counts the files (flows, subflows, dashboards, the data
	// points) that differ from Head.
	Changes  int             `json:"changes"`
	Branches []ProjectBranch `json:"branches"`
	Remote   *ProjectRemote  `json:"remote,omitempty"`
}

// ProjectBranch is a branch, here or only on the remote repository.
type ProjectBranch struct {
	Name string `json:"name"`
	Head string `json:"head"`
	// RemoteOnly says that switching to it creates it here.
	RemoteOnly bool `json:"remoteOnly,omitempty"`
}

// ProjectRemote is the repository the project is synchronized with, as the
// last fetch saw it.
type ProjectRemote struct {
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	HasToken bool   `json:"hasToken"`
	// Head is the newest version of the current branch over there; empty
	// when it does not have the branch.
	Head string `json:"head,omitempty"`
	// Ahead counts the versions only this server has, Behind those only
	// the remote has.
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
	// FetchedAt is empty before the first fetch since the server started.
	FetchedAt string `json:"fetchedAt,omitempty"`
}

// ProjectRemoteRequest is the body of PUT /api/project/remote. Without
// Token the stored one is kept while the host stays the same.
type ProjectRemoteRequest struct {
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Token    string `json:"token,omitempty"`
}

// ProjectBranchRequest is the body of POST /api/project/branches (From:
// the version to start at, the current one when empty) and of
// POST /api/project/switch (Name only).
type ProjectBranchRequest struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
}

// ProjectMergeRequest is the body of POST /api/project/merge. Kind is
//   - "merge": bring everything of Version (a branch's head) in,
//   - "revert": undo what Version changed,
//   - "pick": repeat what Version changed,
//   - "reset": make everything what it was in Version, as a new version.
type ProjectMergeRequest struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	// Head is the head the client looked at; another one is a 409.
	Head string `json:"head"`
	// Preview changes nothing and only says what would happen.
	Preview bool   `json:"preview,omitempty"`
	Message string `json:"message,omitempty"`
	// Resolutions settle conflicts, by their key.
	Resolutions map[string]ProjectResolution `json:"resolutions,omitempty"`
}

// ProjectResolution settles a conflict. Use is "ours", "theirs" or
// "custom" with Value.
type ProjectResolution struct {
	Use   string `json:"use"`
	Value any    `json:"value,omitempty"`
}

// ProjectMergeResult answers POST /api/project/merge. Without Version
// nothing happened: it was a preview, there are open conflicts, or there is
// nothing to do (UpToDate).
type ProjectMergeResult struct {
	UpToDate bool `json:"upToDate,omitempty"`
	// Conflicts are the ones without a resolution. After has "ours" there.
	Conflicts []ProjectConflict `json:"conflicts"`
	Before    ProjectContent    `json:"before"`
	After     ProjectContent    `json:"after"`
	Version   *ProjectVersion   `json:"version,omitempty"`
}

// ProjectConflict is something both sides changed differently.
type ProjectConflict struct {
	Key string `json:"key"`
	// Kind is "flow", "subflow", "dashboard", "points" or "file" (any other
	// file of the repository); ID and Name say which one.
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Item is the node, group, tile, section or point it is about: ItemKind
	// says which, ItemID is its ID and ItemName its name. Empty: the flow
	// (dashboard, ...) itself.
	ItemKind string `json:"itemKind,omitempty"`
	ItemID   string `json:"itemId,omitempty"`
	ItemName string `json:"itemName,omitempty"`
	NodeType string `json:"nodeType,omitempty"`
	// Property is the setting; empty when the whole item is concerned
	// because one side removed it.
	Property string `json:"property,omitempty"`
	// Text says that all values are text of several lines.
	Text bool `json:"text,omitempty"`
	// Hunks are the parts of such a text. Put together with one or both
	// sides where there is a conflict, they are the custom resolution.
	Hunks []ProjectHunk `json:"hunks,omitempty"`
	// Removed is the side that removed the item: "ours" or "theirs".
	Removed string `json:"removed,omitempty"`
	Base    any    `json:"base,omitempty"`
	Ours    any    `json:"ours,omitempty"`
	Theirs  any    `json:"theirs,omitempty"`
}

// ProjectHunk is a part of a merged text: Text, or the lines of both sides
// where they changed the same place.
type ProjectHunk struct {
	Text     string `json:"text,omitempty"`
	Conflict bool   `json:"conflict,omitempty"`
	Ours     string `json:"ours,omitempty"`
	Theirs   string `json:"theirs,omitempty"`
}

// RestoreRequest is the body of POST /api/project/restore: the flow or
// subflow to bring back as it was in a version.
type RestoreRequest struct {
	Version string `json:"version"`
	Kind    string `json:"kind"` // "flow", "subflow" or "dashboard"
	ID      string `json:"id"`
}
