package main

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/flowmerge"
)

// A save that was overtaken (409) is merged with what is there now. These
// endpoints only compute: the client saves the result with the usual PUT, on
// the revision of the current definition.

// handleMergeFlow answers POST /api/flows/{id}/merge.
func (s *server) handleMergeFlow(w http.ResponseWriter, r *http.Request) {
	var request dto.FlowMergeRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	flow, err := s.engine.GetFlow(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	current := dto.ToWire(flow)
	// Where the tab is does not belong to a save.
	request.Base.Order, request.Ours.Order = current.Order, current.Order
	request.Base.ID, request.Ours.ID = current.ID, current.ID
	result := dto.FlowMergeResult{Current: current}
	var ok bool
	if result.Conflicts, ok = mergeDraft(w, projectFlows+"/"+current.ID+".json", request.Base, request.Ours, current, request.Resolutions, &result.Merged); !ok {
		return
	}
	result.Merged.Status, result.Merged.Revision = current.Status, current.Revision
	result.Merged.CreatedAt, result.Merged.UpdatedAt, result.Merged.DeployedAt = current.CreatedAt, current.UpdatedAt, current.DeployedAt
	writeJSON(w, http.StatusOK, result)
}

// handleMergeSubflow answers POST /api/subflows/{id}/merge.
func (s *server) handleMergeSubflow(w http.ResponseWriter, r *http.Request) {
	var request dto.SubflowMergeRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sf, err := s.engine.GetSubflow(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	current := dto.SubflowToWire(sf)
	request.Base.ID, request.Ours.ID = current.ID, current.ID
	result := dto.SubflowMergeResult{Current: current}
	var ok bool
	if result.Conflicts, ok = mergeDraft(w, projectSubflows+"/"+current.ID+".json", request.Base, request.Ours, current, request.Resolutions, &result.Merged); !ok {
		return
	}
	result.Merged.Revision, result.Merged.CreatedAt, result.Merged.UpdatedAt = current.Revision, current.CreatedAt, current.UpdatedAt
	writeJSON(w, http.StatusOK, result)
}

// mergeDraft merges three versions of a flow or subflow into merged. When it
// cannot, it answers the request and returns false.
func mergeDraft(w http.ResponseWriter, path string, base, ours, theirs any, resolutions map[string]dto.ProjectResolution, merged any) ([]dto.ProjectConflict, bool) {
	var files [3][]byte
	for i, wire := range []any{base, ours, theirs} {
		data, err := projectFile(wire)
		if err != nil {
			slog.Error("cannot render a draft to merge", "path", path, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return nil, false
		}
		// What a client leaves out or empty must not look like a change.
		files[i] = canonicalFile(path, data)
	}
	folder, _ := splitProjectPath(path)
	data, conflicts, err := flowmerge.Merge(mergeKinds[folder], files[0], files[1], files[2], resolutionsOf(path, resolutions))
	if err == nil {
		err = json.Unmarshal(data, merged)
	}
	if err != nil {
		slog.Debug("cannot merge a draft", "path", path, "err", err)
		writeError(w, http.StatusUnprocessableEntity, "the versions cannot be merged")
		return nil, false
	}
	described := describeConflicts(path, conflicts, files[1], files[2])
	if described == nil {
		described = []dto.ProjectConflict{}
	}
	return described, true
}
