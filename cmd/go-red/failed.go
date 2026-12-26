package main

import (
	"net/http"
	"strconv"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// Failed messages of a flow (internal/engine/failed.go).

const (
	defaultFailedPage = 50
	maxFailedPage     = 200
)

func (s *server) handleListFailed(w http.ResponseWriter, r *http.Request) {
	limit, before := defaultFailedPage, int64(0)
	query := r.URL.Query()
	if v := query.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive number")
			return
		}
		limit = min(n, maxFailedPage)
	}
	if v := query.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "before must be the id of a message")
			return
		}
		before = n
	}
	messages, total, err := s.engine.FailedMessages(r.PathValue("id"), before, limit)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	out := dto.FailedMessages{Total: total, Messages: make([]dto.FailedMessage, len(messages))}
	for i, m := range messages {
		out.Messages[i] = dto.FailedToWire(m)
	}
	writeJSON(w, http.StatusOK, out)
}

// failedID reads which message a request is about; it answers one that names
// none.
func failedID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("message"), 10, 64)
	if err != nil || id < 1 {
		writeEngineError(w, engine.ErrNoFailedMessage)
		return 0, false
	}
	return id, true
}

func (s *server) handleGetFailed(w http.ResponseWriter, r *http.Request) {
	id, ok := failedID(w, r)
	if !ok {
		return
	}
	m, err := s.engine.FailedMessage(r.PathValue("id"), id)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.FailedToWire(m))
}

func (s *server) handleResendFailed(w http.ResponseWriter, r *http.Request) {
	id, ok := failedID(w, r)
	if !ok {
		return
	}
	if err := s.engine.ResendFailed(r.PathValue("id"), id); err != nil {
		writeEngineError(w, err)
		return
	}
	noteOf(r).detail("message", id)
	writeJSON(w, http.StatusAccepted, dto.ResendResult{Sent: 1})
}

func (s *server) handleResendAllFailed(w http.ResponseWriter, r *http.Request) {
	sent, left, err := s.engine.ResendAllFailed(r.PathValue("id"))
	if err != nil {
		writeEngineError(w, err)
		return
	}
	noteOf(r).detail("sent", sent)
	writeJSON(w, http.StatusAccepted, dto.ResendResult{Sent: sent, Left: left})
}

func (s *server) handleDeleteFailed(w http.ResponseWriter, r *http.Request) {
	id, ok := failedID(w, r)
	if !ok {
		return
	}
	if err := s.engine.DeleteFailed(r.PathValue("id"), id); err != nil {
		writeEngineError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleDeleteAllFailed(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.DeleteAllFailed(r.PathValue("id")); err != nil {
		writeEngineError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
