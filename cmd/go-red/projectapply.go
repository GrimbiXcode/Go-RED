package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/history"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// invalidProjectError says that a version cannot be used here. Its text is
// for the user.
type invalidProjectError struct {
	file string
	err  error
}

func (e invalidProjectError) Error() string { return fmt.Sprintf("%s: %v", e.file, e.err) }

func splitProjectPath(path string) (folder, id string) {
	folder, name, _ := strings.Cut(path, "/")
	return folder, strings.TrimSuffix(name, ".json")
}

// canonicalFile renders a file of a version the way this server would write
// it, so that only real differences count. An unreadable one stays as it is.
func canonicalFile(path string, data []byte) []byte {
	content, err := readProjectFiles(history.Snapshot{path: data})
	if err != nil {
		return data
	}
	var wire any
	switch folder, _ := splitProjectPath(path); {
	case len(content.Flows) == 1:
		wire = content.Flows[0]
	case len(content.Subflows) == 1:
		wire = content.Subflows[0]
	case len(content.Dashboards) == 1:
		wire = content.Dashboards[0]
	case folder == projectPoints && path == projectPointsFile:
		wire = projectPointList{content.Points}
	default:
		return data
	}
	out, err := projectFile(wire)
	if err != nil {
		return data
	}
	return out
}

func canonical(files history.Snapshot) history.Snapshot {
	out := make(history.Snapshot, len(files))
	for path, data := range files {
		out[path] = canonicalFile(path, data)
	}
	return out
}

// projectChanges returns the drafts and what differs from the newest version.
func (s *server) projectChanges(head string) (history.Snapshot, []history.Change, error) {
	now, err := s.projectSnapshot()
	if err != nil {
		return nil, nil, err
	}
	saved := history.Snapshot{}
	if head != "" {
		if _, saved, err = s.project.Get(head); err != nil {
			return nil, nil, err
		}
	}
	for path, data := range saved {
		if !bytes.Equal(data, now[path]) {
			saved[path] = canonicalFile(path, data)
		}
	}
	return now, history.Diff(saved, now), nil
}

// applyProject makes the drafts what they are in files. What runs keeps
// running as it is until the next deploy, except for flows that are gone.
// When something is refused, everything is put back.
func (s *server) applyProject(files history.Snapshot) error {
	before, err := s.projectSnapshot()
	if err != nil {
		return err
	}
	if err := s.applyChanges(before, files); err != nil {
		if now, undo := s.projectSnapshot(); undo != nil {
			slog.Error("the project is left half changed", "err", undo)
		} else if undo := s.applyChanges(now, before); undo != nil {
			slog.Error("the project is left half changed", "err", undo)
		}
		return err
	}
	return nil
}

func (s *server) applyChanges(before, files history.Snapshot) error {
	old, err := readProjectFiles(before)
	if err != nil {
		return err
	}
	changed, gone := history.Snapshot{}, map[string][]string{}
	for _, change := range history.Diff(before, files) {
		folder, id := splitProjectPath(change.Path)
		if change.Kind == history.Removed {
			gone[folder] = append(gone[folder], id)
		} else {
			changed[change.Path] = files[change.Path]
		}
	}
	next, err := readProjectFiles(changed)
	if err != nil {
		return err
	}
	// Everything that can be checked is checked before anything changes.
	boards := make([]dashboard.Dashboard, len(next.Dashboards))
	for i, d := range next.Dashboards {
		name, sections := cleanDashboard(d.Name, d.Sections)
		if err := dashboard.Check(name, sections); err != nil {
			return invalidProjectError{projectDashboards + "/" + d.ID + ".json", err}
		}
		boards[i] = dashboard.Dashboard{ID: d.ID, Name: name, Sections: sections}
	}
	defs := make([]points.Definition, len(next.Points))
	for i, d := range next.Points {
		cleanPoint(&d)
		defs[i] = dto.PointFromWire(d)
		if err := defs[i].Validate(); err != nil {
			return invalidProjectError{projectPointsFile, err}
		}
	}

	if err := s.parkSecrets(old, next, gone); err != nil {
		return err
	}
	if err := s.applySubflows(next.Subflows); err != nil {
		return err
	}
	for _, flow := range next.Flows {
		if err := s.putFlow(flow); err != nil {
			return invalidProjectError{projectFlows + "/" + flow.ID + ".json", err}
		}
		if flow.ID == engine.SharedFlowID {
			continue // no tab
		}
		if err := s.engine.SetFlowOrder(flow.ID, flow.Order); err != nil {
			return err
		}
	}
	for _, id := range gone[projectFlows] {
		if id == engine.SharedFlowID { // a version without shared config nodes
			if err := s.putFlow(dto.Flow{ID: id, Nodes: map[string]dto.Node{}, Connections: []dto.Connection{}}); err != nil {
				return err
			}
			continue
		}
		if err := s.engine.DeleteFlow(id); err != nil {
			return err
		}
		s.notify.FlowDeleted(id)
	}
	if err := untilDone(gone[projectSubflows], s.engine.DeleteSubflow); err != nil {
		return err
	}
	if len(next.Subflows)+len(gone[projectSubflows]) > 0 {
		s.notify.SubflowsChanged()
	}
	if s.dashboards == nil || s.points == nil {
		return nil
	}
	if _, ok := changed[projectPointsFile]; ok || len(gone[projectPoints]) > 0 {
		if err := s.points.Replace(defs); err != nil {
			return invalidProjectError{projectPointsFile, err}
		}
	}
	for _, d := range boards {
		if _, err := s.dashboards.Restore(d); err != nil {
			return err
		}
	}
	for _, id := range gone[projectDashboards] {
		// Devices keep their rights: the dashboard can come back.
		if err := s.dashboards.Reset(id); err != nil && !errors.Is(err, dashboard.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (s *server) applySubflows(subflows []dto.Subflow) error {
	byID := map[string]dto.Subflow{}
	for _, sf := range subflows {
		byID[sf.ID] = sf
	}
	return untilDone(slices.Sorted(maps.Keys(byID)), func(id string) error {
		if err := s.putSubflow(byID[id]); err != nil {
			return invalidProjectError{projectSubflows + "/" + id + ".json", err}
		}
		return nil
	})
}

// untilDone calls f for every ID. Subflows contain each other, so one can be
// refused only because another one has not been changed yet: those are tried
// again as long as there is progress.
func untilDone(ids []string, f func(string) error) error {
	for len(ids) > 0 {
		var failed []string
		var first error
		for _, id := range ids {
			if err := f(id); err != nil {
				failed = append(failed, id)
				if first == nil {
					first = err
				}
			}
		}
		if len(failed) == len(ids) {
			return first
		}
		ids = failed
	}
	return nil
}

// parkSecrets keeps the secrets of the nodes that disappear.
func (s *server) parkSecrets(old, next dto.ProjectContent, gone map[string][]string) error {
	if s.credentials == nil {
		return nil
	}
	park := func(key string, was, now map[string]dto.Node) error {
		lost := map[string]string{}
		for id, n := range was {
			if other, ok := now[id]; !ok || other.Type != n.Type {
				lost[id] = n.Type
			}
		}
		return s.credentials.Park(key, lost)
	}
	flows, subflows := map[string]map[string]dto.Node{}, map[string]map[string]dto.Node{}
	for _, f := range next.Flows {
		flows[f.ID] = f.Nodes
	}
	for _, sf := range next.Subflows {
		subflows[sf.ID] = sf.Nodes
	}
	for _, f := range old.Flows {
		if nodes, changes := flows[f.ID]; changes || slices.Contains(gone[projectFlows], f.ID) {
			if err := park(state.FlowSecrets(f.ID), f.Nodes, nodes); err != nil {
				return err
			}
		}
	}
	for _, sf := range old.Subflows {
		if nodes, changes := subflows[sf.ID]; changes || slices.Contains(gone[projectSubflows], sf.ID) {
			if err := park(state.SubflowSecrets(sf.ID), sf.Nodes, nodes); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *server) parkedSecrets(key string, nodes map[string]dto.Node) map[string]map[string]any {
	if s.credentials == nil {
		return nil
	}
	types := map[string]string{}
	for id, n := range nodes {
		types[id] = n.Type
	}
	return s.credentials.Parked(key, types)
}

func (s *server) unpark(key string, parked map[string]map[string]any) {
	if len(parked) == 0 {
		return
	}
	if err := s.credentials.Unpark(key, parked); err != nil {
		slog.Error("parked secrets could not be removed", "err", err)
	}
}

// fillSecrets gives nodes from a version their secrets: those the nodes have
// now, and the parked ones for nodes that come back.
func (s *server) fillSecrets(old, nodes map[string]*engine.Node, parked map[string]map[string]any) {
	s.engine.KeepSecrets(old, nodes)
	for id, fields := range parked {
		n := nodes[id]
		if _, there := old[id]; there || n == nil {
			continue
		}
		for _, field := range s.registry.SecretFields(n.Type) {
			if v, ok := fields[field]; ok {
				if n.Config == nil {
					n.Config = map[string]any{}
				}
				n.Config[field] = v
			}
		}
	}
}

// decodeProjectFile is strict about the shape, not about unknown fields.
func decodeProjectFile(data []byte, v any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return errors.New("is not a JSON object")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("is not readable: %w", err)
	}
	return nil
}
