package fleet

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	hubSchema   = 1
	joinTimeout = 20 * time.Second
	// contentTimeout allows for a slow line.
	contentTimeout = 5 * time.Minute

	// reportInterval is how often a server looks whether it has news.
	reportInterval = 5 * time.Second

	firstWait = time.Second
	maxWait   = time.Minute
	// waitRefused is for what somebody has to put right first.
	waitRefused = 5 * time.Minute
)

// Problem is why a server has no connection to its hub.
type Problem string

// Problems. The editor has a text for each.
const (
	NoProblem   Problem = ""
	Unreachable Problem = "unreachable"
	// Untrusted: the certificate of the hub is not one this server trusts.
	Untrusted Problem = "untrusted"
	// NotAHub: something else answers at the address.
	NotAHub Problem = "nohub"
	// Rejected: the hub does not know this server (any more).
	Rejected Problem = "rejected"
	// Replaced: another server connected with the same identity.
	Replaced Problem = "replaced"
)

// Errors of joining, beside those of the hub.
var (
	ErrURL         = errors.New("the address of the hub must look like https://hub.example.com")
	ErrInsecure    = errors.New("the hub needs https, because the server sends its secret there")
	ErrCertificate = errors.New("the CA certificate is not in PEM format")
	ErrJoined      = errors.New("this server has a hub already")
	ErrNotJoined   = errors.New("this server has no hub")
	ErrUnreachable = errors.New("the hub cannot be reached")
	ErrUntrusted   = errors.New("the certificate of the hub is not trusted")
	ErrNotAHub     = errors.New("there is no Go-RED hub at this address")
	ErrNoLogins    = errors.New("the hub has no logins; set up access there first")
)

// codes are how the hub names an error in its answer.
var codes = map[string]error{"code": ErrCode, "known": ErrKnown, "self": ErrSelf, "request": ErrRequest, "full": ErrFull, "logins": ErrNoLogins}

// Code is the name of an error of joining, empty for others.
func Code(err error) string {
	for code, e := range codes {
		if errors.Is(err, e) {
			return code
		}
	}
	for code, e := range map[string]error{"url": ErrURL, "insecure": ErrInsecure, "certificate": ErrCertificate, "joined": ErrJoined, "notjoined": ErrNotJoined,
		"unreachable": ErrUnreachable, "untrusted": ErrUntrusted, "nohub": ErrNotAHub, "held": ErrHeld, "member": ErrMember} {
		if errors.Is(err, e) {
			return code
		}
	}
	return ""
}

// Secrets keeps the secret of this server.
type Secrets interface {
	Load() string
	Store(secret string) error // empty: forget it
}

type hubFile struct {
	SchemaVersion int    `json:"schemaVersion"`
	URL           string `json:"url"`
	// CA are certificates to trust beside those of the system.
	CA     string    `json:"ca,omitempty"`
	Joined time.Time `json:"joined"`
	// Allow is what the hub may look at. An older file has nothing.
	Allow Access `json:"allow"`
}

// Link is how the connection to the hub is.
type Link struct {
	URL       string // empty: no hub
	CA        string
	Joined    time.Time
	Allow     Access
	Connected bool
	Since     time.Time // of the connection, or of the problem
	Problem   Problem
}

// Agent connects this server to its hub.
type Agent struct {
	path    string
	secrets Secrets
	status  func() Status
	source  Source
	trials  *trials
	duty    *duty
	// news gets a value when Allow changed or a rollout went on.
	news    chan struct{}
	writing sync.Mutex

	mu sync.Mutex // guards what follows
	// joining is held while this server joins or leaves.
	joining sync.Mutex
	file    hubFile
	link    Link
	ws      *websocket.Conn
	stop    context.CancelFunc
	done    chan struct{}
	// pending is the secret of a request whose answer did not come.
	pending, pendingFor string
}

// AgentOptions are what an Agent does its work with.
type AgentOptions struct {
	// Path has its settings, TrialPath the last rollout, DutyPath the standby
	// group; empty: in memory.
	Path, TrialPath, DutyPath string
	Secrets                   Secrets
	// Status says how this server is.
	Status func() Status
	// Source begins what the hub may watch, Installer what it rolls out. The
	// hub can do neither without them.
	Source    Source
	Installer Installer
	// OnRollout, if set, hears how a rollout goes.
	OnRollout func(Offer, RolloutState)
	// Switch runs and stops the flows; without it this server cannot be in a
	// standby group. If Held(DutyPath) they must not run yet. OnDuty, if set,
	// hears of changes; it must not block.
	Switch Switch
	OnDuty func(Duty)
}

// OpenAgent loads the settings and connects if there is a hub.
func OpenAgent(o AgentOptions) (*Agent, error) {
	path := o.Path
	a := &Agent{path: path, secrets: o.Secrets, status: o.Status, source: o.Source, news: make(chan struct{}, 1)}
	var err error
	a.file, err = readFile(path, "this server has to join its hub again", hubSchema, func(f hubFile) int { return f.SchemaVersion })
	if err != nil {
		return nil, err
	}
	a.trials, err = openTrials(o.TrialPath, &trials{
		installer: o.Installer, fetch: a.fetch,
		hub: func() (has, connected bool) { l := a.Link(); return l.URL != "", l.Connected },
		changed: func(offer Offer, s RolloutState) {
			a.tell()
			if o.OnRollout != nil {
				o.OnRollout(offer, s)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	a.duty = openDuty(o.DutyPath, o.Switch, func() bool { return a.Link().Allow.Standby }, o.OnDuty)
	if a.file.URL != "" {
		a.start()
	}
	return a, nil
}

// Link says how the connection is.
func (a *Agent) Link() Link {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.link
}

// Rollout is how the last rollout of the hub went, nil if there was none.
func (a *Agent) Rollout() *RolloutState { return a.trials.state() }

// Duty says whether this server runs its flows.
func (a *Agent) Duty() Duty { return a.duty.state() }

// Leads reports whether this server may act for its group at this moment.
func (a *Agent) Leads() bool { return a.duty.leads() }

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// hubURL checks an address of a hub.
func hubURL(address string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", ErrURL
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return "", ErrInsecure
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func trust(ca string) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if strings.TrimSpace(ca) == "" {
		return config, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return nil, ErrCertificate
	}
	config.RootCAs = pool
	return config, nil
}

// connectError tells why nobody answered.
func connectError(err error) error {
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		return fmt.Errorf("%w: %w", ErrUntrusted, err)
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}

// Join makes the server at address the hub of this one, with a code from
// there.
func (a *Agent) Join(ctx context.Context, address, code, ca string) error {
	a.joining.Lock()
	defer a.joining.Unlock()
	address, err := hubURL(address)
	if err != nil {
		return err
	}
	tlsConfig, err := trust(ca)
	if err != nil {
		return err
	}
	code = normalizeCode(code)
	if code == "" {
		return ErrCode
	}
	if a.Link().URL != "" {
		return ErrJoined
	}
	if a.pendingFor != address+" "+code {
		a.pending, a.pendingFor = randomSecret(), address+" "+code
	}
	body, err := json.Marshal(joinRequest{Protocol: protocol, Code: code, Secret: a.pending, Instance: instance.Current()})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address+JoinPath, bytes.NewReader(body))
	if err != nil {
		return ErrURL
	}
	request.Header.Set("Content-Type", "application/json")
	answer, err := hubClient(tlsConfig).Do(request)
	if err != nil {
		return connectError(err)
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusNoContent {
		var refusal struct{ Code string }
		_ = json.NewDecoder(io.LimitReader(answer.Body, 1<<16)).Decode(&refusal)
		if err, ok := codes[refusal.Code]; ok {
			return err
		}
		if answer.StatusCode >= 500 || answer.StatusCode == http.StatusTooManyRequests {
			return fmt.Errorf("%w: it answers %s", ErrUnreachable, answer.Status)
		}
		return fmt.Errorf("%w: it answers %s", ErrNotAHub, answer.Status)
	}
	file := hubFile{SchemaVersion: hubSchema, URL: address, CA: strings.TrimSpace(ca), Joined: time.Now().UTC()}
	if err := a.secrets.Store(a.pending); err != nil {
		return err
	}
	if err := a.write(file); err != nil {
		return err
	}
	a.pending, a.pendingFor = "", ""
	a.file = file
	a.start()
	slog.Info("this server joined a hub", "hub", address)
	return nil
}

func (a *Agent) write(file hubFile) error {
	if a.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(a.path, data, 0o600)
}

// Allow decides what the hub may do. What it watches and may not any more ends
// at once. Taking a server out of its standby group needs alone, since its
// flows run from then on, whatever the others do.
func (a *Agent) Allow(access Access, alone bool) error {
	a.joining.Lock()
	defer a.joining.Unlock()
	leaves := !access.Standby && a.Duty().Held
	if leaves && !alone {
		return ErrHeld
	}
	if a.Link().URL == "" && leaves {
		return a.duty.alone()
	}
	if a.Link().URL == "" {
		return ErrNotJoined
	}
	file := a.file
	file.Allow = access
	if err := a.write(file); err != nil {
		return err
	}
	a.file = file
	a.mu.Lock()
	a.link.Allow = access
	a.mu.Unlock()
	a.tell()
	if leaves {
		return a.duty.alone()
	}
	return nil
}

// tell makes the connection look for news at once.
func (a *Agent) tell() {
	select {
	case a.news <- struct{}{}:
	default:
	}
}

// fetch gets the flows of a rollout from the hub.
func (a *Agent) fetch(ctx context.Context, o Offer) (json.RawMessage, error) {
	link := a.Link()
	if link.URL == "" {
		return nil, ErrNotJoined
	}
	tlsConfig, err := trust(link.CA)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, contentTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL+ContentPath+"?rollout="+url.QueryEscape(o.ID), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+a.secrets.Load())
	answer, err := hubClient(tlsConfig).Do(request)
	if err != nil {
		return nil, connectError(err)
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the hub answers %s", answer.Status)
	}
	content, err := io.ReadAll(io.LimitReader(answer.Body, MaxContent+1))
	if err != nil {
		return nil, err
	}
	if len(content) > MaxContent || hash(string(content)) != o.Hash {
		return nil, errors.New("the flows did not arrive as they were sent")
	}
	return content, nil
}

// hubClient follows no redirects: they would get the secret.
func hubClient(config *tls.Config) *http.Client {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: config, DisableKeepAlives: true}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Leave ends the connection to the hub for good. told is false if the hub
// could not be told and still lists this server. For alone see Allow.
func (a *Agent) Leave(alone bool) (told bool, err error) {
	a.joining.Lock()
	defer a.joining.Unlock()
	if a.Link().URL == "" {
		return false, ErrNotJoined
	}
	held := a.Duty().Held
	if held && !alone {
		return false, ErrHeld
	}
	a.mu.Lock()
	ws, done := a.ws, a.done
	a.mu.Unlock()
	if a.path != "" {
		if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	if ws != nil && a.send(ws, message{Type: typeLeave}) == nil {
		// The hub answers by closing the connection.
		for deadline := time.Now().Add(3 * time.Second); !told && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			told = a.Link().Problem == Rejected
		}
	}
	a.stop()
	<-done
	a.mu.Lock()
	a.file, a.link = hubFile{}, Link{}
	a.mu.Unlock()
	slog.Info("this server left its hub", "told", told)
	if held {
		err = a.duty.alone()
	}
	return told, errors.Join(err, a.secrets.Store(""))
}

// Close ends the connection; the hub shows this server as stopped. If it is
// the active one of a standby group its flows stop, so that another one can
// take over at once.
func (a *Agent) Close() {
	a.joining.Lock()
	defer a.joining.Unlock()
	a.duty.close()
	if a.stop != nil {
		a.stop()
		<-a.done
	}
	a.trials.close()
}

// send writes a message.
func (a *Agent) send(ws *websocket.Conn, m message) error {
	a.writing.Lock()
	defer a.writing.Unlock()
	_ = ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return ws.WriteJSON(m)
}

func (a *Agent) start() {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.mu.Lock()
	a.stop, a.done = stop, done
	a.link = Link{URL: a.file.URL, CA: a.file.CA, Joined: a.file.Joined, Allow: a.file.Allow, Since: time.Now()}
	file := a.file
	a.mu.Unlock()
	go func() {
		defer close(done)
		a.run(ctx, file)
	}()
}

// run keeps the connection until ctx ends.
func (a *Agent) run(ctx context.Context, file hubFile) {
	wait := firstWait
	for {
		connected, problem, err := a.connect(ctx, file)
		if ctx.Err() != nil {
			return
		}
		if connected {
			wait = firstWait
		}
		a.mu.Lock()
		if a.link.Problem != problem || connected {
			slog.Warn("no connection to the hub; flows run on", "hub", file.URL, "problem", problem, "err", err)
			a.link.Since = time.Now()
		}
		a.link.Connected, a.link.Problem, a.ws = false, problem, nil
		a.mu.Unlock()
		pause := wait
		switch problem {
		case Rejected:
			pause = waitRefused
		case Replaced:
			pause = maxWait
		default:
			wait = min(2*wait, maxWait)
		}
		if _, hurry := a.duty.patience(); hurry > 0 {
			pause = min(pause, hurry)
		}
		// Not all servers at once when the hub is back.
		timer := time.NewTimer(pause/2 + rand.N(pause))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

// connect connects once and reports until the connection ends.
func (a *Agent) connect(ctx context.Context, file hubFile) (connected bool, problem Problem, err error) {
	tlsConfig, err := trust(file.CA)
	if err != nil {
		return false, Untrusted, err
	}
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, TLSClientConfig: tlsConfig, HandshakeTimeout: joinTimeout}
	if patience, _ := a.duty.patience(); patience > 0 {
		dialer.HandshakeTimeout = min(patience, joinTimeout)
	}
	header := http.Header{"Authorization": {"Bearer " + a.secrets.Load()}}
	ws, answer, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(file.URL, "http")+ConnectPath, header)
	if err != nil {
		switch {
		case answer != nil && answer.StatusCode == http.StatusUnauthorized:
			return false, Rejected, err
		case answer != nil && answer.StatusCode < 500:
			return false, NotAHub, fmt.Errorf("%w: it answers %s", err, answer.Status)
		case errors.Is(connectError(err), ErrUntrusted):
			return false, Untrusted, err
		}
		return false, Unreachable, err
	}
	defer ws.Close()
	a.mu.Lock()
	a.ws = ws
	a.link.Connected, a.link.Problem, a.link.Since = true, NoProblem, time.Now()
	a.mu.Unlock()
	slog.Info("connected to the hub", "hub", file.URL)

	ended, requests, left := make(chan error, 1), make(chan message), make(chan struct{})
	defer close(left)
	// Its own way in both directions: a report can wait for a deploy.
	a.duty.connected(func(m message) error { return a.send(ws, m) }, func() { _ = ws.Close() })
	defer a.duty.connected(nil, nil)
	go func() {
		ws.SetReadLimit(maxRequest)
		alive := func() { _ = ws.SetReadDeadline(time.Now().Add(silence)) }
		alive()
		ws.SetPingHandler(func(data string) error {
			alive()
			err := ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(writeTimeout))
			var timeout net.Error
			if errors.Is(err, websocket.ErrCloseSent) || errors.As(err, &timeout) {
				return nil
			}
			return err
		})
		for {
			var m message
			if err := ws.ReadJSON(&m); err != nil {
				ended <- err
				return
			}
			if m.Type == typeLease && m.Lease != nil {
				a.duty.heard(*m.Lease)
				continue
			}
			select {
			case requests <- m:
			case <-left:
				return
			}
		}
	}()

	var last []byte
	report := func() error {
		here, status := instance.Current(), a.status()
		status.Allow, status.Rollout = a.Link().Allow, a.trials.state()
		if !status.Allow.Standby {
			status.Flows = slices.Clone(status.Flows)
			for i := range status.Flows {
				status.Flows[i].Hash = ""
			}
		}
		status.Flows, status.Faults = status.Flows[:min(len(status.Flows), maxFlows)], status.Faults[:min(len(status.Faults), maxFaults)]
		m := message{Type: typeReport, Protocol: protocol, Instance: &here, Status: &status}
		// Only news: the pings show that this server is there.
		now, err := json.Marshal(m)
		if err != nil || bytes.Equal(now, last) {
			return err
		}
		last = now
		return a.send(ws, m)
	}
	views := &views{agent: a, send: func(m message) error { return a.send(ws, m) }, open: map[string]*view{}}
	defer views.close()
	reports, parts := time.NewTicker(reportInterval), time.NewTicker(feedInterval)
	defer reports.Stop()
	defer parts.Stop()
	err = report()
	for {
		if err != nil {
			return true, ending(ended, err), err
		}
		var part <-chan time.Time
		if len(views.open) > 0 {
			part = parts.C
		}
		select {
		case <-reports.C:
			err = report()
		case <-a.news:
			if err = views.recheck(); err == nil {
				err = report()
			}
		case m := <-requests:
			switch {
			case m.Type == typeRollout && m.Rollout != nil:
				a.trials.offer(*m.Rollout, a.Link().Allow.Rollout)
			case m.Type == typeUndo:
				if a.Link().Allow.Rollout {
					a.trials.takeBack(m.ID)
				}
			default:
				err = views.request(m)
			}
		case <-part:
			err = views.sendParts()
		case err := <-ended:
			return true, closedBy(err), err
		case <-ctx.Done():
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second))
			// The hub answers with the end of the connection, at the latest
			// after a second.
			select {
			case <-ended:
			case <-time.After(time.Second):
			}
			return true, NoProblem, ctx.Err()
		}
	}
}

// ending is why a write failed: the hub may have said it.
func ending(ended <-chan error, err error) Problem {
	select {
	case err = <-ended:
	case <-time.After(time.Second):
	}
	return closedBy(err)
}

func closedBy(err error) Problem {
	switch {
	case websocket.IsCloseError(err, closeReplaced):
		return Replaced
	case websocket.IsCloseError(err, closeRemoved):
		return Rejected
	}
	return Unreachable
}
