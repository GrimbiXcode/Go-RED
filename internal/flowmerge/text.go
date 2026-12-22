package flowmerge

import "strings"

// Bounds of a comparison of two texts. Beyond them the part that differs
// counts as one change, which can only make a merge more careful.
const (
	maxEdits = 1000
	maxSteps = 20_000_000
)

// change replaces the lines [from, to) of the base by [newFrom, newTo).
type change struct{ from, to, newFrom, newTo int }

// mergeLines is a three-way merge by lines. Changes that overlap or touch
// make it fail unless they are the same, as in Git.
func mergeLines(base, ours, theirs string) (string, bool) {
	numbers := map[string]int{}
	split := func(s string) (lines []string, ids []int) {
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
	b, bIDs := split(base)
	o, oIDs := split(ours)
	t, tIDs := split(theirs)
	a := cursor{lines: o, changes: diff(bIDs, oIDs)}
	c := cursor{lines: t, changes: diff(bIDs, tIDs)}

	var out strings.Builder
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
		oursPart := strings.Join(a.lines[aFrom:to+a.shift], "")
		theirsPart := strings.Join(c.lines[cFrom:to+c.shift], "")
		if aChanged && cChanged && oursPart != theirsPart {
			return "", false
		}
		if !aChanged {
			oursPart = theirsPart
		}
		out.WriteString(strings.Join(b[at:from], ""))
		out.WriteString(oursPart)
		at = to
	}
	out.WriteString(strings.Join(b[at:], ""))
	return out.String(), true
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
