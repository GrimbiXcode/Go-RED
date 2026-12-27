package fleet

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	fleetSchema = 1
	// InvitationTime is how long a code is good for: whoever installs a
	// server gets it the day before.
	InvitationTime = 24 * time.Hour

	maxInvitations = 500
	maxServers     = 2000

	// codeAlphabet has no characters that look alike.
	codeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	codeLength   = 12

	// seenWrite is how often the time of the last sign of life is written; a
	// crash of the hub may lose the newest one.
	seenWrite = time.Hour
	// twiceShown is for how long the hub remembers that two servers had the
	// same secret.
	twiceShown = 10 * time.Minute
)

// Errors of the hub.
var (
	ErrCode     = errors.New("this code is wrong, was used or has expired")
	ErrKnown    = errors.New("a server with this ID is in the fleet already; remove it there first")
	ErrSelf     = errors.New("a server cannot join itself; a copy of a data directory needs an ID of its own (delete its instance.json)")
	ErrRequest  = errors.New("this is not a request of a server")
	ErrFull     = errors.New("the fleet is full")
	ErrNoServer = errors.New("there is no such server")
)

// member is a server as it is kept on disk.
type member struct {
	ID      string            `json:"id"`
	Name    string            `json:"name,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
	Version string            `json:"version,omitempty"`
	Joined  time.Time         `json:"joined"`
	// InvitedBy is who made the code.
	InvitedBy string    `json:"invitedBy,omitempty"`
	LastSeen  time.Time `json:"lastSeen,omitzero"`
	// Stopped says that it announced its end and did not just vanish.
	Stopped    bool   `json:"stopped,omitempty"`
	SecretHash string `json:"secretHash"`
}

type invitation struct {
	CodeHash string    `json:"codeHash"`
	By       string    `json:"by,omitempty"`
	Expires  time.Time `json:"expires"`
	// UsedBy is the hash of the secret of the server that used it.
	UsedBy string `json:"usedBy,omitempty"`
}

type fleetFile struct {
	SchemaVersion int          `json:"schemaVersion"`
	Servers       []member     `json:"servers"`
	Invitations   []invitation `json:"invitations"`
}

// Server is a server of the fleet as the hub knows it.
type Server struct {
	ID, Name, Version, InvitedBy string
	Labels                       map[string]string
	Joined, LastSeen             time.Time
	Online                       bool
	// Since is when it connected, or when the connection ended.
	Since   time.Time
	Stopped bool
	// Twice says that lately two servers used its secret, which happens when
	// a data directory was copied.
	Twice bool
	// Status is the last one since the hub started, nil without.
	Status *Status
}

// link is the open connection of a server.
type link struct {
	ws    *websocket.Conn
	since time.Time
	seen  time.Time // under Hub.mu

	watches map[string]*Feed // under Hub.mu
	watched int
	writing sync.Mutex
}

func (l *link) send(m message) error {
	l.writing.Lock()
	defer l.writing.Unlock()
	_ = l.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return l.ws.WriteJSON(m)
}

func (l *link) close(code int, text string) {
	_ = l.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(time.Second))
	_ = l.ws.Close()
}

// Hub knows the servers of the fleet.
type Hub struct {
	path string
	self string // the ID of this server
	now  func() time.Time
	// OnLeave, if set, hears of a server that left by itself.
	OnLeave func(Server)

	mu       sync.Mutex
	file     fleetFile
	written  time.Time
	links    map[string]*link
	statuses map[string]*Status
	// replaced is when a connection last took the place of a live one, twice
	// when that happened again soon after.
	replaced, twice map[string]time.Time
	closed          bool
	standbys        *Standbys // nil without
}

// OpenHub loads the fleet at path; empty keeps it in memory. A damaged file
// is set aside: the servers have to join again, but the flows run.
func OpenHub(path string) (*Hub, error) {
	h := &Hub{path: path, self: instance.Current().ID, now: time.Now, links: map[string]*link{}, statuses: map[string]*Status{}, replaced: map[string]time.Time{}, twice: map[string]time.Time{}}
	var err error
	h.file, err = readFile(path, "the servers of the fleet have to join again", fleetSchema, func(f fleetFile) int { return f.SchemaVersion })
	if err != nil {
		return nil, err
	}
	return h, nil
}

// readFile reads a JSON file. One that cannot be used is set aside.
func readFile[T any](path, consequence string, schema int, version func(T) int) (T, error) {
	var none, v T
	if path == "" {
		return none, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return none, nil
	}
	if err != nil {
		return none, fmt.Errorf("fleet: %w", err)
	}
	if err = json.Unmarshal(data, &v); err == nil {
		if version(v) == schema {
			return v, nil
		}
		// Of a newer version: setting it aside would lose the fleet when
		// somebody goes back by mistake.
		if version(v) > schema {
			return none, fmt.Errorf("fleet: %s was written by a newer version", path)
		}
		err = fmt.Errorf("schema version %d is not supported", version(v))
	}
	to := path + ".damaged"
	if err := os.Rename(path, to); err != nil {
		return none, fmt.Errorf("fleet: %w", err)
	}
	slog.Error("a file cannot be used; "+consequence, "file", to, "err", err)
	return none, nil
}

// save writes f and then uses it; the caller holds mu.
func (h *Hub) save(f fleetFile) error {
	f.SchemaVersion = fleetSchema
	if h.path != "" {
		data, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		if err := state.WriteFileAtomic(h.path, data, 0o600); err != nil {
			return fmt.Errorf("save fleet: %w", err)
		}
	}
	h.file, h.written = f, h.now()
	return nil
}

// copyFile is the file to change and save; the caller holds mu.
func (h *Hub) copyFile() fleetFile {
	now := h.now()
	return fleetFile{Servers: slices.Clone(h.file.Servers), Invitations: slices.DeleteFunc(slices.Clone(h.file.Invitations), func(i invitation) bool { return !now.Before(i.Expires) })}
}

func normalizeCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(code)))
}

// Invite returns a code with which one server can join.
func (h *Hub) Invite(by string) (code string, expires time.Time, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.copyFile()
	if len(f.Invitations) >= maxInvitations || len(f.Servers) >= maxServers {
		return "", time.Time{}, ErrFull
	}
	raw := make([]byte, codeLength)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	for i := range raw {
		raw[i] = codeAlphabet[int(raw[i])%len(codeAlphabet)]
	}
	expires = h.now().Add(InvitationTime).UTC()
	f.Invitations = append(f.Invitations, invitation{CodeHash: hash(string(raw)), By: by, Expires: expires})
	if err := h.save(f); err != nil {
		return "", time.Time{}, err
	}
	return fmt.Sprintf("%s-%s-%s", raw[:4], raw[4:8], raw[8:]), expires, nil
}

var (
	serverID   = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	secretForm = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// join puts a server into the fleet.
func (h *Hub) join(r joinRequest) (Server, error) {
	if !serverID.MatchString(r.Instance.ID) || !secretForm.MatchString(r.Secret) || instance.Check(r.Instance.Name, r.Instance.Labels) != nil {
		return Server{}, ErrRequest
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.copyFile()
	codeHash, secretHash := hash(normalizeCode(r.Code)), hash(r.Secret)
	i := slices.IndexFunc(f.Invitations, func(i invitation) bool { return i.CodeHash == codeHash })
	if i < 0 {
		return Server{}, ErrCode
	}
	known := slices.IndexFunc(f.Servers, func(m member) bool { return m.ID == r.Instance.ID })
	if used := f.Invitations[i].UsedBy; used != "" {
		if used == secretHash && known >= 0 && f.Servers[known].SecretHash == secretHash {
			return h.view(f.Servers[known]), nil // the first answer got lost
		}
		return Server{}, ErrCode
	}
	switch {
	case r.Instance.ID == h.self:
		return Server{}, ErrSelf
	case known >= 0:
		return Server{}, ErrKnown
	case len(f.Servers) >= maxServers:
		return Server{}, ErrFull
	}
	f.Invitations[i].UsedBy = secretHash
	m := member{ID: r.Instance.ID, Name: r.Instance.Name, Labels: r.Instance.Labels, Joined: h.now().UTC(), InvitedBy: f.Invitations[i].By, SecretHash: secretHash}
	f.Servers = append(f.Servers, m)
	if err := h.save(f); err != nil {
		return Server{}, err
	}
	return h.view(m), nil
}

// Join answers a POST to JoinPath with 204; the caller answers errors.
func (h *Hub) Join(w http.ResponseWriter, r *http.Request) (Server, error) {
	var body joinRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body) != nil {
		return Server{}, ErrRequest
	}
	s, err := h.join(body)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return s, err
}

// view is a server for the outside; the caller holds mu.
func (h *Hub) view(m member) Server {
	s := Server{ID: m.ID, Name: m.Name, Version: m.Version, InvitedBy: m.InvitedBy, Labels: maps.Clone(m.Labels), Joined: m.Joined, LastSeen: m.LastSeen,
		Since: m.LastSeen, Stopped: m.Stopped, Status: h.statuses[m.ID]}
	if l := h.links[m.ID]; l != nil {
		s.Online, s.Since, s.LastSeen, s.Stopped = true, l.since, l.seen, false
	}
	at, ok := h.twice[m.ID]
	s.Twice = ok && h.now().Sub(at) < twiceShown
	return s
}

// Servers lists the fleet by name.
func (h *Hub) Servers() []Server {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Server, 0, len(h.file.Servers))
	for _, m := range h.file.Servers {
		out = append(out, h.view(m))
	}
	slices.SortFunc(out, func(a, b Server) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Remove takes a server out of the fleet and ends its connection. One in a
// standby group stays: the group would not know any more whether it runs.
func (h *Hub) Remove(id string) (Server, error) {
	if s := h.standby(); s != nil && s.has(id) {
		return Server{}, ErrMember
	}
	return h.remove(id)
}

func (h *Hub) remove(id string) (Server, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.copyFile()
	i := slices.IndexFunc(f.Servers, func(m member) bool { return m.ID == id })
	if i < 0 {
		return Server{}, ErrNoServer
	}
	s := h.view(f.Servers[i])
	f.Servers = slices.Delete(f.Servers, i, i+1)
	if err := h.save(f); err != nil {
		return Server{}, err
	}
	l := h.links[id]
	delete(h.links, id)
	delete(h.statuses, id)
	delete(h.replaced, id)
	delete(h.twice, id)
	if l != nil {
		go l.close(closeRemoved, "removed from the fleet")
	}
	return s, nil
}

// member is the ID of the server with this secret, empty if there is none.
func (h *Hub) member(secret string) string {
	secretHash := hash(secret)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.file.Servers {
		if m.SecretHash == secretHash {
			return m.ID
		}
	}
	return ""
}

// tell sends something to a server, if it is connected.
func (h *Hub) tell(id string, m message) {
	h.mu.Lock()
	l := h.links[id]
	h.mu.Unlock()
	if l != nil {
		_ = l.send(m) // a broken connection ends by itself
	}
}

// Connect answers a GET of ConnectPath: it keeps the connection of a server
// with this secret until it ends.
func (h *Hub) Connect(w http.ResponseWriter, r *http.Request) {
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	secretHash := hash(secret)
	id := h.member(secret)
	if id == "" {
		http.Error(w, "this server is not in the fleet", http.StatusUnauthorized)
		return
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: writeTimeout}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // answered
	}
	l := &link{ws: ws, watches: map[string]*Feed{}}
	if !h.attach(id, secretHash, l) {
		l.close(websocket.CloseServiceRestart, "")
		return
	}
	h.serve(id, l)
	h.endWatches(l)
}

func (h *Hub) attach(id, secretHash string, l *link) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	// It may have been removed during the handshake.
	if h.closed || !slices.ContainsFunc(h.file.Servers, func(m member) bool { return m.ID == id && m.SecretHash == secretHash }) {
		return false
	}
	l.since = h.now()
	l.seen = l.since
	if old := h.links[id]; old != nil {
		// Once, that may be a computer that lost its power. Two servers with
		// one identity take the place of each other again and again.
		if l.since.Sub(old.seen) < silence-pingInterval {
			if before, ok := h.replaced[id]; ok && l.since.Sub(before) < twiceShown {
				h.twice[id] = l.since
				slog.Warn("two servers of the fleet use the same identity; a copied data directory needs an ID of its own", "server", id)
			}
			h.replaced[id] = l.since
		}
		go old.close(closeReplaced, "another server has this identity")
	}
	h.links[id] = l
	return true
}

func (h *Hub) serve(id string, l *link) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if l.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
					_ = l.ws.Close()
					return
				}
			case <-done:
				return
			}
		}
	}()
	l.ws.SetReadLimit(maxMessage)
	alive := func() {
		_ = l.ws.SetReadDeadline(time.Now().Add(silence))
		h.mu.Lock()
		l.seen = h.now()
		h.mu.Unlock()
	}
	alive()
	l.ws.SetPongHandler(func(string) error { alive(); h.noteSeen(); return nil })
	for {
		var m message
		if err := l.ws.ReadJSON(&m); err != nil {
			h.detach(id, l, websocket.IsCloseError(err, websocket.CloseGoingAway))
			return
		}
		alive()
		switch m.Type {
		case typeReport:
			h.report(id, l, m)
			if s := h.standby(); s != nil && m.Status != nil && !m.Status.Allow.Standby {
				s.left(id)
			}
		case typeFeed, typeEnd:
			h.feed(l, m)
		case typeDuty:
			if m.Duty != nil {
				h.askedForLease(id, l, *m.Duty)
			}
		case typeLeave:
			h.left(id, l)
			return
		}
	}
}

// Watch looks at the log or debug output of a server. The feed ends when
// the server says so or its connection ends; stop has to be called anyway.
func (h *Hub) Watch(id string, w Watch) (feed *Feed, stop func(), err error) {
	h.mu.Lock()
	l, status := h.links[id], h.statuses[id]
	switch {
	case !slices.ContainsFunc(h.file.Servers, func(m member) bool { return m.ID == id }):
		err = ErrNoServer
	case l == nil || status == nil:
		err = ErrOffline
	case !status.Allow.Allows(w.What):
		err = ErrDenied // the server checks it as well
	}
	if err != nil {
		h.mu.Unlock()
		return nil, nil, err
	}
	if user := []rune(w.User); len(user) > maxUser {
		w.User = string(user[:maxUser])
	}
	feed = NewFeed()
	l.watched++
	number := strconv.Itoa(l.watched)
	l.watches[number] = feed
	h.mu.Unlock()
	stop = func() {
		h.mu.Lock()
		_, open := l.watches[number]
		delete(l.watches, number)
		h.mu.Unlock()
		if open {
			_ = l.send(message{Type: typeUnwatch, ID: number})
		}
	}
	if l.send(message{Type: typeWatch, ID: number, Watch: &w}) != nil {
		stop()
		return nil, nil, ErrOffline
	}
	return feed, stop, nil
}

// feed passes on what a server sent for a watch.
func (h *Hub) feed(l *link, m message) {
	h.mu.Lock()
	feed := l.watches[m.ID]
	if m.Type == typeEnd {
		delete(l.watches, m.ID)
	}
	h.mu.Unlock()
	if feed == nil {
		return // stopped in the meantime
	}
	for _, e := range m.Entries {
		feed.Add(e)
	}
	feed.miss(m.Missed)
	if m.Type == typeEnd {
		feed.end(m.Reason)
	}
}

func (h *Hub) endWatches(l *link) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, feed := range l.watches {
		feed.end(EndOffline)
	}
	clear(l.watches)
}

func (h *Hub) report(id string, l *link, m message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.links[id] != l || m.Status == nil {
		return
	}
	h.statuses[id] = m.Status
	i := slices.IndexFunc(h.file.Servers, func(x member) bool { return x.ID == id })
	was := h.file.Servers[i]
	is := was
	is.Version, is.Stopped, is.LastSeen = m.Status.Version, false, l.seen.UTC()
	if m.Instance != nil && instance.Check(m.Instance.Name, m.Instance.Labels) == nil {
		is.Name, is.Labels = m.Instance.Name, m.Instance.Labels
	}
	if is.Name == was.Name && maps.Equal(is.Labels, was.Labels) && is.Version == was.Version && !was.Stopped && !was.LastSeen.IsZero() {
		return
	}
	f := h.copyFile()
	f.Servers[i] = is
	if err := h.save(f); err != nil {
		slog.Warn("the fleet could not be written", "err", err)
		h.file = f
	}
}

// noteSeen writes from time to time when the connected servers were there.
func (h *Hub) noteSeen() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.now().Sub(h.written) >= seenWrite {
		h.saveSeen()
	}
}

// saveSeen writes the last sign of life of the connected servers; the caller
// holds mu.
func (h *Hub) saveSeen() {
	f := h.copyFile()
	for i, m := range f.Servers {
		if l := h.links[m.ID]; l != nil {
			f.Servers[i].LastSeen = l.seen.UTC()
		}
	}
	if err := h.save(f); err != nil {
		slog.Warn("the fleet could not be written", "err", err)
		h.file, h.written = f, h.now() // not at every ping
	}
}

func (h *Hub) detach(id string, l *link, stopped bool) {
	_ = l.ws.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.links[id] != l || h.closed {
		return
	}
	for i, m := range h.file.Servers {
		if m.ID == id {
			h.file.Servers[i].Stopped = stopped // saveSeen writes a copy of it
		}
	}
	h.saveSeen()
	delete(h.links, id)
	slog.Info("a server of the fleet disconnected", "server", id, "stopped", stopped)
}

func (h *Hub) left(id string, l *link) {
	h.mu.Lock()
	current := h.links[id] == l
	h.mu.Unlock()
	if !current {
		_ = l.ws.Close()
		return
	}
	if s := h.standby(); s != nil {
		s.left(id)
	}
	s, err := h.remove(id)
	if err != nil {
		slog.Warn("a server could not leave the fleet", "server", id, "err", err)
		l.close(websocket.CloseInternalServerErr, "")
		return
	}
	if h.OnLeave != nil {
		h.OnLeave(s)
	}
}

// Close ends all connections; the servers try again until the hub is back.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	if len(h.links) > 0 {
		h.saveSeen()
	}
	links := slices.Collect(maps.Values(h.links))
	clear(h.links)
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, l := range links {
		wg.Go(func() { l.close(websocket.CloseServiceRestart, "the hub stops") })
	}
	wg.Wait()
}
