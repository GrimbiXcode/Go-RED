package main

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// Safe from the start (docs/CONFIGURATION.md, "Who can reach the server").
// A server without access protection listens on this computer only. If it is
// told to listen on the network, it is locked until somebody creates the
// first user with a code from the server's log.

// usersFile holds the users created through Go-RED, in the data directory.
const usersFile = ".users.json"

// areasFile says which area each flow is in, in the data directory.
const areasFile = ".areas.json"

// setupRate is how many attempts to create the first user a client has per
// minute, whatever -rate-limit says.
const setupRate = 12

// logins is who may use the server and how it is reached.
type logins struct {
	Users     *adminauth.Users
	Sessions  *adminauth.Sessions
	Anonymous adminauth.Permission
	// UsersFile is where changed users are written; empty for those of the
	// configuration.
	UsersFile string
	// Setup is set while there is no access protection.
	Setup *setup
	// Host is the address to listen on, empty for all.
	Host string
	// LocalOnly refuses requests that did not come from this computer.
	LocalOnly bool
}

// openLogins loads the users and decides where the server listens.
func openLogins(config Config) (logins, error) {
	out := logins{Host: config.Host}
	var err error
	if out.Users, out.Sessions, out.Anonymous, err = openAdminAuth(config); err != nil {
		return out, err
	}
	if config.AdminAuth == nil && !config.NoAuth {
		out.UsersFile = filepath.Join(config.DataDir, usersFile)
	}
	if out.Users != nil || config.AuthToken != "" || config.NoAuth {
		return out, nil
	}
	if out.Sessions, err = adminauth.OpenSessions(filepath.Join(config.DataDir, sessionsFile), 0); err != nil {
		return out, err
	}
	// Nobody from an earlier configuration is still logged in.
	if err = out.Sessions.RevokeUsersExcept(nil); err != nil {
		return out, err
	}
	out.Setup = &setup{path: filepath.Join(config.DataDir, usersFile), opensNetwork: config.Host == ""}
	if config.Host == "" || isLoopbackHost(config.Host) {
		out.LocalOnly = true
		if out.Host == "" {
			out.Host = "localhost"
		}
		return out, nil
	}
	out.Setup.code = newSetupCode()
	return out, nil
}

// isLoopbackHost reports whether host names this computer only.
func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// setup creates the first user, once.
type setup struct {
	path string
	// code has to be entered; empty on a server that only this computer
	// reaches, where everybody who gets here can do everything anyway.
	code string
	// opensNetwork says that the server listens on the network from its next
	// start, because it has a user then.
	opensNetwork bool
	// done runs after the user was created.
	done func()

	mu sync.Mutex
}

// newSetupCode returns 50 random bits in characters that do not look alike.
func newSetupCode() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // 32
	raw := make([]byte, 10)
	_, _ = rand.Read(raw) // never fails
	for i, b := range raw {
		raw[i] = alphabet[b%32]
	}
	return string(raw[:5]) + "-" + string(raw[5:])
}

// matches compares a typed code, ignoring case, spaces and dashes.
func (s *setup) matches(typed string) bool {
	clean := strings.NewReplacer("-", "", " ", "").Replace
	return s.code == "" || subtle.ConstantTimeCompare([]byte(clean(strings.ToUpper(typed))), []byte(clean(s.code))) == 1
}

// guarded reports whether requests need a login. It changes once, when the
// first user of an open server is created.
func (a *authenticator) guarded() bool {
	return a != nil && (a.static != nil || a.users.Load() != nil || a.setup != nil && a.setup.code != "")
}

// handleGetSetup answers GET /auth/setup.
func (a *authenticator) handleGetSetup(w http.ResponseWriter, _ *http.Request) {
	out := dto.SetupInfo{State: dto.SetupNone, MinPassword: adminauth.MinPasswordLength}
	if a != nil && a.setup != nil && a.users.Load() == nil {
		out.State, out.OpensNetwork = dto.SetupOpen, a.setup.opensNetwork
		if a.setup.code != "" {
			out.State = dto.SetupRequired
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSetup answers POST /auth/setup: it creates the first user and logs
// it in. From then on the server needs a login.
func (a *authenticator) handleSetup(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.setup == nil {
		writeError(w, http.StatusConflict, "access is already set up")
		return
	}
	var body dto.SetupRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s := a.setup
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.users.Load() != nil {
		writeError(w, http.StatusConflict, "access is already set up")
		return
	}
	if !s.matches(body.Code) {
		slog.Warn("wrong setup code", "client", clientKey(r))
		a.loggedIn(r, "firstUser", "", audit.Failed, map[string]any{"error": "wrong setup code"})
		writeError(w, http.StatusForbidden, "wrong setup code")
		return
	}
	user, err := adminauth.NewUser(body.Username, body.Password)
	if errors.Is(err, adminauth.ErrUsername) || errors.Is(err, adminauth.ErrPassword) {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var users *adminauth.Users
	if err == nil {
		users, err = adminauth.NewUsers([]adminauth.User{user})
	}
	if err == nil {
		err = adminauth.SaveUsers(s.path, []adminauth.User{user})
	}
	if err != nil {
		slog.Error("failed to create the first user", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.users.Store(users)
	slog.Info("access set up, a login is needed from now on", "user", user.Username, "client", clientKey(r))
	a.loggedIn(r, "firstUser", user.Username, audit.OK, nil)
	if s.done != nil {
		s.done()
	}
	a.startSession(w, user, adminauth.PermissionAll)
}

// localOnly refuses requests that did not come straight from a program on
// this computer. A server without protection needs it beside the loopback
// address: a web page can point its own name at 127.0.0.1 (DNS rebinding),
// and a reverse proxy on this computer would pass on the network. It ends
// when the first user is created.
func (a *authenticator) localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.guarded() || r.URL.Path == "/api/health" || r.URL.Path == "/api/ready" || r.URL.Path == "/api/active" || r.URL.Path == "/api/version" || isLocalRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeError(w, http.StatusForbidden, "this server has no access protection and only answers on http://localhost; set up access first (docs/CONFIGURATION.md)")
	})
}

func isLocalRequest(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return isLoopbackHost(host)
}

// logExposure tells whoever started the server how it can be reached.
func logExposure(config Config, l logins) {
	switch {
	case config.NoAuth && !isLoopbackHost(config.Host):
		slog.Warn("NO ACCESS PROTECTION (noAuth): everybody who reaches this server can change flows and run code in them")
	case l.Setup != nil && l.Setup.code != "":
		slog.Warn("this server has no users yet and is locked; open the editor and create the first one with this code", "setupCode", l.Setup.code)
	case l.Setup != nil && !l.Setup.opensNetwork:
		slog.Info("no access protection, and the configured host keeps this server on this computer")
	case l.Setup != nil:
		slog.Warn("no access protection, so this server only answers on this computer; use \"Set up access\" at the bottom of the editor to reach it from others")
	case config.TLS.off() && !isLoopbackHost(l.Host):
		slog.Info("logins travel unencrypted; use TLS (-tls-cert and -tls-key, or -tls-self-signed) outside a trusted network")
	}
}

// setAdmin creates a user with full permission, or gives an existing one a
// new password, with the password from in (-set-admin).
func setAdmin(config Config, in io.Reader) error {
	if config.AdminAuth != nil {
		return errors.New("the users are in the config file (adminAuth); use -hash-password and change them there")
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	user, err := adminauth.NewUser(config.SetAdmin, strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	data, err := state.OpenDataDir(config.DataDir)
	if err != nil {
		return err
	}
	path := filepath.Join(config.DataDir, usersFile)
	users, err := adminauth.LoadUsers(path)
	if err != nil {
		return err
	}
	users = slices.DeleteFunc(users, func(u adminauth.User) bool { return u.Username == user.Username })
	if err := adminauth.SaveUsers(path, append(users, user)); err != nil {
		return err
	}
	if log, err := audit.Open(data, audit.Options{Days: config.Audit.Days, Echo: config.Audit.Log}); err != nil {
		slog.Warn("no entry in the audit log", "err", err)
	} else {
		log.Add(audit.Entry{Via: audit.ViaServer, Action: "access.setPassword", Target: user.Username, Result: audit.OK})
		if err := log.Close(); err != nil {
			slog.Warn("audit log", "err", err)
		}
	}
	// Whoever knew the old password may still be logged in.
	sessions, err := adminauth.OpenSessions(filepath.Join(config.DataDir, sessionsFile), 0)
	if err != nil {
		return err
	}
	if err := sessions.RevokeUser(user.Username); err != nil {
		return fmt.Errorf("the password is set, but old logins could not be ended: %w", err)
	}
	return nil
}
