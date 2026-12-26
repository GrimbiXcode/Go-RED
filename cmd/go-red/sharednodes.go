package main

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The shared config nodes are the nodes of the flow engine.SharedFlowID and
// are read, saved and deployed like any flow. What only they have is here:
// moving a config node there and back, and what an import brings.

// handleShareNode answers POST /api/flows/{id}/nodes/{node}/shared.
func (s *server) handleShareNode(w http.ResponseWriter, r *http.Request) {
	s.moveConfigNode(w, r, s.engine.ShareNode)
}

// handleUnshareNode answers DELETE /api/flows/{id}/nodes/{node}/shared: the
// node belongs to this flow alone again.
func (s *server) handleUnshareNode(w http.ResponseWriter, r *http.Request) {
	s.moveConfigNode(w, r, s.engine.UnshareNode)
}

func (s *server) moveConfigNode(w http.ResponseWriter, r *http.Request, move func(flowID, nodeID string) (flow, shared *engine.Flow, err error)) {
	noteOf(r).detail("node", r.PathValue("node"))
	flow, shared, err := move(r.PathValue("id"), r.PathValue("node"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(flow.ID)
	s.notify.FlowChanged(shared.ID)
	writeJSON(w, http.StatusOK, dto.MoveConfigNodeResponse{Flow: dto.ToWire(flow), Shared: dto.ToWire(shared)})
}

// sharedImport says what became of the shared config nodes of an import.
type sharedImport struct {
	Created []string `json:"created"`
	Kept    []string `json:"kept"`
}

// importShared adds the shared config nodes of an import. A node that is here
// already stays as it is: the same flow talks to another broker on the test
// server than in production. If its ID belongs to another type here, the new
// one gets another ID, and the imported flows and subflows refer to that.
func (s *server) importShared(nodes map[string]*engine.Node, flows []*engine.Flow, subflows []*engine.Subflow) (sharedImport, []string, error) {
	out := sharedImport{Created: []string{}, Kept: []string{}}
	var warnings []string
	for id, n := range nodes {
		n.Type, n.Name, n.Description = sanitizeString(n.Type), sanitizeString(n.Name), sanitizeString(n.Description)
		if meta, err := s.registry.GetMetadata(n.Type); err == nil && meta.Category != engine.ConfigCategory {
			warnings = append(warnings, fmt.Sprintf("node %s (%s) belongs to no flow and was left out", id, n.Type))
			delete(nodes, id)
		}
	}
	if len(nodes) == 0 {
		return out, warnings, nil
	}
	shared, err := s.engine.UpdateFlow(engine.SharedFlowID, func(f *engine.Flow) error {
		rename := map[string]string{}
		for _, id := range slices.Sorted(maps.Keys(nodes)) {
			n, there := nodes[id], f.Nodes[id]
			if there != nil && there.Type == n.Type {
				out.Kept = append(out.Kept, id)
				if !s.sameWithoutSecrets(there, n) {
					warnings = append(warnings, fmt.Sprintf("the shared config node %q (%s) is here already and was not changed", labelOf(there), n.Type))
				}
				continue
			}
			if there != nil {
				rename[id] = uuid.New().String()
				n.ID = rename[id]
			}
			f.Nodes[n.ID] = n
			out.Created = append(out.Created, n.ID)
		}
		if len(rename) == 0 {
			return nil
		}
		for _, id := range out.Created {
			renameValues(f.Nodes[id].Config, rename)
		}
		for _, flow := range flows {
			renameUses(flow.Nodes, rename)
		}
		for _, sf := range subflows {
			renameUses(sf.Nodes, rename)
		}
		return nil
	})
	if err != nil {
		return out, warnings, err
	}
	s.notify.FlowChanged(shared.ID)
	return out, warnings, nil
}

func labelOf(n *engine.Node) string {
	if n.Name != "" {
		return n.Name
	}
	return n.ID
}

// sameWithoutSecrets compares config nodes as far as an export shows them.
func (s *server) sameWithoutSecrets(a, b *engine.Node) bool {
	strip := func(n *engine.Node) map[string]any {
		config := maps.Clone(n.Config)
		for _, field := range s.registry.SecretFields(n.Type) {
			delete(config, field)
		}
		return config
	}
	x, y := strip(a), strip(b)
	return a.Name == b.Name && (len(x) == 0 && len(y) == 0 || reflect.DeepEqual(x, y))
}

// renameUses gives references to config nodes their new ID, except where
// nodes has its own node of that ID.
func renameUses(nodes map[string]*engine.Node, rename map[string]string) {
	rename = maps.Clone(rename)
	maps.DeleteFunc(rename, func(id, _ string) bool { return nodes[id] != nil })
	for _, n := range nodes {
		renameValues(n.Config, rename)
	}
}

func renameValues(config map[string]any, rename map[string]string) {
	for key, v := range config {
		if id, ok := v.(string); ok && rename[id] != "" && v != registry.SecretPlaceholder {
			config[key] = rename[id]
		}
	}
}

// sharedNodes returns the shared config nodes, secrets masked, sorted.
func (s *server) sharedNodes() []*engine.Node {
	def, err := s.engine.GetFlow(engine.SharedFlowID)
	if err != nil {
		return nil
	}
	out := make([]*engine.Node, 0, len(def.Nodes))
	for _, id := range slices.Sorted(maps.Keys(def.Nodes)) {
		out = append(out, def.Nodes[id])
	}
	return out
}

func nodesByID(nodes []*engine.Node) map[string]*engine.Node {
	out := make(map[string]*engine.Node, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n
	}
	return out
}
