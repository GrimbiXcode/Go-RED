package flowmerge

import (
	"slices"
	"strings"
)

// Bounds of a comparison of two texts. Beyond them the part that differs
// counts as one change, which can only make a merge more careful.
const (
	maxEdits = 1000
	maxSteps = 20_000_000
)

// change replaces the lines [from, to) of the base by [newFrom, newTo).
type change struct{ from, to, newFrom, newTo int }

// Hunk is a part of a text that both sides changed: either Text, where the
// merge is clear, or the lines of both sides to choose from.
type Hunk struct {
	Text         string
	Conflict     bool
	Ours, Theirs string
}

// mergeLines is a three-way merge by lines; it fails if there is something
// to choose.
func mergeLines(base, ours, theirs string) (string, bool) {
	var out strings.Builder
	for _, h := range mergeHunks(base, ours, theirs) {
		if h.Conflict {
			return "", false
		}
		out.WriteString(h.Text)
	}
	return out.String(), true
}

// textHunks are the hunks of a conflict. Without a base every difference is
// something to choose.
func textHunks(b, o, t any) []Hunk {
	ours, hasOurs := o.(string)
	theirs, hasTheirs := t.(string)
	if !hasOurs || !hasTheirs {
		return nil
	}
	if base, ok := b.(string); ok {
		return mergeHunks(base, ours, theirs)
	}
	numbers := map[string]int{}
	lines, ids := splitLines(ours, numbers)
	others, otherIDs := splitLines(theirs, numbers)
	var out hunks
	at := 0
	for _, c := range diff(ids, otherIDs) {
		out.text(lines[at:c.from])
		out = append(out, Hunk{Conflict: true, Ours: strings.Join(lines[c.from:c.to], ""), Theirs: strings.Join(others[c.newFrom:c.newTo], "")})
		at = c.to
	}
	out.text(lines[at:])
	return out
}

type hunks []Hunk

func (h *hunks) text(lines []string) {
	text := strings.Join(lines, "")
	if text == "" {
		return
	}
	if n := len(*h); n > 0 && !(*h)[n-1].Conflict {
		(*h)[n-1].Text += text
		return
	}
	*h = append(*h, Hunk{Text: text})
}

// splitLines splits after line breaks; equal lines get equal numbers.
func splitLines(s string, numbers map[string]int) (lines []string, ids []int) {
	lines = strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	ids = make([]int, len(lines))
	for i, line := range lines {
		if _, ok := numbers[line]; !ok {
			numbers[line] = len(numbers)
		}
		ids[i] = numbers[line]
	}
	return lines, ids
}

// mergeHunks compares both sides with the base. Changes that overlap or
// touch are a conflict unless they are the same, as in Git.
func mergeHunks(base, ours, theirs string) []Hunk {
	numbers := map[string]int{}
	b, bIDs := splitLines(base, numbers)
	o, oIDs := splitLines(ours, numbers)
	t, tIDs := splitLines(theirs, numbers)
	a := cursor{lines: o, changes: diff(bIDs, oIDs)}
	c := cursor{lines: t, changes: diff(bIDs, tIDs)}

	var out hunks
	at := 0
	for a.more() || c.more() {
		from := len(b)
		for _, side := range []*cursor{&a, &c} {
			if side.more() {
				from = min(from, side.changes[0].from)
			}
		}
		to, aFrom, cFrom := from, from+a.shift, from+c.shift
		aChanged, cChanged := false, false
		for {
			if a.take(&to) {
				aChanged = true
			} else if c.take(&to) {
				cChanged = true
			} else {
				break
			}
		}
		oursPart, theirsPart := a.lines[aFrom:to+a.shift], c.lines[cFrom:to+c.shift]
		out.text(b[at:from])
		switch {
		case !aChanged:
			out.text(theirsPart)
		case cChanged && !slices.Equal(oursPart, theirsPart):
			out = append(out, Hunk{Conflict: true, Ours: strings.Join(oursPart, ""), Theirs: strings.Join(theirsPart, "")})
		default:
			out.text(oursPart)
		}
		at = to
	}
	out.text(b[at:])
	return out
}

// cursor walks through the changes of one side.
type cursor struct {
	lines   []string
	changes []change
	shift   int // from a line of the base to the same one here
}

func (c *cursor) more() bool { return len(c.changes) > 0 }

// take consumes the next change if it touches what ends at to.
func (c *cursor) take(to *int) bool {
	if !c.more() || c.changes[0].from > *to {
		return false
	}
	next := c.changes[0]
	c.changes = c.changes[1:]
	c.shift = next.newTo - next.to
	*to = max(*to, next.to)
	return true
}

// diff compares two texts by the numbers of their lines (Myers' algorithm).
func diff(a, b []int) []change {
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	endA, endB := len(a), len(b)
	for endA > start && endB > start && a[endA-1] == b[endB-1] {
		endA--
		endB--
	}
	if start == endA && start == endB {
		return nil
	}
	whole := []change{{start, endA, start, endB}}
	if start == endA || start == endB {
		return whole
	}
	removed, added, ok := edits(a[start:endA], b[start:endB])
	if !ok {
		return whole
	}
	var out []change
	for i, j := 0, 0; i < len(removed) || j < len(added); {
		from, newFrom := i, j
		for i < len(removed) && removed[i] {
			i++
		}
		for j < len(added) && added[j] {
			j++
		}
		if i > from || j > newFrom {
			out = append(out, change{start + from, start + i, start + newFrom, start + j})
			continue
		}
		i++
		j++
	}
	return out
}

// edits marks the lines to remove from a and to add from b; ok is false if
// that takes too long to find out.
func edits(a, b []int) (removed, added []bool, ok bool) {
	limit := min(len(a)+len(b), maxEdits)
	// reach[limit+1+k] is how far in a the best path on the diagonal k is.
	mid := limit + 1
	reach := make([]int32, 2*limit+3)
	var trace [][]int32 // reach[-d-1..d+1] before round d
	steps, found := 0, false
	for d := 0; d <= limit && !found; d++ {
		trace = append(trace, append([]int32(nil), reach[mid-d-1:mid+d+2]...))
		for k := -d; k <= d; k += 2 {
			x := int(reach[mid+k-1]) + 1
			if k == -d || k != d && reach[mid+k-1] < reach[mid+k+1] {
				x = int(reach[mid+k+1])
			}
			for steps++; x < len(a) && x-k < len(b) && a[x] == b[x-k]; steps++ {
				x++
			}
			reach[mid+k] = int32(x)
			if x >= len(a) && x-k >= len(b) {
				found = true
				break
			}
		}
		if steps > maxSteps {
			break
		}
	}
	if !found {
		return nil, nil, false
	}
	removed, added = make([]bool, len(a)), make([]bool, len(b))
	x, y := len(a), len(b)
	for d := len(trace) - 1; d > 0; d-- {
		before := trace[d]
		k := x - y
		down := k == -d || k != d && before[d+k] < before[d+k+2]
		if down {
			x = int(before[d+k+2])
			y = x - k - 1
			added[y] = true
		} else {
			x = int(before[d+k])
			y = x - k + 1
			removed[x] = true
		}
	}
	return removed, added, true
}
