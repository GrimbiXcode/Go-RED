package main

import (
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// handleExplore answers POST /api/flows/{id}/nodes/{node}/explore: what the
// other side of a config node has. The flow may be a subflow or the shared
// nodes.
func (s *server) handleExplore(w http.ResponseWriter, r *http.Request) {
	var request dto.ExploreRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if request.Kind != registry.ExplorePeer && request.Kind != registry.ExploreItems {
		writeError(w, http.StatusBadRequest, "kind must be peer or items")
		return
	}
	note := noteOf(r)
	note.detail("node", r.PathValue("node"))
	result, fresh, err := s.engine.Explore(r.Context(), r.PathValue("id"), r.PathValue("node"), request.Config,
		registry.ExploreQuery{Kind: request.Kind, Parent: request.Parent})
	note.nothing = !fresh // the log has the connection, not every click
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
