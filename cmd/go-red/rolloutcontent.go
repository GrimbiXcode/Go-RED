package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/history"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What a hub rolls out (internal/fleet) are flows with the subflows and shared
// config nodes they use, each a file like those of a version of the project,
// without secrets.

// sharedNodes is the folder of shared config nodes. Its files are flows with
// this one node.
const sharedNodes = "nodes"

type rolloutContent struct {
	Files map[string]json.RawMessage `json:"files"`
}

// rolloutItems are the parts of a server that a rollout can bring.
type rolloutItems struct {
	flows    map[string]*engine.Flow
	subflows map[string]*engine.Subflow
	shared   map[string]*engine.Node
}

func newRolloutItems() rolloutItems {
	return rolloutItems{flows: map[string]*engine.Flow{}, subflows: map[string]*engine.Subflow{}, shared: map[string]*engine.Node{}}
}

// localItems are copies of the drafts of this server, without secrets.
func (s *server) localItems() rolloutItems {
	items := newRolloutItems()
	flows, subflows := s.engine.ExportAll()
	for _, f := range flows {
		if f.ID == engine.SharedFlowID {
			items.shared = f.Nodes
		} else {
			items.flows[f.ID] = f
		}
	}
	for _, sf := range subflows {
		items.subflows[sf.ID] = sf
	}
	return items
}

// itemsOf are the parts of a version of the project.
func itemsOf(content dto.ProjectContent) rolloutItems {
	items := newRolloutItems()
	for _, wire := range content.Flows {
		f := engine.NewFlow(wire.ID, sanitizeString(wire.Name))
		f.Config.Environment = map[string]string{}
		dto.PopulateFromWire(f, wire)
		f.Description = sanitizeString(f.Description)
		if wire.ID == engine.SharedFlowID {
			items.shared = f.Nodes
		} else {
			items.flows[f.ID] = f
		}
	}
	for _, wire := range content.Subflows {
		sf := dto.SubflowFromWire(wire)
		sanitizeSubflow(sf)
		items.subflows[sf.ID] = sf
	}
	return items
}

func (i rolloutItems) names(path string) string {
	folder, id := splitProjectPath(path)
	name := ""
	switch {
	case folder == projectFlows && i.flows[id] != nil:
		name = i.flows[id].Name
	case folder == projectSubflows && i.subflows[id] != nil:
		name = i.subflows[id].Name
	case folder == sharedNodes && i.shared[id] != nil:
		name = nodeLabel(i.shared[id])
	}
	if name == "" {
		return id
	}
	return name
}

func nodeLabel(n *engine.Node) string {
	if n.Name != "" {
		return n.Name
	}
	return n.Type
}

// file renders a part the same way on every server; nil if there is none.
// The place of the tab belongs to each server.
func (i rolloutItems) file(path string) (json.RawMessage, error) {
	folder, id := splitProjectPath(path)
	switch {
	case folder == projectFlows && i.flows[id] != nil:
		f := *i.flows[id]
		f.Order = 0
		return projectFile(dto.ToWire(&f))
	case folder == projectSubflows && i.subflows[id] != nil:
		return projectFile(dto.SubflowToWire(i.subflows[id]))
	case folder == sharedNodes && i.shared[id] != nil:
		return projectFile(dto.ToWire(&engine.Flow{ID: engine.SharedFlowID, Nodes: map[string]*engine.Node{id: i.shared[id]}}))
	}
	return nil, nil
}

// hash identifies a part; empty if there is none.
func (i rolloutItems) hash(path string) (string, error) {
	data, err := i.file(path)
	if err != nil || data == nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func partPath(folder, id string) string { return folder + "/" + id + ".json" }

// pathsOf are the files of a flow with what it uses.
func pathsOf(state engine.DeployState) []string {
	paths := []string{partPath(projectFlows, state.Flow.ID)}
	for _, sf := range state.Subflows {
		paths = append(paths, partPath(projectSubflows, sf.ID))
	}
	for _, n := range state.Shared {
		paths = append(paths, partPath(sharedNodes, n.ID))
	}
	return paths
}

// pack renders the flows with these IDs and all they use.
func (i rolloutItems) pack(ids []string) (rolloutContent, error) {
	out := rolloutContent{Files: map[string]json.RawMessage{}}
	for _, id := range ids {
		flow := i.flows[id]
		if flow == nil {
			return out, fmt.Errorf("%w: %s", engine.ErrFlowNotFound, id)
		}
		for _, path := range pathsOf(engine.NewDeployState(flow, i.subflows, i.shared)) {
			data, err := i.file(path)
			if err != nil {
				return out, err
			}
			out.Files[path] = data
		}
	}
	return out, nil
}

// readRollout is the other direction, on the server that gets it.
func readRollout(content json.RawMessage) (rolloutItems, error) {
	var c rolloutContent
	if err := json.Unmarshal(content, &c); err != nil {
		return rolloutItems{}, err
	}
	files, shared := history.Snapshot{}, map[string]*engine.Node{}
	for path, data := range c.Files {
		folder, id := splitProjectPath(path)
		if folder == sharedNodes {
			one, err := readProjectFiles(history.Snapshot{partPath(projectFlows, engine.SharedFlowID): []byte(data)})
			if err != nil {
				return rolloutItems{}, err
			}
			if n := itemsOf(one).shared[id]; n != nil {
				shared[id] = n
			}
			continue
		}
		if err := engine.ValidateFlowID(id); err != nil || folder != projectFlows && folder != projectSubflows || id == engine.SharedFlowID {
			return rolloutItems{}, fmt.Errorf("%q cannot be rolled out", path)
		}
		files[path] = []byte(data)
	}
	read, err := readProjectFiles(files)
	if err != nil {
		return rolloutItems{}, err
	}
	items := itemsOf(read)
	items.shared = shared
	if len(items.flows) == 0 {
		return items, errors.New("there is no flow in it")
	}
	return items, nil
}

func (i rolloutItems) paths() []string {
	var out []string
	for id := range i.flows {
		out = append(out, partPath(projectFlows, id))
	}
	for id := range i.subflows {
		out = append(out, partPath(projectSubflows, id))
	}
	for id := range i.shared {
		out = append(out, partPath(sharedNodes, id))
	}
	slices.Sort(out)
	return out
}

// eachNode calls fn with every node of all parts.
func (i rolloutItems) eachNode(fn func(path string, n *engine.Node)) {
	all := func(path string, nodes map[string]*engine.Node) {
		for _, id := range slices.Sorted(maps.Keys(nodes)) {
			fn(path, nodes[id])
		}
	}
	for _, id := range slices.Sorted(maps.Keys(i.flows)) {
		all(partPath(projectFlows, id), i.flows[id].Nodes)
	}
	for _, id := range slices.Sorted(maps.Keys(i.subflows)) {
		all(partPath(projectSubflows, id), i.subflows[id].Nodes)
	}
	for _, id := range slices.Sorted(maps.Keys(i.shared)) {
		all(partPath(sharedNodes, id), map[string]*engine.Node{id: i.shared[id]})
	}
}

// missingTypes are the node types of i that this server lacks or blocks.
func (s *server) missingTypes(i rolloutItems) string {
	missing := map[string]bool{}
	i.eachNode(func(_ string, n *engine.Node) {
		if n.Disabled {
			return
		}
		if id, ok := engine.SubflowID(n.Type); ok {
			if i.subflows[id] == nil {
				missing[n.Type] = true
			}
		} else if meta, err := s.registry.GetMetadata(n.Type); err != nil || meta.Blocked {
			missing[n.Type] = true
		}
	})
	return strings.Join(slices.Sorted(maps.Keys(missing)), ", ")
}

// ownSecrets names the nodes of content that have a secret here which does
// not travel: a value, not a reference to a parameter or a file.
func (s *server) ownSecrets(content rolloutContent) []string {
	names := []string{}
	add := func(nodes map[string]*engine.Node) {
		for _, id := range slices.Sorted(maps.Keys(nodes)) {
			n := nodes[id]
			if slices.ContainsFunc(s.registry.SecretFields(n.Type), func(field string) bool { return n.Config[field] == registry.SecretPlaceholder }) {
				names = append(names, nodeLabel(n))
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(content.Files)) {
		folder, id := splitProjectPath(path)
		switch folder {
		case projectFlows:
			if f, err := s.engine.GetFlow(id); err == nil {
				add(f.Nodes)
			}
		case projectSubflows:
			if sf, err := s.engine.GetSubflow(id); err == nil {
				add(sf.Nodes)
			}
		case sharedNodes:
			if f, err := s.engine.GetFlow(engine.SharedFlowID); err == nil && f.Nodes[id] != nil {
				add(map[string]*engine.Node{id: f.Nodes[id]})
			}
		}
	}
	return names
}
