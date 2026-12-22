// Package flowmerge merges two versions of a project file (a flow, a
// subflow, a dashboard, the data points) by what they mean instead of by
// lines: nodes, single settings, wires, groups and tiles. It knows neither
// Git nor the engine.
package flowmerge

import (
	"cmp"
	"slices"
	"strings"
)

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
	// Hunks are the parts of such a text, with those to choose from. The
	// resolution is the whole text put together, as a custom value.
	Hunks []Hunk
	// Removed is the side that removed the item, if one did.
	Removed            Side
	Base, Ours, Theirs any
}

// Merge merges ours and theirs, which both come from base. A nil file does
// not exist; merged is nil when the result is that it does not either.
// Conflicts without a resolution (by Conflict.Path) are returned, and merged
// has our side there.
func Merge(kind Kind, base, ours, theirs []byte, resolutions map[string]Resolution) (merged []byte, conflicts []Conflict, err error) {
	b, o, t := parse(kind, base), parse(kind, ours), parse(kind, theirs)
	switch {
	case o.same(t), b.same(t):
		return ours, nil, nil
	case b.same(o):
		return theirs, nil, nil
	case ours == nil && b.sameButOrder(t), theirs == nil && b.sameButOrder(o):
		return nil, nil, nil
	}
	m := &merger{resolutions: resolutions, seen: map[string]bool{}, overruled: map[string]Side{}}
	if o.root != nil && t.root != nil {
		merged, err = encode(m.root(kind, asValue(b.root), o.root, t.root))
	} else {
		merged = m.file(kind, b, o, t)
	}
	if err = cmp.Or(m.err, err); err != nil {
		return nil, nil, err
	}
	slices.SortFunc(m.conflicts, func(a, b Conflict) int { return strings.Compare(a.Path, b.Path) })
	return merged, m.conflicts, nil
}

// file merges files as a whole: one was removed, or is not what its kind
// says.
func (m *merger) file(kind Kind, b, o, t file) []byte {
	c := Conflict{}
	switch {
	case o.data == nil:
		c.Removed = Ours
	case t.data == nil:
		c.Removed = Theirs
	}
	if b.isText() && o.isText() && t.isText() {
		if c.Removed == "" {
			merged, ok := mergeLines(string(b.data), string(o.data), string(t.data))
			// Lines that merge well can still leave broken JSON behind.
			if ok && (kind == Other || parse(kind, []byte(merged)).root != nil) {
				return []byte(merged)
			}
		}
		c.Base, c.Ours, c.Theirs = b.text(), o.text(), t.text()
		c.Text = isMultiline(c.Base, c.Ours, c.Theirs)
		if c.Text {
			c.Hunks = textHunks(c.Base, c.Ours, c.Theirs)
		}
	}
	switch chosen := m.conflict(c, o, t).(type) {
	case file:
		return chosen.data
	case string:
		if kind != Other && parse(kind, []byte(chosen)).root == nil {
			m.fail("the resolution is not a valid %s", kind)
		}
		return []byte(chosen)
	default:
		m.fail("the resolution of a whole file must be a text")
		return nil
	}
}
