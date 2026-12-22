package main

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/points"
)

// Data points and dashboards (docs/PROTOCOL.md, "Data points and
// dashboards"): definitions over REST, values over a WebSocket of their
// own, which carries nothing but the points of the open dashboard.

func (s *server) hasDashboards(w http.ResponseWriter) bool {
	if s.points == nil || s.dashboards == nil {
		writeError(w, http.StatusNotFound, "this server has no dashboards")
		return false
	}
	return true
}

func writeDashboardError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, points.ErrNotFound), errors.Is(err, dashboard.ErrNotFound), errors.Is(err, dashboard.ErrTile):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, points.ErrExists), errors.Is(err, points.ErrNoListener), errors.Is(err, points.ErrPending), errors.Is(err, dashboard.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, points.ErrPath), errors.Is(err, points.ErrInvalid), errors.Is(err, points.ErrNoControl), errors.Is(err, points.ErrValue), errors.Is(err, dashboard.ErrInvalid), errors.Is(err, dashboard.ErrHome), errors.Is(err, dashboard.ErrFull):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		slog.Error("dashboard request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func (s *server) handleListPoints(w http.ResponseWriter, _ *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.wirePoints(s.points.List()))
}

func (s *server) wirePoints(list []points.Point) []dto.PointState {
	out := make([]dto.PointState, len(list))
	for i, p := range list {
		out[i] = dto.PointToWire(p, s.engine.FlowName)
	}
	return out
}

// pointsFor converts points for whoever sent r. The names of flows and nodes
// are only for somebody who may see the editor.
func (s *server) pointsFor(r *http.Request, list []points.Point) []dto.PointState {
	out := s.wirePoints(list)
	if id, ok := identityOf(r); ok && !id.Permission.CanRead() {
		for i := range out {
			out[i].Source = nil
		}
	}
	return out
}

func (s *server) handleGetPoint(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	p, ok := s.points.Get(r.PathValue("path"))
	if !ok {
		writeDashboardError(w, points.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, dto.PointToWire(p, s.engine.FlowName))
}

func decodePoint(w http.ResponseWriter, r *http.Request) (points.Definition, bool) {
	var body dto.PointDefinition
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return points.Definition{}, false
	}
	cleanPoint(&body)
	return dto.PointFromWire(body), true
}

// cleanPoint sanitizes the texts of a definition.
func cleanPoint(d *dto.PointDefinition) {
	for _, f := range []*string{&d.Name, &d.Unit, &d.TrueText, &d.FalseText} {
		*f = cleanText(*f)
	}
	if c := d.Control; c != nil {
		c.Label = cleanText(c.Label)
		for i := range c.Options {
			c.Options[i].Value = cleanText(c.Options[i].Value)
			c.Options[i].Label = cleanText(c.Options[i].Label)
		}
	}
}

// handleCreatePoint defines a new point and never replaces one.
func (s *server) handleCreatePoint(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	def, ok := decodePoint(w, r)
	if !ok {
		return
	}
	if err := s.points.Create(def); err != nil {
		writeDashboardError(w, err)
		return
	}
	p, _ := s.points.Get(def.Path)
	writeJSON(w, http.StatusCreated, dto.PointToWire(p, s.engine.FlowName))
}

func (s *server) handlePutPoint(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	def, ok := decodePoint(w, r)
	if !ok {
		return
	}
	def.Path = r.PathValue("path")
	if err := s.points.Put(def); err != nil {
		writeDashboardError(w, err)
		return
	}
	p, _ := s.points.Get(def.Path)
	writeJSON(w, http.StatusOK, dto.PointToWire(p, s.engine.FlowName))
}

func (s *server) handleDeletePoint(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	if err := s.points.Delete(r.PathValue("path")); err != nil {
		writeDashboardError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListDashboards(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	may := permissionOf(r)
	out := []dto.DashboardSummary{}
	for _, d := range s.dashboards.List() {
		if may.CanView(d.ID) {
			out = append(out, summaryOf(d))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	d, err := s.dashboards.Get(r.PathValue("id"))
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.DashboardToWire(d))
}

func (s *server) handleAddTile(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	var body dto.AddTileRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	d, err := s.dashboards.AddTile(r.PathValue("id"), strings.TrimSpace(sanitizeString(body.Section)), body.Point, body.Size)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.DashboardToWire(d))
}

func (s *server) handleRemoveTile(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	if _, err := s.dashboards.RemoveTile(r.PathValue("id"), r.PathValue("tile")); err != nil {
		writeDashboardError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// commandMaxAge is how old a command may be when it arrives. A browser that
// loses its network can hold a request back and deliver it much later, when
// nobody expects the device to move any more.
const commandMaxAge = 10 * time.Second

// handleCommand operates a point. Only a point that the dashboard shows can
// be operated through it, so rights can be given per dashboard.
func (s *server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	var body dto.CommandRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	d, err := s.dashboards.Get(r.PathValue("id"))
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	if !slices.Contains(d.Points(), body.Point) {
		writeDashboardError(w, points.ErrNotFound)
		return
	}
	if body.IssuedAt != "" {
		at, err := time.Parse(time.RFC3339Nano, body.IssuedAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "issuedAt must be an RFC 3339 time")
			return
		}
		if time.Since(at) > commandMaxAge {
			writeError(w, http.StatusConflict, "the command arrived too late and was not carried out")
			return
		}
	}
	id, _ := identityOf(r)
	p, err := s.points.Operate(body.Point, body.Value, id.Username)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.pointsFor(r, []points.Point{p})[0])
}

// loggedCommands is how many commands the log answers.
const loggedCommands = 20

// handleCommandLog says who operated a point that the dashboard shows.
func (s *server) handleCommandLog(w http.ResponseWriter, r *http.Request) {
	path, ok := s.shownPoint(w, r)
	if !ok {
		return
	}
	if s.history == nil {
		writeJSON(w, http.StatusOK, []dto.LoggedCommand{})
		return
	}
	list, err := s.history.Commands(path, loggedCommands)
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.CommandsToWire(list))
}

// shownPoint returns the query parameter "point" if the dashboard of the
// request shows it, and answers the request otherwise.
func (s *server) shownPoint(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !s.hasDashboards(w) {
		return "", false
	}
	d, err := s.dashboards.Get(r.PathValue("id"))
	if err != nil {
		writeDashboardError(w, err)
		return "", false
	}
	path := r.URL.Query().Get("point")
	if !slices.Contains(d.Points(), path) {
		writeDashboardError(w, points.ErrNotFound)
		return "", false
	}
	return path, true
}

const (
	// liveInterval is the shortest time between two messages, so a point
	// is sent at most five times a second.
	liveInterval  = 200 * time.Millisecond
	liveWriteWait = 10 * time.Second
	livePongWait  = 60 * time.Second
	// liveAlive is how often the browser gets a sign of life. It takes the
	// connection for lost after 25 s without a message (web/src/dashboard/live.ts).
	liveAlive = 10 * time.Second
)

// isLivePath reports whether p is the live socket of a dashboard.
func isLivePath(p string) bool {
	return strings.HasPrefix(p, "/api/dashboards/") && strings.HasSuffix(p, "/live")
}

// handleLive sends the points of a dashboard as they change. The one
// goroutine that writes also decides when: while a message is on its way
// changes only add up in the subscription, so a slow browser gets fewer and
// newer values and never holds up a flow.
func (s *server) handleLive(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	id := r.PathValue("id")
	if _, err := s.dashboards.Get(id); err != nil {
		writeDashboardError(w, err)
		return
	}
	upgrader := websocket.Upgrader{
		CheckOrigin:  func(r *http.Request) bool { return originAllowed(r, s.allowedOrigins) },
		Subprotocols: []string{"gored"},
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Debug("dashboard socket upgrade failed", "err", err)
		return
	}
	defer conn.Close()

	// Nothing is expected from the browser but pongs and the close.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		conn.SetReadLimit(512)
		_ = conn.SetReadDeadline(time.Now().Add(livePongWait))
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(livePongWait)) })
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	changed, stop := s.dashboards.Watch(id)
	defer stop()
	sub := s.points.Subscribe()
	defer sub.Close()

	send := func(m dto.LiveMessage) bool {
		m.ServerTime = time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
		_ = conn.SetWriteDeadline(time.Now().Add(liveWriteWait))
		return conn.WriteJSON(m) == nil
	}
	snapshot := func() bool {
		d, err := s.dashboards.Get(id)
		if err != nil {
			return false
		}
		paths := d.Points()
		sub.Watch(paths)
		sub.Take() // the snapshot is at least as new
		list := make([]points.Point, len(paths))
		for i, p := range paths {
			list[i], _ = s.points.Get(p)
		}
		wire := dto.DashboardToWire(d)
		return send(dto.LiveMessage{Type: dto.LiveSnapshot, Dashboard: &wire, Points: s.pointsFor(r, list)})
	}
	if !snapshot() {
		return
	}
	alive := time.NewTicker(liveAlive)
	defer alive.Stop()
	for {
		select {
		case <-gone:
			return
		case <-alive.C:
			// A login that ended or changed closes the socket; the browser
			// connects again with what holds now.
			if !s.sameLogin(r) {
				return
			}
			// The ping makes a browser that is gone run into the read deadline.
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(liveWriteWait)) != nil ||
				!send(dto.LiveMessage{Type: dto.LiveAlive, Points: []dto.PointState{}}) {
				return
			}
			continue
		case <-changed:
			if !snapshot() {
				return
			}
		case <-sub.C():
			if list := sub.Take(); len(list) > 0 && !send(dto.LiveMessage{Type: dto.LivePoints, Points: s.pointsFor(r, list)}) {
				return
			}
		}
		select {
		case <-gone:
			return
		case <-time.After(liveInterval):
		}
	}
}
