package flowmerge

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var errShape = errors.New("not a plain JSON value")

type merger struct {
	resolutions map[string]Resolution
	conflicts   []Conflict
	seen        map[string]bool // paths of conflicts, resolved or not
	// overruled has the nodes and groups which stay although one side
	// removed them, with that side: their wires stay too.
	overruled map[string]Side
	err       error
}

// mergeFunc merges one value; ours and theirs can be absent, base too.
type mergeFunc func(path string, b, o, t any) any

func (m *merger) fail(format string, args ...any) {
	if m.err == nil {
		m.err = fmt.Errorf(format, args...)
	}
}

var pointerEscape = strings.NewReplacer("~", "~0", "/", "~1")

func join(path, key string) string { return path + "/" + pointerEscape.Replace(key) }

// conflict returns what the resolution of c chooses, else ours.
func (m *merger) conflict(c Conflict, ours, theirs any) any {
	m.seen[c.Path] = true
	resolution, ok := m.resolutions[c.Path]
	if !ok {
		m.conflicts = append(m.conflicts, c)
		return ours
	}
	switch resolution.Use {
	case string(Ours):
		return ours
	case string(Theirs):
		return theirs
	case "custom":
		if c.Removed != "" {
			m.fail("%q was removed on one side: choose a side", c.Path)
			return ours
		}
		// Back and forth, for the types that the rest of the merge knows.
		data, err := json.Marshal(resolution.Value)
		if err == nil {
			var v any
			if v, err = decode(data); err == nil {
				return v
			}
		}
		m.fail("the resolution of %q: %w", c.Path, err)
	default:
		m.fail("unknown resolution %q of %q", resolution.Use, c.Path)
	}
	return ours
}

func (m *merger) valueConflict(path string, removed Side, b, o, t any) any {
	c := Conflict{Path: path, Removed: removed, Base: visible(b), Ours: visible(o), Theirs: visible(t)}
	if c.Text = isMultiline(b, o, t); c.Text {
		c.Hunks = textHunks(b, o, t)
	}
	return m.conflict(c, o, t)
}

func visible(v any) any {
	if v == absent {
		return nil
	}
	return v
}

// isMultiline says whether all values that are there are texts, and one has
// several lines.
func isMultiline(values ...any) bool {
	lines := false
	for _, v := range values {
		s, ok := v.(string)
		if !ok && v != nil && v != absent {
			return false
		}
		lines = lines || strings.Contains(s, "\n")
	}
	return lines
}

// unchanged settles a value that at most one side changed.
func unchanged(b, o, t any) (any, bool) {
	switch {
	case equal(o, t), equal(b, t):
		return o, true
	case equal(b, o):
		return t, true
	}
	return nil, false
}

// atom merges a value as one.
func (m *merger) atom(path string, b, o, t any) any {
	if v, ok := unchanged(b, o, t); ok {
		return v
	}
	if isMultiline(b, o, t) {
		base, _ := b.(string)
		ours, hasOurs := o.(string)
		theirs, hasTheirs := t.(string)
		if hasOurs && hasTheirs {
			if merged, ok := mergeLines(base, ours, theirs); ok {
				return merged
			}
		}
	}
	return m.valueConflict(path, "", b, o, t)
}

// layout merges what only says where something is: never a conflict.
func layout(_ string, b, o, t any) any {
	if v, ok := unchanged(b, o, t); ok {
		return v
	}
	return o
}

func fixed(v any) mergeFunc { return func(string, any, any, any) any { return v } }

// record merges objects per property: as special says, else as one value.
func (m *merger) record(special map[string]mergeFunc) mergeFunc {
	return func(path string, b, o, t any) any {
		if v, ok := unchanged(b, o, t); ok {
			return v
		}
		return m.properties(path, b, o, t, special)
	}
}

// properties is record without the shortcut, for objects whose parts have
// been merged elsewhere.
func (m *merger) properties(path string, b, o, t any, special map[string]mergeFunc) any {
	ours, oursOK := asObject(o)
	theirs, theirsOK := asObject(t)
	if !oursOK || !theirsOK {
		return m.atom(path, b, o, t)
	}
	base, _ := asObject(b)
	out := map[string]any{}
	for _, key := range union(ours, theirs) {
		merge := special[key]
		if merge == nil {
			merge = m.atom
		}
		if v := merge(join(path, key), get(base, key), get(ours, key), get(theirs, key)); v != absent {
			out[key] = v
		}
	}
	return out
}

func union[V any](a, b map[string]V) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(keys)
	return slices.Compact(keys)
}

// item merges an entry of a map or list. One side can have removed it:
// that conflicts with a change by the other, unless of moved properties.
func (m *merger) item(path string, b, o, t any, moved []string, merge mergeFunc) any {
	if v, ok := unchanged(b, o, t); ok {
		return v
	}
	removed, kept := Side(""), absent
	switch {
	case o == absent:
		removed, kept = Ours, t
	case t == absent:
		removed, kept = Theirs, o
	default:
		return merge(path, b, o, t)
	}
	if equal(without(b, moved), without(kept, moved)) {
		return absent
	}
	return m.valueConflict(path, removed, b, o, t)
}

// items merges a map by ID.
func (m *merger) items(path string, b, o, t any, moved []string, merge mergeFunc) map[string]any {
	base, _ := asObject(b)
	ours, _ := asObject(o)
	theirs, _ := asObject(t)
	out := map[string]any{}
	for _, id := range union(ours, theirs) {
		b, o, t := get(base, id), get(ours, id), get(theirs, id)
		v := m.item(join(path, id), b, o, t, moved, merge)
		if v == absent {
			continue
		}
		out[id] = v
		if b != absent && o == absent {
			m.overruled[id] = Ours
		} else if b != absent && t == absent {
			m.overruled[id] = Theirs
		}
	}
	return out
}

// keyed merges a list of objects by one of their properties.
func (m *merger) keyed(key string, merge mergeFunc) mergeFunc {
	return func(path string, b, o, t any) any {
		if v, ok := unchanged(b, o, t); ok {
			return v
		}
		oursOrder, ours, oursOK := indexList(o, key)
		theirsOrder, theirs, theirsOK := indexList(t, key)
		if !oursOK || !theirsOK {
			return m.atom(path, b, o, t)
		}
		baseOrder, base, _ := indexList(b, key)
		items := map[string]any{}
		for _, id := range union(ours, theirs) {
			if v := m.item(join(path, id), get(base, id), get(ours, id), get(theirs, id), nil, merge); v != absent {
				items[id] = v
			}
		}
		out := []any{}
		for _, id := range order(baseOrder, oursOrder, theirsOrder, func(id string) bool { return items[id] != nil }) {
			out = append(out, items[id])
		}
		return out
	}
}

// order merges the order of lists without duplicates: that of the side
// which changed it (ours, if both did), with what only the other one has
// behind its predecessor there. keep filters the result.
func order(base, ours, theirs []string, keep func(string) bool) []string {
	inBase, inOurs, inTheirs := set(base), set(ours), set(theirs)
	common := func(list []string) []string {
		return filter(list, func(id string) bool { return inBase[id] && inOurs[id] && inTheirs[id] })
	}
	first, second, inSecond := ours, theirs, inTheirs
	if was := common(base); slices.Equal(common(ours), was) && !slices.Equal(common(theirs), was) {
		first, second, inSecond = theirs, ours, inOurs
	}
	first, second = filter(first, keep), filter(second, keep)

	inFirst := set(first)
	behind := map[string][]string{} // additions of second by predecessor
	var pending []string            // additions of second still to place, first those at its start
	previous, started := "", false
	for _, id := range second {
		switch {
		case inFirst[id]:
			previous, started = id, true
		case started:
			behind[previous] = append(behind[previous], id)
		default:
			pending = append(pending, id)
		}
	}
	// Additions of both sides at one place: those of first come first.
	out := make([]string, 0, len(first)+len(second))
	for _, id := range first {
		if inSecond[id] {
			out = append(out, pending...)
			pending = behind[id]
		}
		out = append(out, id)
	}
	return append(out, pending...)
}

func set(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, id := range list {
		out[id] = true
	}
	return out
}

func filter(list []string, keep func(string) bool) []string {
	out := make([]string, 0, len(list))
	for _, id := range list {
		if keep(id) {
			out = append(out, id)
		}
	}
	return out
}

// namer finds free IDs, the same ones every time.
type namer struct {
	used map[string]bool
	last map[string]int
}

func (n *namer) fresh(id string) string {
	id = id[:min(len(id), 50)] // IDs have a maximal length
	for {
		n.last[id]++
		if free := fmt.Sprintf("%s-%d", id, n.last[id]+1); !n.used[free] {
			n.used[free] = true
			return free
		}
	}
}

// together keeps two properties that depend on each other from being mixed
// from both sides: then both come from the side chosen for either, and if
// neither was a conflict yet, lead is one.
func (m *merger) together(lead, other string, fit func(map[string]any) bool, merge mergeFunc) mergeFunc {
	return func(path string, b, o, t any) any {
		v := merge(path, b, o, t)
		merged, _ := v.(map[string]any)
		ours, _ := asObject(o)
		theirs, _ := asObject(t)
		if fit(merged) || !fit(ours) || !fit(theirs) {
			return v
		}
		at := join(path, lead)
		if !m.seen[at] && m.seen[join(path, other)] {
			at = join(path, other)
		} else if !m.seen[at] {
			base, _ := asObject(b)
			merged = with(merged, lead, m.valueConflict(at, "", get(base, lead), get(ours, lead), get(theirs, lead)))
		}
		from := ours
		switch m.resolutions[at].Use {
		case string(Theirs):
			from = theirs
		case "custom":
			if !fit(merged) {
				m.fail("the resolution of %q does not fit %s and %s", at, lead, other)
			}
			return merged
		}
		merged = maps.Clone(merged)
		for _, key := range []string{lead, other} {
			delete(merged, key)
			if v, ok := from[key]; ok {
				merged[key] = v
			}
		}
		return merged
	}
}
