package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
)

// The login endpoints follow Node-RED's (docs/PROTOCOL.md, "Users"):
// GET /auth/login says how to log in, POST /auth/token trades a user name
// and password for an access token (OAuth 2 password grant), POST
// /auth/revoke ends a token. They are public; the token is then sent as
// "Authorization: Bearer <token>" like the static -auth-token.

// loginClients are the client_id values Node-RED accepts.
var loginClients = map[string]bool{"node-red-editor": true, "node-red-admin": true}

// handleLogin answers GET /auth/login: the prompts of the credentials
// login when users are configured, an empty object when there are none
// (Node-RED's answer for "no login needed"; a static token is then asked
// for only when a request is refused).
func (a *authenticator) handleLogin(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.users.Load() == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	out := map[string]any{
		"type": "credentials",
		"prompts": []map[string]string{
			{"id": "username", "type": "text", "label": "user.username"},
			{"id": "password", "type": "password", "label": "user.password"},
		},
	}
	if a.oidc != nil {
		if a.users.Load().Len() == 0 {
			out["type"] = "strategy"
			out["prompts"] = []map[string]string{{"type": "button", "label": a.oidc.cfg.Name, "url": oidcLoginPath}}
		}
		out["oidc"] = map[string]string{"name": a.oidc.cfg.Name, "url": oidcLoginPath}
	}
	writeJSON(w, http.StatusOK, out)
}

// viaOIDC serves h if the server has an OIDC provider.
func (a *authenticator) viaOIDC(h func(*oidcAuth, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a == nil || a.oidc == nil {
			writeError(w, http.StatusNotFound, "no sign-in provider is configured")
			return
		}
		h(a.oidc, w, r)
	}
}

// loginForm reads the fields of a token or revoke request, sent as a form
// (as Node-RED's clients do) or as a JSON object.
func loginForm(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	fields := map[string]string{}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "application/json" {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, false
		}
		for k, v := range body {
			if s, ok := v.(string); ok {
				fields[k] = s
			}
		}
		return fields, true
	}
	if err := r.ParseForm(); err != nil {
		return nil, false
	}
	for k := range r.PostForm {
		fields[k] = r.PostForm.Get(k)
	}
	return fields, true
}

// handleToken answers POST /auth/token with
// {access_token, expires_in, token_type} for a valid user name and password.
// The token's permission is the user's, narrowed to the requested scope
// ("read" asks for less).
func (a *authenticator) handleToken(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.users.Load() == nil || a.users.Load().Len() == 0 {
		writeError(w, http.StatusNotFound, "no users are configured")
		return
	}
	fields, ok := loginForm(w, r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !loginClients[fields["client_id"]] {
		writeError(w, http.StatusBadRequest, "unknown client_id")
		return
	}
	if fields["grant_type"] != "password" {
		writeError(w, http.StatusBadRequest, "unsupported grant_type")
		return
	}
	scope := adminauth.PermissionAll
	if s := strings.TrimSpace(fields["scope"]); s != "" {
		p, err := adminauth.ParsePermission(s)
		if err != nil || p == adminauth.PermissionNone {
			writeError(w, http.StatusBadRequest, "unsupported scope")
			return
		}
		scope = p
	}
	user, ok := a.users.Load().Authenticate(fields["username"], fields["password"])
	if !ok {
		slog.Warn("login failed", "user", sanitizeString(fields["username"]), "client", clientKey(r))
		a.failedLogin(r, fields["username"])
		writeError(w, http.StatusForbidden, "invalid user name or password")
		return
	}
	a.loggedIn(r, "login", user.Username, audit.OK, nil)
	a.startSession(w, user, user.Permission.Narrow(scope))
}

// startSession answers with a new access token of user.
func (a *authenticator) startSession(w http.ResponseWriter, user adminauth.User, p adminauth.Permission) {
	token, expiry, err := a.sessions.Create(user.Username, p)
	if err != nil {
		slog.Error("failed to create a session", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// A password or rights that changed while this was going on.
	if now, ok := a.users.Load().Lookup(user.Username); !ok || now != user {
		_ = a.sessions.Revoke(token)
		writeError(w, http.StatusForbidden, "invalid user name or password")
		return
	}
	slog.Info("login", "user", user.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": token,
		"expires_in":   int(expiry.Seconds()),
		"token_type":   "Bearer",
	})
}

// handleRevoke answers POST /auth/revoke: the token in the body (or, if
// there is none, the one the request is sent with) stops working. For a login
// through the OIDC provider, logoutUrl says where the browser signs out there.
func (a *authenticator) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	fields, ok := loginForm(w, r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	token := fields["token"]
	if token == "" {
		token = tokenFromRequest(r)
	}
	a.loggedOut(r, token)
	err := a.devices.RevokeToken(token)
	if errors.Is(err, adminauth.ErrNoDevice) {
		err = nil
		if a.sessions != nil {
			err = a.sessions.Revoke(token)
		}
	}
	if err != nil {
		slog.Error("failed to revoke a session", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := map[string]any{}
	if a.oidc != nil {
		if to := a.oidc.end(token); to != "" {
			out["logoutUrl"] = to
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// openOIDC prepares sign-in through a provider; nil if none is configured.
func openOIDC(config Config) (*oidcAuth, error) {
	if config.AdminAuth == nil || config.AdminAuth.OIDC == nil {
		return nil, nil
	}
	settings, err := config.AdminAuth.OIDC.settings()
	if err != nil {
		return nil, err
	}
	return newOIDCAuth(settings, config.AdminAuth.sessionExpiry()), nil
}

// devicesFile is where the paired devices live, in the data directory.
const devicesFile = ".devices.json"

// sessionsFile is where the logins live, in the data directory (Node-RED
// keeps them in .sessions.json of its user directory too).
const sessionsFile = ".sessions.json"

// openAdminAuth builds the users and their sessions from the adminAuth
// configuration, or without one from the users created through Go-RED
// (setup.go); all nil without either. Sessions of users that are gone, or
// whose permission shrank, end here.
func openAdminAuth(config Config) (*adminauth.Users, *adminauth.Sessions, adminauth.Permission, error) {
	var users *adminauth.Users
	anonymous, expiry := adminauth.PermissionNone, adminauth.DefaultExpiry
	if config.AdminAuth != nil {
		var err error
		if users, anonymous, err = config.AdminAuth.users(); err != nil {
			return nil, nil, "", err
		}
		expiry = config.AdminAuth.sessionExpiry()
	} else {
		stored, err := adminauth.LoadUsers(filepath.Join(config.DataDir, usersFile))
		if err != nil {
			return nil, nil, "", err
		}
		if stored == nil || config.NoAuth {
			return nil, nil, adminauth.PermissionNone, nil
		}
		if users, err = adminauth.NewUsers(stored); err != nil {
			return nil, nil, "", err
		}
	}
	sessions, err := adminauth.OpenSessions(filepath.Join(config.DataDir, sessionsFile), expiry)
	if err != nil {
		return nil, nil, "", err
	}
	if err := sessions.RevokeUsersExcept(users); err != nil {
		return nil, nil, "", err
	}
	slog.Info("users configured", "users", users.Len(), "anonymous", string(anonymous))
	return users, sessions, anonymous, nil
}

// hashPasswordFromStdin reads one line and returns its bcrypt hash
// (-hash-password); the password never appears on the command line.
func hashPasswordFromStdin(in io.Reader) (string, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return adminauth.HashPassword(strings.TrimRight(line, "\r\n"))
}
