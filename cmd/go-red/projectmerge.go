package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/flowmerge"
	"github.com/GrimbiXcode/Go-RED/internal/history"
)

// mergeKinds are the project's folders as flowmerge knows them.
var mergeKinds = map[string]flowmerge.Kind{
	projectFlows: flowmerge.Flow, projectSubflows: flowmerge.Subflow,
	projectDashboards: flowmerge.Dashboard, projectPoints: flowmerge.Points,
}

// projectMerge is the result of merging three versions.
type projectMerge struct {
	files     history.Snapshot
	others    history.Files
	otherData history.Snapshot
	conflicts []dto.ProjectConflict
}

// handleMerge answers POST /api/project/merge. Merge, revert, pick and reset
// are the same three-way merge with other versions in it.
func (s *server) handleMerge(w http.ResponseWriter, r *http.Request) {
	var request dto.ProjectMergeRequest
	if !s.decodeProject(w, r, &request) {
		return
	}
	message := strings.TrimSpace(sanitizeString(request.Message))
	if len(message) > projectMaxMessage {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a message has at most %d bytes", projectMaxMessage))
		return
	}
	if !slices.Contains([]string{"merge", "revert", "pick", "reset"}, request.Kind) {
		writeError(w, http.StatusBadRequest, "kind must be merge, revert, pick or reset")
		return
	}
	noteOf(r).about(request.Version, "")
	noteOf(r).detail("kind", request.Kind)
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	result, err := s.merge(request, message, authorOf(r))
	if err != nil {
		writeProjectError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) merge(request dto.ProjectMergeRequest, message, author string) (*dto.ProjectMergeResult, error) {
	version, err := s.project.Version(request.Version)
	if err != nil {
		return nil, err
	}
	status, ours, err := s.clean()
	if err != nil {
		return nil, err
	}
	if status.Head != request.Head {
		return nil, history.ErrMoved
	}

	title, _, _ := strings.Cut(version.Message, "\n")
	base, theirs, merged := "", version.Hash, ""
	switch request.Kind {
	case "merge":
		if base, err = s.project.Base(status.Head, version.Hash); err != nil {
			return nil, err
		}
		merged = version.Hash
		title = "Merge " + version.Hash[:7]
	case "revert":
		base, theirs = version.Hash, version.Parent
		title = fmt.Sprintf("Revert %q", title)
	case "pick":
		base = version.Parent
	case "reset":
		base = status.Head
		title = fmt.Sprintf("Reset to %q", title)
	}
	if message == "" {
		message = title
	}

	result := &dto.ProjectMergeResult{Conflicts: []dto.ProjectConflict{}, Before: readProject(ours)}
	if request.Kind == "merge" && base == version.Hash {
		result.UpToDate, result.After = true, result.Before
		return result, nil
	}
	m, err := s.mergeVersions(ours, base, status.Head, theirs, request.Resolutions)
	if err != nil {
		return nil, err
	}
	result.Conflicts, result.After = m.conflicts, readProject(m.files)
	if len(m.conflicts) > 0 {
		return result, nil
	}
	if request.Kind != "merge" && maps.EqualFunc(m.files, ours, bytes.Equal) && len(m.otherData) == 0 {
		head, err := s.project.Files(status.Head)
		if err != nil {
			return nil, err
		}
		if maps.Equal(m.others, others(s.project, head)) {
			result.UpToDate = true
			return result, nil
		}
	}
	if request.Preview {
		return result, nil
	}

	var made history.Version
	if request.Kind == "merge" && base == status.Head {
		// Nothing of our own: the branch just moves on.
		err = s.moveProject(ours, version.Hash, func() (err error) {
			made, err = s.project.Advance(version.Hash)
			return err
		})
	} else {
		made, err = s.commitMerge(ours, m, history.Save{Message: message, Author: author, Head: &status.Head, Merged: merged})
	}
	if err != nil {
		return nil, err
	}
	wire := versionToWire(made)
	result.Version = &wire
	return result, nil
}

func (s *server) commitMerge(before history.Snapshot, m *projectMerge, save history.Save) (history.Version, error) {
	if err := s.project.CheckFiles(m.others); err != nil {
		return history.Version{}, err
	}
	if err := s.applyProject(m.files); err != nil {
		return history.Version{}, err
	}
	var err error
	save.Others, save.OtherData = m.others, m.otherData
	// What the engine made of the files, so nothing is left to be saved.
	if save.Files, err = s.projectSnapshot(); err == nil {
		var made history.Version
		if made, err = s.project.Commit(save); err == nil {
			return made, nil
		}
	}
	return history.Version{}, joinUndo(err, s.applyProject(before))
}

func joinUndo(err, undo error) error {
	if undo != nil {
		return fmt.Errorf("%w (and the drafts could not be put back: %v)", err, undo)
	}
	return err
}

func others(repo *history.Repo, files history.Files) history.Files {
	out := history.Files{}
	for path, f := range files {
		if !repo.Owns(path) {
			out[path] = f
		}
	}
	return out
}

// mergeVersions merges file by file. ours are the drafts, which are the same
// as the version head.
func (s *server) mergeVersions(ours history.Snapshot, base, head, theirs string, resolutions map[string]dto.ProjectResolution) (*projectMerge, error) {
	m := &projectMerge{files: history.Snapshot{}, others: history.Files{}, otherData: history.Snapshot{}, conflicts: []dto.ProjectConflict{}}
	read := func(hash string) (history.Snapshot, history.Files, error) {
		files, err := s.project.Files(hash)
		if err != nil || hash == "" {
			return history.Snapshot{}, files, err
		}
		_, own, err := s.project.Get(hash)
		return canonical(own), files, err
	}
	baseOwn, baseAll, err := read(base)
	if err != nil {
		return nil, err
	}
	theirOwn, theirAll, err := read(theirs)
	if err != nil {
		return nil, err
	}
	ourAll, err := s.project.Files(head)
	if err != nil {
		return nil, err
	}

	paths := map[string]bool{}
	for path := range theirOwn {
		paths[path] = true
	}
	for path := range ours {
		paths[path] = true
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		folder, _ := splitProjectPath(path)
		merged, conflicts, err := flowmerge.Merge(mergeKinds[folder], baseOwn[path], ours[path], theirOwn[path], resolutionsOf(path, resolutions))
		if err != nil {
			return nil, invalidProjectError{path, err}
		}
		if merged != nil {
			m.files[path] = merged
		}
		m.conflicts = append(m.conflicts, describeConflicts(path, conflicts, ours[path], theirOwn[path])...)
	}
	return m, s.mergeOthers(m, baseAll, ourAll, theirAll, resolutions)
}

// mergeOthers merges the files that do not belong to the project.
func (s *server) mergeOthers(m *projectMerge, base, ours, theirs history.Files, resolutions map[string]dto.ProjectResolution) error {
	paths := map[string]bool{}
	for path := range others(s.project, ours) {
		paths[path] = true
	}
	for path := range others(s.project, theirs) {
		paths[path] = true
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		was, had := base[path]
		mine, here := ours[path]
		other, there := theirs[path]
		take := func(f history.File, exists bool) {
			if exists {
				m.others[path] = f
			}
		}
		switch {
		case here == there && mine == other, had == there && was == other:
			take(mine, here)
			continue
		case had == here && was == mine:
			take(other, there)
			continue
		}
		mineData, otherData := s.project.Read(mine), s.project.Read(other)
		if here && mineData == nil || there && otherData == nil {
			// Not text: one or the other.
			switch use := resolutionsOf(path, resolutions)[""].Use; use {
			case string(flowmerge.Ours):
				take(mine, here)
			case string(flowmerge.Theirs):
				take(other, there)
			case "":
				take(mine, here)
				m.conflicts = append(m.conflicts, describeConflicts(path, []flowmerge.Conflict{{}}, nil, nil)...)
			default:
				return invalidProjectError{path, fmt.Errorf("cannot be settled with %q", use)}
			}
			continue
		}
		merged, conflicts, err := flowmerge.Merge(flowmerge.Other, s.project.Read(was), mineData, otherData, resolutionsOf(path, resolutions))
		if err != nil {
			return invalidProjectError{path, err}
		}
		m.conflicts = append(m.conflicts, describeConflicts(path, conflicts, nil, nil)...)
		if merged != nil {
			if !here {
				mine = other
			}
			take(mine, true)
			m.otherData[path] = merged
		}
	}
	return nil
}

func resolutionsOf(path string, all map[string]dto.ProjectResolution) map[string]flowmerge.Resolution {
	out := map[string]flowmerge.Resolution{}
	for key, r := range all {
		if at, ok := strings.CutPrefix(key, path+"#"); ok {
			out[at] = flowmerge.Resolution(r)
		}
	}
	return out
}

// describeConflicts says in the user's terms what conflicts are about.
func describeConflicts(path string, conflicts []flowmerge.Conflict, ours, theirs []byte) []dto.ProjectConflict {
	if len(conflicts) == 0 {
		return nil
	}
	folder, id := splitProjectPath(path)
	kind, own := mergeKinds[folder]
	if !own || ours == nil && theirs == nil {
		kind, id = flowmerge.Other, path
	}
	var sides [2]map[string]any
	_ = json.Unmarshal(ours, &sides[0])
	_ = json.Unmarshal(theirs, &sides[1])
	// text finds the first of some fields of an object, on either side.
	text := func(find func(map[string]any) map[string]any, fields ...string) string {
		for _, side := range sides {
			for _, field := range fields {
				if v, _ := find(side)[field].(string); v != "" {
					return v
				}
			}
		}
		return ""
	}
	name := id
	if own && kind != flowmerge.Points {
		if n := text(func(m map[string]any) map[string]any { return m }, "name"); n != "" {
			name = n
		}
	}
	out := make([]dto.ProjectConflict, len(conflicts))
	for i, c := range conflicts {
		wire := dto.ProjectConflict{
			Key: path + "#" + c.Path, Kind: string(kind), ID: id, Name: name,
			Text: c.Text, Removed: string(c.Removed), Base: c.Base, Ours: c.Ours, Theirs: c.Theirs,
		}
		for _, h := range c.Hunks {
			wire.Hunks = append(wire.Hunks, dto.ProjectHunk(h))
		}
		parts := pointerParts(c.Path)
		if len(parts) > 1 && kind != flowmerge.Other {
			item := func(kind string, n int, find func(map[string]any) map[string]any, fields ...string) {
				wire.ItemKind, wire.ItemID = kind, parts[n-1]
				wire.ItemName = text(find, fields...)
				if kind == "node" {
					wire.NodeType = text(find, "type")
				}
				parts = parts[n:]
			}
			switch parts[0] {
			case "nodes", "groups":
				list, itemID := parts[0], parts[1]
				item(strings.TrimSuffix(list, "s"), 2, func(m map[string]any) map[string]any {
					all, _ := m[list].(map[string]any)
					one, _ := all[itemID].(map[string]any)
					return one
				}, "name")
			case "points":
				at := parts[1]
				item("point", 2, func(m map[string]any) map[string]any { return keyed(m["points"], "path", at) }, "name")
			case "env":
				item("env", 2, func(map[string]any) map[string]any { return nil })
			case "sections":
				sectionID := parts[1]
				section := func(m map[string]any) map[string]any { return keyed(m["sections"], "id", sectionID) }
				if len(parts) > 3 && parts[2] == "tiles" {
					tileID := parts[3]
					item("tile", 4, func(m map[string]any) map[string]any { return keyed(section(m)["tiles"], "id", tileID) }, "title", "point")
				} else {
					item("section", 2, section, "name")
				}
			}
		}
		if len(parts) > 1 && parts[0] == "config" {
			parts = parts[1:]
		}
		wire.Property = strings.Join(parts, "/")
		out[i] = wire
	}
	return out
}

func keyed(list any, key, value string) map[string]any {
	all, _ := list.([]any)
	for _, entry := range all {
		if m, ok := entry.(map[string]any); ok && m[key] == value {
			return m
		}
	}
	return nil
}

func pointerParts(pointer string) []string {
	if pointer == "" {
		return nil
	}
	parts := strings.Split(pointer[1:], "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts
}
