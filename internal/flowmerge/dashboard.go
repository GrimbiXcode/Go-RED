package flowmerge

import "maps"

// board is the sections of a dashboard and where each tile is.
type board struct {
	order    []string
	sections map[string]any
	tiles    map[string]any
	lists    map[string][]string // tiles by section
	home     map[string]string   // section by tile
}

func indexBoard(v any) (board, bool) {
	out := board{tiles: map[string]any{}, lists: map[string][]string{}, home: map[string]string{}}
	var ok bool
	if out.order, out.sections, ok = indexList(v, "id"); !ok {
		return out, false
	}
	for _, id := range out.order {
		list, tiles, ok := indexList(out.sections[id].(map[string]any)["tiles"], "id")
		if !ok {
			return out, false
		}
		out.lists[id] = list
		for tile, content := range tiles {
			if out.tiles[tile] != nil || out.sections[tile] != nil {
				return out, false
			}
			out.tiles[tile], out.home[tile] = content, id
		}
	}
	return out, true
}

// sections merges a dashboard. Tiles are matched in the whole of it, so
// one that moved to another section still gets the changes of the other
// side.
func (m *merger) sections(path string, b, o, t any) any {
	base, _ := indexBoard(b)
	ours, _ := indexBoard(o)
	theirs, _ := indexBoard(t)

	home := map[string]string{}
	for _, id := range union(ours.tiles, theirs.tiles) {
		at, inOurs := ours.home[id]
		other, inTheirs := theirs.home[id]
		if before, inBase := base.home[id]; !inOurs || inTheirs && inBase && before == at {
			at = other
		}
		home[id] = at
	}

	kept, restored := map[string]bool{}, map[string]bool{}
	left := map[string]board{} // removed sections, with the side that removed them
	for _, id := range union(ours.sections, theirs.sections) {
		b, o, t := get(base.sections, id), get(ours.sections, id), get(theirs.sections, id)
		if b == absent || o != absent && t != absent {
			kept[id] = true
			continue
		}
		side, remover, keeper := Ours, ours, theirs
		if t == absent {
			side, remover, keeper = Theirs, theirs, ours
		}
		left[id] = remover
		if sectionChanged(id, base, keeper, remover, home) && m.valueConflict(join(path, id), side, b, o, t) != absent {
			kept[id], restored[id] = true, true
		}
	}

	tiles := map[string]any{}
	tile := m.together("custom", "point", customFits, m.record(nil))
	for _, id := range union(home, nil) {
		b, o, t := get(base.tiles, id), get(ours.tiles, id), get(theirs.tiles, id)
		at := home[id]
		if !kept[at] {
			// Gone with its section, unless the side that removed the
			// section has the tile elsewhere.
			at = left[at].home[id]
			home[id] = at
		}
		both := o != absent && t != absent
		if !both && !kept[at] {
			continue
		}
		// The path has the section of ours, not the one the tile ends up in:
		// settling the conflict of a section must not rename other conflicts.
		// For the same reason a tile of both sides is merged in any case.
		named, ok := ours.home[id]
		if !ok {
			named = theirs.home[id]
		}
		v := absent
		switch {
		case both || !restored[at]:
			v = m.item(join(join(join(path, named), "tiles"), id), b, o, t, nil, tile)
		case o == absent:
			v = t
		default:
			v = o
		}
		if v != absent && kept[at] {
			tiles[id] = v
		}
	}

	ids := namer{used: maps.Clone(kept), last: map[string]int{}}
	for id := range tiles {
		ids.used[id] = true
	}
	out := []any{}
	for _, id := range order(base.order, ours.order, theirs.order, func(id string) bool { return kept[id] }) {
		list := []any{}
		for _, tile := range order(base.lists[id], ours.lists[id], theirs.lists[id], func(tile string) bool { return tiles[tile] != nil && home[tile] == id }) {
			v := tiles[tile]
			if kept[tile] { // one side has a section of this name
				v = with(v.(map[string]any), "id", ids.fresh(tile))
			}
			list = append(list, v)
		}
		o, t := get(ours.sections, id), get(theirs.sections, id)
		switch {
		case o == absent:
			out = append(out, with(t.(map[string]any), "tiles", list))
		case t == absent:
			out = append(out, with(o.(map[string]any), "tiles", list))
		default:
			out = append(out, m.properties(join(path, id), get(base.sections, id), o, t, map[string]mergeFunc{"tiles": fixed(list)}))
		}
	}
	return out
}

// sectionChanged says whether removing a section loses something keeper
// did. What the remover has in another section is not lost.
func sectionChanged(id string, base, keeper, remover board, home map[string]string) bool {
	own := []string{"tiles"}
	if !equal(without(base.sections[id], own), without(keeper.sections[id], own)) {
		return true
	}
	for _, tile := range keeper.lists[id] {
		if remover.tiles[tile] != nil {
			if home[tile] == id {
				return true
			}
		} else if !equal(get(base.tiles, tile), keeper.tiles[tile]) {
			return true
		}
	}
	return false
}

// customFits: a tile shows a point or content of its own.
func customFits(tile map[string]any) bool {
	return (tile["custom"] == nil) == (text(tile["point"]) != "")
}
