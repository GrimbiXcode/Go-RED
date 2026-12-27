package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/examples"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// The library (docs/PROTOCOL.md, "Library"): reusable parts of flows,
// function code and templates, stored on the server.

const libraryFlows = "flows"

func writeLibraryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, state.ErrLibraryKind), errors.Is(err, state.ErrLibraryNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, state.ErrLibraryPath):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		slog.Error("library request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

// hasLibrary answers 404 when the server has no library.
func (s *server) hasLibrary(w http.ResponseWriter) bool {
	if s.library == nil {
		writeError(w, http.StatusNotFound, "this server has no library")
		return false
	}
	return true
}

func (s *server) handleListLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.hasLibrary(w) {
		return
	}
	entries, err := s.library.List(r.PathValue("kind"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	out := make([]dto.LibraryEntry, len(entries))
	saved := make(map[string]bool, len(entries))
	for i, e := range entries {
		out[i] = dto.LibraryEntry{Path: e.Path, UpdatedAt: e.UpdatedAt.Format(time.RFC3339)}
		saved[e.Path] = true
	}
	if r.PathValue("kind") == libraryFlows {
		for _, e := range examples.All() {
			if !saved[e.Path] && s.hasTypes(e.Item) {
				out = append(out, dto.LibraryEntry{Path: e.Path, Example: true})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.hasLibrary(w) {
		return
	}
	data, err := s.library.Get(r.PathValue("kind"), r.PathValue("path"))
	if errors.Is(err, state.ErrLibraryNotFound) && r.PathValue("kind") == libraryFlows {
		if example, ok := examples.Get(r.PathValue("path")); ok {
			writeJSON(w, http.StatusOK, example.Item)
			return
		}
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	var item dto.LibraryItem
	if err := json.Unmarshal(data, &item); err != nil {
		slog.Warn("library entry is not readable", "kind", r.PathValue("kind"), "err", err)
		writeError(w, http.StatusUnprocessableEntity, "the library entry is damaged")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// hasTypes reports whether every node of item is in this build.
func (s *server) hasTypes(item dto.LibraryItem) bool {
	return !slices.ContainsFunc(item.Nodes, func(n dto.Node) bool {
		return !s.registry.IsRegistered(n.Type)
	})
}

// handlePutLibraryItem saves an entry. Nodes lose their secrets: the
// library is for sharing, and the file is not encrypted.
func (s *server) handlePutLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.hasLibrary(w) {
		return
	}
	var item dto.LibraryItem
	if err := decodeJSON(w, r, &item); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	kind := r.PathValue("kind")
	if kind == libraryFlows {
		if len(item.Nodes) == 0 {
			writeError(w, http.StatusBadRequest, "nodes are required")
			return
		}
		item.Text = ""
		s.cleanLibraryNodes(&item)
	} else {
		item.Nodes, item.Connections = nil, nil
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if err := s.library.Put(kind, r.PathValue("path"), data); err != nil {
		writeLibraryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) cleanLibraryNodes(item *dto.LibraryItem) {
	nodes := make(map[string]*engine.Node, len(item.Nodes))
	kept := item.Nodes[:0]
	for _, wire := range item.Nodes {
		if _, twice := nodes[wire.ID]; wire.ID == "" || twice {
			continue
		}
		node := dto.NodeFromWire(wire.ID, wire)
		node.Type = sanitizeString(node.Type)
		node.Name = sanitizeString(node.Name)
		node.Description = sanitizeString(node.Description)
		// A type that is not installed here has no secret fields to ask
		// for, but what the server masked is recognizable.
		for key, value := range node.Config {
			if value == registry.SecretPlaceholder {
				delete(node.Config, key)
			}
		}
		nodes[wire.ID] = node
	}
	s.engine.StripSecrets(nodes)
	for _, wire := range item.Nodes {
		if node, ok := nodes[wire.ID]; ok {
			kept = append(kept, dto.NodeToWire(node))
			delete(nodes, wire.ID)
		}
	}
	item.Nodes = kept
}

func (s *server) handleDeleteLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.hasLibrary(w) {
		return
	}
	if err := s.library.Delete(r.PathValue("kind"), r.PathValue("path")); err != nil {
		writeLibraryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
