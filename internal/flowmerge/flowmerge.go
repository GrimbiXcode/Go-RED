// Package flowmerge merges two versions of a project file (a flow, a
// subflow, a dashboard, the data points) by what they mean instead of by
// lines: nodes, single settings, wires, groups and tiles. It knows neither
// Git nor the engine.
package flowmerge

// Kind says what a file holds and so how it is merged.
type Kind string

// Kinds of files.
const (
	Flow      Kind = "flow"
	Subflow   Kind = "subflow"
	Dashboard Kind = "dashboard"
	Points    Kind = "points"
	// Other is any other file: the changed side wins, text is merged by lines.
	Other Kind = "file"
)

// Side is one of the two versions.
type Side string

// Sides.
const (
	Ours   Side = "ours"
	Theirs Side = "theirs"
)

// Resolution settles a conflict: one side, or Value when Use is "custom".
type Resolution struct {
	Use   string
	Value any
}

// Conflict is something both sides changed differently.
type Conflict struct {
	// Path identifies the conflict in its file, as a JSON pointer such as
	// /nodes/n1/config/func; entries of keyed lists go by their key. It is
	// empty for the whole file.
	Path string
	// Text says that Base, Ours and Theirs are texts of several lines.
	Text bool
	// Removed is the side that removed the item, if one did.
	Removed            Side
	Base, Ours, Theirs any
}

// Merge merges ours and theirs, which both come from base. A nil file does
// not exist; merged is nil when the result is that it does not either.
// Conflicts without a resolution (by Conflict.Path) are returned, and merged
// has our side there.
func Merge(kind Kind, base, ours, theirs []byte, resolutions map[string]Resolution) (merged []byte, conflicts []Conflict, err error) {
	panic("not implemented")
}
