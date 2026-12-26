package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/inject"
)

const (
	searchLimit      = 200
	searchMaxQuery   = 200
	schedulePreviews = 5
)

// handleSearch answers GET /api/search?q=: nodes of every flow and subflow.
func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if len(query) > searchMaxQuery {
		writeError(w, http.StatusBadRequest, "query is too long")
		return
	}
	hits, more := s.engine.SearchNodes(query, searchLimit)
	writeJSON(w, http.StatusOK, dto.SearchResponse{Hits: dto.SearchHitsToWire(hits), More: more})
}

// handleGetConfigNodes answers GET /api/config-nodes.
func (s *server) handleGetConfigNodes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, dto.ConfigNodesToWire(s.engine.ConfigNodes()))
}

// handleGetSecrets answers GET /api/secrets: the names, never the values, of
// the secrets that credential properties may refer to.
func (s *server) handleGetSecrets(w http.ResponseWriter, _ *http.Request) {
	names, _ := hostguard.Secrets()
	writeJSON(w, http.StatusOK, append([]string{}, names...))
}

// handleGetDeployed answers GET /api/flows/{id}/deployed: what the flow
// runs with, 409 when it does not run.
func (s *server) handleGetDeployed(w http.ResponseWriter, r *http.Request) {
	deployed, err := s.engine.GetDeployed(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.DeployedToWire(deployed))
}

// handleInjectSchedule answers GET /api/nodes/inject/schedule with the next
// times an inject node fires. The query holds the node's schedule
// properties; an invalid schedule is an answer (error), not a failure.
func (s *server) handleInjectSchedule(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	config := map[string]interface{}{}
	for _, key := range []string{"repeat", "at", "days", "crontab"} {
		config[key] = query.Get(key)
	}
	for _, key := range []string{"betweenEvery", "betweenStart", "betweenEnd"} {
		if n, err := strconv.Atoi(query.Get(key)); err == nil {
			config[key] = float64(n)
		}
	}
	now := time.Now()
	zone, _ := now.Zone()
	response := dto.ScheduleResponse{Next: []string{}, Zone: zone}
	cron, next, err := inject.NextFires(config, now, schedulePreviews)
	if err != nil {
		response.Error = err.Error()
	}
	response.Cron = cron
	for _, t := range next {
		response.Next = append(response.Next, t.Format(time.RFC3339))
	}
	writeJSON(w, http.StatusOK, response)
}
