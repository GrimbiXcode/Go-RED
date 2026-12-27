package fleet

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

const (
	idA = "aaaaaaaa-0000-4000-8000-000000000001"
	idB = "bbbbbbbb-0000-4000-8000-000000000002"
)

type memory struct {
	mu     sync.Mutex
	secret string
}

func (m *memory) Load() string         { m.mu.Lock(); defer m.mu.Unlock(); return m.secret }
func (m *memory) Store(s string) error { m.mu.Lock(); defer m.mu.Unlock(); m.secret = s; return nil }
func identity() {
	instance.Set(instance.Identity{ID: idA, Name: "Linie 1", Labels: map[string]string{"werk": "a"}})
}
func status() Status {
	return Status{Version: "1.2", Ready: true, Flows: []Flow{{ID: "f", Name: "Presse", Status: "running"}}}
}

// serveHub answers as cmd/go-red does.
func serveHub(t *testing.T, h *Hub) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+JoinPath, func(w http.ResponseWriter, r *http.Request) {
		if _, err := h.Join(w, r); err != nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": Code(err)})
		}
	})
	mux.HandleFunc("GET "+ConnectPath, h.Connect)
	server := httptest.NewServer(mux)
	t.Cleanup(func() { h.Close(); server.Close() })
	return server
}

// newHub is a hub on a server of its own, unlike that of the agents.
func newHub(t *testing.T, path string) *Hub {
	was := instance.Current()
	instance.Set(instance.Identity{ID: idB})
	defer instance.Set(was)
	h, err := OpenHub(path)
	require.NoError(t, err)
	return h
}

func newAgent(t *testing.T, path string, secrets Secrets) *Agent {
	a, err := OpenAgent(AgentOptions{Path: path, Secrets: secrets, Status: status})
	require.NoError(t, err)
	t.Cleanup(a.Close)
	return a
}

func invite(t *testing.T, h *Hub) string {
	code, expires, err := h.Invite("anna")
	require.NoError(t, err)
	assert.Regexp(t, `^[2-9A-Z]{4}-[2-9A-Z]{4}-[2-9A-Z]{4}$`, code)
	assert.WithinDuration(t, time.Now().Add(InvitationTime), expires, time.Minute)
	return code
}

func eventually(t *testing.T, what func() bool) {
	t.Helper()
	require.Eventually(t, what, 10*time.Second, 5*time.Millisecond)
}

func TestJoinReportAndLeave(t *testing.T) {
	identity()
	dir := t.TempDir()
	h := newHub(t, filepath.Join(dir, "fleet.json"))
	var left []string
	var mu sync.Mutex
	h.OnLeave = func(s Server) { mu.Lock(); left = append(left, s.ID); mu.Unlock() }
	server := serveHub(t, h)
	secrets := &memory{}
	a := newAgent(t, filepath.Join(dir, "hub.json"), secrets)
	assert.Equal(t, Link{}, a.Link())
	_, err := a.Leave(false)
	assert.ErrorIs(t, err, ErrNotJoined)

	assert.ErrorIs(t, a.Join(t.Context(), server.URL, "AAAA-BBBB-CCCC", ""), ErrCode)
	code := invite(t, h)
	require.NoError(t, a.Join(t.Context(), server.URL+"/", " "+strings.ToLower(strings.ReplaceAll(code, "-", " ")), ""))
	assert.ErrorIs(t, a.Join(t.Context(), server.URL, code, ""), ErrJoined)

	eventually(t, func() bool { s := h.Servers(); return len(s) == 1 && s[0].Status != nil })
	s := h.Servers()[0]
	assert.Equal(t, []any{idA, "Linie 1", "1.2", "anna", true, false, false, "a"}, []any{s.ID, s.Name, s.Version, s.InvitedBy, s.Online, s.Stopped, s.Twice, s.Labels["werk"]})
	assert.Equal(t, []Flow{{ID: "f", Name: "Presse", Status: "running"}}, s.Status.Flows)
	assert.True(t, a.Link().Connected)

	// No secret in plain text, on neither side.
	for _, name := range []string{"fleet.json", "hub.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.NotContains(t, string(data), secrets.Load())
		assert.NotContains(t, string(data), code)
		info, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.EqualValues(t, 0o600, info.Mode().Perm())
	}

	told, err := a.Leave(false)
	require.NoError(t, err)
	assert.True(t, told)
	assert.Empty(t, h.Servers())
	assert.Empty(t, secrets.Load())
	assert.Equal(t, Link{}, a.Link())
	assert.NoFileExists(t, filepath.Join(dir, "hub.json"))
	eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(left) == 1 && left[0] == idA })
}

func TestStopAndRestartOfBothSides(t *testing.T) {
	identity()
	dir := t.TempDir()
	h := newHub(t, filepath.Join(dir, "fleet.json"))
	server := serveHub(t, h)
	code := invite(t, h)
	secrets := &memory{}
	a := newAgent(t, filepath.Join(dir, "hub.json"), secrets)
	require.NoError(t, a.Join(t.Context(), server.URL, code, ""))
	eventually(t, func() bool { return h.Servers()[0].Status != nil })
	a.Close()
	eventually(t, func() bool { s := h.Servers()[0]; return !s.Online && s.Stopped })

	a = newAgent(t, filepath.Join(dir, "hub.json"), secrets)
	eventually(t, func() bool { s := h.Servers()[0]; return s.Online && !s.Stopped && !s.Twice })

	// The hub goes away: the server keeps trying, and a new hub knows it.
	h.Close()
	eventually(t, func() bool { return a.Link().Problem == Unreachable })
	again := newHub(t, filepath.Join(dir, "fleet.json"))
	s := again.Servers()[0]
	assert.Equal(t, []any{"Linie 1", "1.2", false, false}, []any{s.Name, s.Version, s.Online, s.Stopped})
	assert.WithinDuration(t, time.Now(), s.LastSeen, time.Minute)
	assert.Nil(t, s.Status)
}

func TestRemovedServer(t *testing.T) {
	identity()
	h := newHub(t, "")
	server := serveHub(t, h)
	code := invite(t, h)
	secrets := &memory{}
	a := newAgent(t, "", secrets)
	require.NoError(t, a.Join(t.Context(), server.URL, code, ""))
	eventually(t, func() bool { return h.Servers()[0].Online })
	_, err := h.Remove(idA)
	require.NoError(t, err)
	_, err = h.Remove(idA)
	assert.ErrorIs(t, err, ErrNoServer)
	eventually(t, func() bool { l := a.Link(); return !l.Connected && l.Problem == Rejected })
	_, answer, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+ConnectPath, http.Header{"Authorization": {"Bearer " + secrets.Load()}})
	require.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, answer.StatusCode)
	told, err := a.Leave(false)
	require.NoError(t, err)
	assert.False(t, told)
}

func TestCodes(t *testing.T) {
	identity()
	path := filepath.Join(t.TempDir(), "fleet.json")
	h := newHub(t, path)
	now := time.Now()
	h.now = func() time.Time { return now }
	request := func(id, code, secret string) error {
		_, err := h.join(joinRequest{Code: code, Secret: secret, Instance: instance.Identity{ID: id}})
		return err
	}
	one, two := randomSecret(), randomSecret()
	code := invite(t, h)
	assert.ErrorIs(t, request(idB, code, one), ErrSelf)
	assert.ErrorIs(t, request("x", code, one), ErrRequest)
	assert.ErrorIs(t, request(idA, code, "short"), ErrRequest)
	h = newHub(t, path) // a code survives a restart
	h.now = func() time.Time { return now }
	require.NoError(t, request(idA, code, one))
	assert.NoError(t, request(idA, code, one), "the answer got lost")
	assert.ErrorIs(t, request(idA, code, two), ErrCode, "a code is for one server")
	assert.ErrorIs(t, request("cccccccc-1", code, one), ErrCode)
	assert.Len(t, h.Servers(), 1)
	assert.ErrorIs(t, request(idA, invite(t, h), two), ErrKnown)

	late := invite(t, h)
	now = now.Add(InvitationTime)
	assert.ErrorIs(t, request("cccccccc-1", late, two), ErrCode)
	_, _, err := h.Invite("")
	require.NoError(t, err)
	assert.Len(t, h.file.Invitations, 1, "old codes are forgotten")
}

func TestDamagedAndNewerFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.json")
	for _, content := range []string{"{", `{"schemaVersion":0,"url":"http://localhost:1","servers":[{"id":"x"}]}`} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		assert.Empty(t, newHub(t, path).Servers())
		assert.FileExists(t, path+".damaged")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		assert.Equal(t, Link{}, newAgent(t, path, &memory{}).Link())
	}
	require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion":2}`), 0o600))
	_, err := OpenHub(path)
	assert.Error(t, err)
	assert.FileExists(t, path)
}

func dial(t *testing.T, server *httptest.Server, secret string) *websocket.Conn {
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+ConnectPath, http.Header{"Authorization": {"Bearer " + secret}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

func TestCopiedDataDirectory(t *testing.T) {
	identity()
	h := newHub(t, "")
	server := serveHub(t, h)
	secret := randomSecret()
	_, err := h.join(joinRequest{Code: invite(t, h), Secret: secret, Instance: instance.Identity{ID: idA}})
	require.NoError(t, err)
	first := dial(t, server, secret)
	eventually(t, func() bool { return h.Servers()[0].Online })
	dial(t, server, secret)
	_, _, err = first.ReadMessage()
	assert.True(t, websocket.IsCloseError(err, closeReplaced), "%v", err)
	assert.False(t, h.Servers()[0].Twice, "once can be a computer that lost its power")
	dial(t, server, secret)
	eventually(t, func() bool { s := h.Servers()[0]; return s.Twice && s.Online })
}

// What a server sends must not harm the hub.
func TestOddMessages(t *testing.T) {
	identity()
	h := newHub(t, "")
	server := serveHub(t, h)
	secret := randomSecret()
	_, err := h.join(joinRequest{Code: invite(t, h), Secret: secret, Instance: instance.Identity{ID: idA, Name: "A"}})
	require.NoError(t, err)
	ws := dial(t, server, secret)
	for _, text := range []string{`{}`, `{"type":"later","x":1}`, `{"type":"report"}`,
		`{"type":"report","instance":{"id":"` + idB + `","name":"a\nb"},"status":{"version":"2","flows":null}}`} {
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(text)))
	}
	eventually(t, func() bool { return h.Servers()[0].Version == "2" })
	assert.Equal(t, []string{idA, "A"}, []string{h.Servers()[0].ID, h.Servers()[0].Name})
	_ = ws.WriteMessage(websocket.TextMessage, bytes.Repeat([]byte(" "), maxMessage+1))
	eventually(t, func() bool { return !h.Servers()[0].Online })
	ws = dial(t, server, secret)
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte("no json")))
	_, _, err = ws.ReadMessage()
	assert.Error(t, err)
}

func TestAddressAndCertificateOfTheHub(t *testing.T) {
	identity()
	h := newHub(t, "")
	plain := serveHub(t, h)
	secure := httptest.NewTLSServer(plain.Config.Handler)
	defer secure.Close()
	code := invite(t, h)
	a := newAgent(t, "", &memory{})
	for address, want := range map[string]error{
		"": ErrURL, "hub": ErrURL, "ftp://hub": ErrURL, "https://": ErrURL, "https://user:x@hub": ErrURL, "https://hub?x=1": ErrURL,
		"http://hub.example.com": ErrInsecure, "http://10.0.0.1:8080": ErrInsecure,
		"http://127.0.0.1:1": ErrUnreachable, secure.URL: ErrUntrusted, plain.URL + "/other": ErrNotAHub,
	} {
		err := a.Join(t.Context(), address, code, "")
		assert.ErrorIs(t, err, want, address)
		assert.NotEmpty(t, Code(err))
	}
	assert.ErrorIs(t, a.Join(t.Context(), secure.URL, code, "no certificate"), ErrCertificate)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})
	require.NoError(t, a.Join(t.Context(), secure.URL, code, string(ca)))
	eventually(t, func() bool { return a.Link().Connected })
	assert.Empty(t, Code(errors.New("other")))
}

// A redirect must not carry the code or the secret elsewhere.
func TestNoRedirects(t *testing.T) {
	identity()
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()
	assert.ErrorIs(t, newAgent(t, "", &memory{}).Join(t.Context(), first.URL, "AAAA", ""), ErrNotAHub)
	assert.False(t, reached)
}

// watched is a server whose hub may see everything, and what its source got.
func watchedServer(t *testing.T, source Source) (*Hub, *Agent) {
	identity()
	h := newHub(t, "")
	server := serveHub(t, h)
	a, err := OpenAgent(AgentOptions{Secrets: &memory{}, Status: status, Source: source})
	require.NoError(t, err)
	t.Cleanup(a.Close)
	require.NoError(t, a.Join(t.Context(), server.URL, invite(t, h), ""))
	eventually(t, func() bool { return h.Servers()[0].Status != nil })
	return h, a
}

func take(t *testing.T, f *Feed) (entries []string, missed int) {
	t.Helper()
	select {
	case <-f.C():
	case <-time.After(10 * time.Second):
		t.Fatal("nothing came")
	}
	list, missed := f.Take(1 << 30)
	for _, e := range list {
		entries = append(entries, string(e))
	}
	return entries, missed
}

func TestWatchOnlyWhatIsAllowed(t *testing.T) {
	var mu sync.Mutex
	var here *Feed
	begun, stopped := []Watch{}, 0
	h, a := watchedServer(t, func(w Watch) (*Feed, func()) {
		if w.Flow == "none" {
			return nil, nil
		}
		mu.Lock()
		defer mu.Unlock()
		begun = append(begun, w)
		here = NewFeed()
		here.Add(json.RawMessage(`"before"`))
		return here, func() { mu.Lock(); stopped++; mu.Unlock() }
	})
	counts := func() (int, int) { mu.Lock(); defer mu.Unlock(); return len(begun), stopped }
	_, _, err := h.Watch(idA, Watch{What: WatchLog})
	assert.ErrorIs(t, err, ErrDenied)
	_, _, err = h.Watch("other", Watch{What: WatchLog})
	assert.ErrorIs(t, err, ErrNoServer)

	// The server decides, whatever the hub believes.
	h.mu.Lock()
	h.statuses[idA].Allow.Log = true
	h.mu.Unlock()
	f, stop, err := h.Watch(idA, Watch{What: WatchLog})
	require.NoError(t, err)
	eventually(t, func() bool { reason, ended := f.Ended(); return ended && reason == EndDenied })
	stop()
	n, _ := counts()
	assert.Zero(t, n)

	require.NoError(t, a.Allow(Access{Log: true, Debug: true}, false))
	eventually(t, func() bool { return h.Servers()[0].Status.Allow.Debug })
	f, stop, err = h.Watch(idA, Watch{What: WatchDebug, Flow: "f", User: "ada"})
	require.NoError(t, err)
	entries, _ := take(t, f)
	assert.Equal(t, []string{`"before"`}, entries)
	mu.Lock()
	assert.Equal(t, []Watch{{What: WatchDebug, Flow: "f", User: "ada"}}, begun)
	here.Add(json.RawMessage(`{"n":1}`))
	mu.Unlock()
	entries, _ = take(t, f)
	assert.Equal(t, []string{`{"n":1}`}, entries)
	stop()
	eventually(t, func() bool { _, n := counts(); return n == 1 })

	f, stop, err = h.Watch(idA, Watch{What: WatchDebug, Flow: "none"})
	require.NoError(t, err)
	defer stop()
	eventually(t, func() bool { reason, _ := f.Ended(); return reason == EndGone })

	// Taken back while somebody looks.
	f, stop, err = h.Watch(idA, Watch{What: WatchLog})
	require.NoError(t, err)
	defer stop()
	take(t, f)
	require.NoError(t, a.Allow(Access{Debug: true}, false))
	eventually(t, func() bool { reason, ended := f.Ended(); return ended && reason == EndDenied })
	eventually(t, func() bool { _, n := counts(); return n == 2 })

	// The connection ends: both sides clean up.
	f, stop, err = h.Watch(idA, Watch{What: WatchDebug, Flow: "f"})
	require.NoError(t, err)
	defer stop()
	take(t, f)
	a.Close()
	eventually(t, func() bool { reason, ended := f.Ended(); return ended && reason == EndOffline })
	eventually(t, func() bool { _, n := counts(); return n == 3 })
	_, _, err = h.Watch(idA, Watch{What: WatchDebug, Flow: "f"})
	assert.ErrorIs(t, err, ErrOffline)
}

func TestTooManyWatches(t *testing.T) {
	h, a := watchedServer(t, func(Watch) (*Feed, func()) { return NewFeed(), func() {} })
	require.NoError(t, a.Allow(Access{Log: true}, false))
	eventually(t, func() bool { return h.Servers()[0].Status.Allow.Log })
	for range maxWatches {
		_, stop, err := h.Watch(idA, Watch{What: WatchLog})
		require.NoError(t, err)
		defer stop()
	}
	f, stop, err := h.Watch(idA, Watch{What: WatchLog})
	require.NoError(t, err)
	defer stop()
	eventually(t, func() bool { reason, _ := f.Ended(); return reason == EndBusy })
}

// A flood is counted, not kept, and does not end the connection.
func TestFlood(t *testing.T) {
	var here *Feed
	entry := json.RawMessage(`"` + strings.Repeat("x", 1000) + `"`)
	h, a := watchedServer(t, func(Watch) (*Feed, func()) {
		here = NewFeed()
		for range 10 * feedEntries {
			if here.Room() {
				here.Add(entry)
			}
		}
		here.Add(json.RawMessage(`"` + strings.Repeat("x", maxEntry) + `"`))
		return here, func() {}
	})
	require.NoError(t, a.Allow(Access{Log: true}, false))
	eventually(t, func() bool { return h.Servers()[0].Status.Allow.Log })
	since := h.Servers()[0].Since
	f, stop, err := h.Watch(idA, Watch{What: WatchLog})
	require.NoError(t, err)
	defer stop()
	got, lost := 0, 0
	for got+lost < 10*feedEntries+1 {
		entries, missed := take(t, f)
		got, lost = got+len(entries), lost+missed
	}
	assert.Equal(t, 10*feedEntries+1, got+lost)
	assert.LessOrEqual(t, got*len(entry), feedBytes+len(entry))
	assert.Greater(t, got, 400)
	assert.Equal(t, since, h.Servers()[0].Since)
}

func TestAccessIsKept(t *testing.T) {
	identity()
	h := newHub(t, "")
	server := serveHub(t, h)
	path := filepath.Join(t.TempDir(), "hub.json")
	secrets := &memory{}
	a := newAgent(t, path, secrets)
	assert.ErrorIs(t, a.Allow(Access{Log: true}, false), ErrNotJoined)
	require.NoError(t, a.Join(t.Context(), server.URL, invite(t, h), ""))
	assert.Zero(t, a.Link().Allow)
	require.NoError(t, a.Allow(Access{Log: true}, false))
	a.Close()
	a = newAgent(t, path, secrets)
	assert.Equal(t, Access{Log: true}, a.Link().Allow)
	eventually(t, func() bool {
		s := h.Servers()[0]
		return a.Link().Connected && s.Online && s.Status != nil && s.Status.Allow.Log
	})
	// A new hub starts from nothing.
	_, err := a.Leave(false)
	require.NoError(t, err)
	eventually(t, func() bool { return len(h.Servers()) == 0 })
	require.NoError(t, a.Join(t.Context(), server.URL, invite(t, h), ""))
	assert.Zero(t, a.Link().Allow)
}
