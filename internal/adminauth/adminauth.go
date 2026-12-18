// Package adminauth is Go-RED's counterpart of Node-RED's adminAuth: users
// with bcrypt password hashes and a permission each, and the access tokens
// (sessions) the server hands out at POST /auth/token. The HTTP side, the
// middleware and the endpoints, lives in cmd/go-red.
//
// Permissions follow Node-RED's two coarse levels: "*" may do everything,
// "read" may only read (GET requests and the WebSocket, which carries no
// writes). Node-RED's finer scopes (flows.read, nodes.write, ...) are not
// supported; a configuration naming one is rejected.
package adminauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// Permission is what a user or token may do.
type Permission string

// The permissions Go-RED knows.
const (
	// PermissionNone grants nothing (no anonymous access).
	PermissionNone Permission = ""
	// PermissionRead allows reading: GET requests and the WebSocket.
	PermissionRead Permission = "read"
	// PermissionAll allows everything.
	PermissionAll Permission = "*"
)

// CanWrite reports whether p allows requests that change something.
func (p Permission) CanWrite() bool { return p == PermissionAll }

// CanRead reports whether p allows reading.
func (p Permission) CanRead() bool { return p == PermissionAll || p == PermissionRead }

// Narrow returns the weaker of p and scope, Node-RED's intersection of a
// user's permissions and the scope a client asks for.
func (p Permission) Narrow(scope Permission) Permission {
	if p == PermissionAll {
		if scope == PermissionRead {
			return PermissionRead
		}
		return PermissionAll
	}
	return p
}

// ParsePermission reads a permission as Node-RED settings write it: "*",
// "read", or a list of them (the strongest wins).
func ParsePermission(v any) (Permission, error) {
	switch v := v.(type) {
	case nil:
		return PermissionNone, nil
	case string:
		switch Permission(strings.TrimSpace(v)) {
		case PermissionAll:
			return PermissionAll, nil
		case PermissionRead:
			return PermissionRead, nil
		case PermissionNone:
			return PermissionNone, nil
		}
		return PermissionNone, fmt.Errorf("unsupported permission %q (use \"*\" or \"read\")", v)
	case []any:
		best := PermissionNone
		for _, item := range v {
			p, err := ParsePermission(item)
			if err != nil {
				return PermissionNone, err
			}
			if p == PermissionAll || (p == PermissionRead && best == PermissionNone) {
				best = p
			}
		}
		return best, nil
	case []string:
		items := make([]any, len(v))
		for i, s := range v {
			items[i] = s
		}
		return ParsePermission(items)
	}
	return PermissionNone, fmt.Errorf("unsupported permission %v", v)
}

// User is one configured user.
type User struct {
	Username string
	// PasswordHash is a bcrypt hash, as Node-RED's settings hold it
	// ("$2a$...", "$2b$..."; HashPassword makes one).
	PasswordHash string
	Permission   Permission
}

// HashPassword returns a bcrypt hash of password for the configuration.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("the password is empty")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 10)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// Users holds the configured users.
type Users struct {
	byName map[string]User
	// dummy is compared against when a user does not exist, so the answer
	// takes as long as for a wrong password.
	dummy []byte
}

// NewUsers checks and indexes users: every one needs a name, a bcrypt hash
// and a permission, and names are unique.
func NewUsers(users []User) (*Users, error) {
	u := &Users{byName: map[string]User{}}
	for _, user := range users {
		if user.Username == "" {
			return nil, errors.New("adminAuth: a user has no username")
		}
		if _, dup := u.byName[user.Username]; dup {
			return nil, fmt.Errorf("adminAuth: user %q is listed twice", user.Username)
		}
		if _, err := bcrypt.Cost([]byte(user.PasswordHash)); err != nil {
			return nil, fmt.Errorf("adminAuth: the password of %q is not a bcrypt hash (go-red -hash-password makes one)", user.Username)
		}
		if user.Permission == PermissionNone {
			return nil, fmt.Errorf("adminAuth: user %q has no permissions", user.Username)
		}
		u.byName[user.Username] = user
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("go-red dummy password"), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	u.dummy = dummy
	return u, nil
}

// Len is the number of users.
func (u *Users) Len() int { return len(u.byName) }

// Authenticate returns the user whose name and password match.
func (u *Users) Authenticate(username, password string) (User, bool) {
	user, ok := u.byName[username]
	if !ok {
		_ = bcrypt.CompareHashAndPassword(u.dummy, []byte(password))
		return User{}, false
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return User{}, false
	}
	return user, true
}

// Lookup returns a user by name.
func (u *Users) Lookup(username string) (User, bool) {
	user, ok := u.byName[username]
	return user, ok
}

// Session is what an access token stands for.
type Session struct {
	Username   string     `json:"user"`
	Permission Permission `json:"permission"`
	Expires    time.Time  `json:"expires"`
}

// Sessions are the issued access tokens. Only a SHA-256 hash of each token
// is kept, in memory and in the sessions file, so the file gives nobody a
// working token.
type Sessions struct {
	mu     sync.Mutex
	path   string
	expiry time.Duration
	byHash map[string]Session
	now    func() time.Time
}

// DefaultExpiry is how long a token lasts unless configured (Node-RED's
// sessionExpiryTime default: 7 days).
const DefaultExpiry = 7 * 24 * time.Hour

// OpenSessions loads the sessions file at path (empty: keep sessions in
// memory only), dropping expired tokens. A missing file is no error; an
// unreadable one is logged and replaced, which only logs everyone out.
func OpenSessions(path string, expiry time.Duration) (*Sessions, error) {
	if expiry <= 0 {
		expiry = DefaultExpiry
	}
	s := &Sessions{path: path, expiry: expiry, byHash: map[string]Session{}, now: time.Now}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	if err := json.Unmarshal(data, &s.byHash); err != nil {
		slog.Warn("the sessions file is unreadable; everyone has to log in again", "file", path, "err", err)
		s.byHash = map[string]Session{}
	}
	s.prune()
	return s, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// prune drops expired sessions; the caller holds mu or owns s.
func (s *Sessions) prune() {
	now := s.now()
	for h, sess := range s.byHash {
		if !now.Before(sess.Expires) {
			delete(s.byHash, h)
		}
	}
}

// save writes the sessions file; the caller holds mu.
func (s *Sessions) save() error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s.byHash, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(s.path, data, 0o600)
}

// Create issues a token for username with permission p and returns it and
// its lifetime.
func (s *Sessions) Create(username string, p Permission) (string, time.Duration, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune()
	s.byHash[hashToken(token)] = Session{Username: username, Permission: p, Expires: s.now().Add(s.expiry)}
	if err := s.save(); err != nil {
		delete(s.byHash, hashToken(token))
		return "", 0, fmt.Errorf("save sessions: %w", err)
	}
	return token, s.expiry, nil
}

// Lookup returns the session of a token that has not expired.
func (s *Sessions) Lookup(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byHash[hashToken(token)]
	if !ok || !s.now().Before(sess.Expires) {
		return Session{}, false
	}
	return sess, true
}

// Revoke ends a token's session; an unknown token is no error.
func (s *Sessions) Revoke(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashToken(token)
	if _, ok := s.byHash[h]; !ok {
		return nil
	}
	delete(s.byHash, h)
	return s.save()
}

// RevokeUsersExcept ends the sessions of users no longer configured, or
// whose permission changed, so a configuration change takes effect at the
// next start without waiting for tokens to expire.
func (s *Sessions) RevokeUsersExcept(users *Users) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for h, sess := range s.byHash {
		user, ok := users.Lookup(sess.Username)
		if !ok || user.Permission.Narrow(sess.Permission) != sess.Permission {
			delete(s.byHash, h)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.save()
}

// Usernames lists the users with a live session, for tests and logs.
func (s *Sessions) Usernames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, sess := range s.byHash {
		if !seen[sess.Username] {
			seen[sess.Username] = true
			out = append(out, sess.Username)
		}
	}
	sort.Strings(out)
	return out
}
