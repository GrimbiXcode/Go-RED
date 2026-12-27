package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gorilla/websocket"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/logtail"
)

const (
	// watchedLines is how many lines of the log a watch begins with.
	watchedLines = 500
	// maxShownPayload is how much JSON of one debug message a hub gets.
	maxShownPayload = 16 << 10
	// watchTaken is about how many bytes the browser gets at once.
	watchTaken = 256 << 10
	// watchAudited is how long the audit log takes a repeated watch, such as
	// after a lost connection, for the same.
	watchAudited = 10 * time.Minute
)

// fleetSource begins what the hub of this server watches. The agent checked
// that it may.
func (s *server) fleetSource(w fleet.Watch) (*fleet.Feed, func()) {
	feed := fleet.NewFeed()
	stop := func() {}
	switch w.What {
	case fleet.WatchLog:
		if s.logTail == nil {
			return nil, nil
		}
		stop = s.logTail.Read(watchedLines, func(e logtail.Entry) {
			if feed.Room() {
				entry, _ := json.Marshal(dto.LogEntry{ID: e.ID, Time: e.Time.UTC().Format(time.RFC3339Nano), Level: e.Level.String(), Text: e.Text, Attributes: e.Attributes})
				feed.Add(entry)
			}
		})
	case fleet.WatchDebug:
		if _, err := s.engine.GetFlow(w.Flow); err != nil {
			return nil, nil
		}
		stop = s.watchDebug(w.Flow, feed)
	default:
		return nil, nil
	}
	s.auditWatched(w)
	return feed, stop
}

// watchDebug feeds what the debug sidebar of a flow shows: its messages and
// those of the config nodes of all flows, at first the ones before.
func (s *server) watchDebug(flow string, feed *fleet.Feed) (stop func()) {
	add := func(ev engine.DebugEvent) {
		if feed.Room() {
			feed.Add(debugEntry(ev))
		}
	}
	var mu sync.Mutex
	before := map[string]bool{}
	mu.Lock()
	defer mu.Unlock()
	stop = s.engine.SubscribeEvents(func(ev engine.Event) {
		d, ok := ev.(engine.DebugEvent)
		if !ok || d.FlowID != flow && d.FlowID != engine.SharedFlowID {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if !before[d.ID] {
			add(d)
		}
	})
	for _, id := range []string{engine.SharedFlowID, flow} {
		for _, ev := range s.engine.GetDebugLog(id) {
			before[ev.ID] = true
			add(ev)
		}
	}
	return stop
}

func debugEntry(ev engine.DebugEvent) json.RawMessage {
	m := dto.DebugToWire(ev)
	entry, err := json.Marshal(m)
	if err == nil && len(entry) <= maxShownPayload {
		return entry
	}
	if err != nil {
		m.Payload = "(cannot be shown)"
	} else {
		payload, _ := json.Marshal(m.Payload)
		m.Payload = fmt.Sprintf("%s… (%d bytes)", strings.ToValidUTF8(string(payload[:min(len(payload), maxShownPayload/2)]), ""), len(payload))
	}
	entry, _ = json.Marshal(m)
	return entry
}

// auditWatched notes that the hub looks at something here.
func (s *server) auditWatched(w fleet.Watch) {
	user := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, w.User)
	if runes := []rune(user); len(runes) > 64 {
		user = string(runes[:64])
	}
	key, now := w.What+"\n"+w.Flow+"\n"+user, time.Now()
	s.watchedMu.Lock()
	again := now.Sub(s.watched[key]) < watchAudited
	if len(s.watched) >= 1000 || s.watched == nil {
		s.watched = map[string]time.Time{}
	}
	if !again {
		s.watched[key] = now
	}
	s.watchedMu.Unlock()
	if again {
		return
	}
	hub := s.agent.Link().URL
	slog.Info("the hub looks at this server", "hub", hub, "what", w.What, "flow", w.Flow, "user", user)
	if s.audit != nil {
		// Who it is there is what the hub says.
		s.audit.Add(audit.Entry{Via: audit.ViaServer, Action: "fleet.watched", Target: w.Flow, Name: s.auditName("flow", w.Flow), Result: audit.OK,
			Details: map[string]any{"hub": hub, "what": w.What, "user": user}})
	}
}

// watchMessage reads what a server sent. It is not trusted: only what has the
// right form goes on to the browser.
func watchMessage(what string, entries []json.RawMessage, missed int) dto.FleetWatchMessage {
	out := dto.FleetWatchMessage{Type: dto.WatchEntries, Missed: missed}
	for _, raw := range entries {
		var err error
		if what == fleet.WatchLog {
			var e dto.LogEntry
			if err = json.Unmarshal(raw, &e); err == nil {
				out.Log = append(out.Log, e)
			}
		} else {
			var m dto.DebugMessage
			if err = json.Unmarshal(raw, &m); err == nil {
				m.Payload = dto.Viewable(m.Payload, 0) // not too deep
				out.Debug = append(out.Debug, m)
			}
		}
		if err != nil {
			out.Missed++
		}
	}
	return out
}

// handleFleetWatch shows the log of a server of the fleet, or the debug
// output of one of its flows, while the socket is open.
func (s *server) handleFleetWatch(w http.ResponseWriter, r *http.Request) {
	if !permissionOf(r).CanWrite() {
		writeError(w, http.StatusForbidden, "not allowed")
		return
	}
	if !s.hasFleet(w) {
		return
	}
	who, _ := identityOf(r)
	id, watch := r.PathValue("id"), fleet.Watch{What: r.URL.Query().Get("what"), Flow: r.URL.Query().Get("flow"), User: who.Username}
	if watch.What != fleet.WatchLog && watch.What != fleet.WatchDebug {
		writeError(w, http.StatusBadRequest, "what must be log or debug")
		return
	}
	if watch.What == fleet.WatchDebug && engine.ValidateFlowID(watch.Flow) != nil {
		writeError(w, http.StatusBadRequest, "invalid flow ID")
		return
	}
	upgrader := websocket.Upgrader{
		CheckOrigin:  func(r *http.Request) bool { return originAllowed(r, s.allowedOrigins) },
		Subprotocols: []string{"gored"},
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Debug("watch socket upgrade failed", "err", err)
		return
	}
	defer conn.Close()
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
	send := func(m dto.FleetWatchMessage) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(liveWriteWait))
		return conn.WriteJSON(m) == nil
	}
	end := func(reason string) {
		send(dto.FleetWatchMessage{Type: dto.WatchEnd, Reason: reason})
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(liveWriteWait))
	}

	feed, stop, err := s.fleet.Watch(id, watch)
	switch err {
	case nil:
	case fleet.ErrDenied:
		end(fleet.EndDenied)
		return
	default:
		end(fleet.EndOffline)
		return
	}
	defer stop()
	s.auditWatching(r, id, watch)

	alive := time.NewTicker(liveAlive)
	defer alive.Stop()
	for {
		select {
		case <-gone:
			return
		case <-alive.C:
			if !s.sameLogin(r) || conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(liveWriteWait)) != nil || !send(dto.FleetWatchMessage{Type: dto.WatchAlive}) {
				return
			}
		case <-feed.C():
			if entries, missed := feed.Take(watchTaken); len(entries) > 0 || missed > 0 {
				if !send(watchMessage(watch.What, entries, missed)) {
					return
				}
			}
			if reason, ended := feed.Ended(); ended {
				end(reason)
				return
			}
		}
	}
}

// auditWatching notes on the hub that somebody looks at a server.
func (s *server) auditWatching(r *http.Request, id string, watch fleet.Watch) {
	if s.audit == nil {
		return
	}
	e := who(r)
	e.Action, e.Target, e.Result = "fleet.watch", id, audit.OK
	e.Details = map[string]any{"what": watch.What}
	for _, x := range s.fleet.Servers() {
		if x.ID != id {
			continue
		}
		e.Name = x.Name
		if x.Status != nil {
			for _, f := range x.Status.Flows {
				if f.ID == watch.Flow {
					e.Details["flow"] = f.Name
				}
			}
		}
	}
	s.audit.Add(e)
}
