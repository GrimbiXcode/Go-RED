package main

import (
	"errors"
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// maxAuditNames bounds how many parameters an entry of the audit log names.
const maxAuditNames = 50

// handleGetParameters answers GET /api/parameters.
func (s *server) handleGetParameters(w http.ResponseWriter, _ *http.Request) { s.writeParameters(w) }

func (s *server) writeParameters(w http.ResponseWriter) {
	set, revision := s.parameters.Current()
	writeJSON(w, http.StatusOK, dto.ParametersToWire(set, revision, s.engine.ParameterUses(), s.engine.OutdatedFlows()))
}

// handlePutParameters answers PUT /api/parameters. Running flows keep the old
// values until they start again.
func (s *server) handlePutParameters(w http.ResponseWriter, r *http.Request) {
	var request dto.ParametersRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	list := make([]parameters.Parameter, len(request.Parameters))
	for i, p := range request.Parameters {
		list[i] = parameters.Parameter{Name: p.Name, Kind: parameters.Kind(p.Kind), Value: p.Value, Description: sanitizeString(p.Description)}
	}
	err := s.parameters.Replace(request.Revision, list, func(before, now *parameters.Set) {
		s.engine.SetParameters(now)
		noteOf(r).parameterChange(before, now)
	})
	switch {
	case errors.Is(err, state.ErrParametersChanged):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, parameters.ErrInvalid):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		writeEngineError(w, err)
	default:
		s.writeParameters(w)
	}
}

// parameterChange notes the names, in the form of audit.Changes, never the
// values.
func (n *auditNote) parameterChange(before, now *parameters.Set) {
	names := map[string][]map[string]string{}
	add := func(key, name string) {
		if len(names[key]) < maxAuditNames {
			names[key] = append(names[key], map[string]string{"id": name, "type": "parameter", "name": name})
		}
	}
	for _, p := range now.All() {
		if _, ok := before.Get(p.Name); !ok {
			add("added", p.Name)
		}
	}
	diff := now.Diff(before)
	for _, p := range before.All() {
		after, ok := now.Get(p.Name)
		switch {
		case !ok:
			add("removed", p.Name)
		case diff[p.Name] || after.Kind != p.Kind || after.Description != p.Description:
			add("changed", p.Name)
		}
	}
	for key, list := range names {
		n.detail(key, list)
	}
	n.nothing = len(names) == 0
}

// handleApplyParameters answers POST /api/parameters/apply: the flows that run
// with old values start again, as they were deployed.
func (s *server) handleApplyParameters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, dto.DeployAllResponse{Mode: "parameters", Results: s.deployResults(r, s.engine.RestartOutdated())})
}
