package main

import (
	"net/http"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// REST handlers for /api/subflows. Subflows are global definitions; flows
// place them as nodes of type "subflow:<id>" and take a snapshot at deploy.

func (s *server) handleGetSubflows(w http.ResponseWriter, r *http.Request) {
	subflows := s.engine.GetAllSubflows()
	out := make([]dto.Subflow, len(subflows))
	for i, sf := range subflows {
		out[i] = dto.SubflowToWire(sf)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetSubflow(w http.ResponseWriter, r *http.Request) {
	sf, err := s.engine.GetSubflow(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.SubflowToWire(sf))
}

func (s *server) handleCreateSubflow(w http.ResponseWriter, r *http.Request) {
	var request dto.Subflow
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sf := dto.SubflowFromWire(request)
	sanitizeSubflow(sf)
	if len(request.Inputs) == 0 && len(request.Outputs) == 0 && len(request.Nodes) == 0 {
		// A bare {"name": ...} creates the usual empty subflow with one
		// input and one output.
		empty := engine.NewSubflow("", "")
		sf.Inputs, sf.Outputs = empty.Inputs, empty.Outputs
	}
	created, err := s.engine.CreateSubflow(sf)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.SubflowsChanged()
	writeJSON(w, http.StatusCreated, dto.SubflowToWire(created))
}

// handleUpdateSubflow replaces the subflow with the request body (the
// editor's working copy); the ID comes from the path.
func (s *server) handleUpdateSubflow(w http.ResponseWriter, r *http.Request) {
	var request dto.Subflow
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	next := dto.SubflowFromWire(request)
	sanitizeSubflow(next)
	updated, err := s.engine.UpdateSubflow(r.PathValue("id"), func(sf *engine.Subflow) error {
		dto.ReplaceSubflow(sf, next)
		return nil
	})
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.SubflowsChanged()
	writeJSON(w, http.StatusOK, dto.SubflowToWire(updated))
}

func (s *server) handleDeleteSubflow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.engine.DeleteSubflow(id); err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.SubflowsChanged()
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "deleted", "subflowId": id})
}

// sanitizeSubflow strips control characters from the subflow's
// user-visible strings and its nodes'.
func sanitizeSubflow(sf *engine.Subflow) {
	sf.Name = strings.TrimSpace(sanitizeString(sf.Name))
	sf.Description = sanitizeString(sf.Description)
	sf.Category = sanitizeString(sf.Category)
	sf.Color = sanitizeString(sf.Color)
	sf.Icon = sanitizeString(sf.Icon)
	for _, node := range sf.Nodes {
		node.Type = sanitizeString(node.Type)
		node.Name = sanitizeString(node.Name)
		node.Description = sanitizeString(node.Description)
	}
	for _, g := range sf.Groups {
		g.Name = sanitizeString(g.Name)
	}
}
