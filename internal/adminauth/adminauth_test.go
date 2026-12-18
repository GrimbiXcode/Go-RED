package adminauth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestParsePermission(t *testing.T) {
	for in, want := range map[any]Permission{"*": PermissionAll, "read": PermissionRead, "": PermissionNone} {
		got, err := ParsePermission(in)
		require.NoError(t, err)
		assert.Equal(t, want, got, in)
	}
	got, err := ParsePermission([]any{"read", "*"})
	require.NoError(t, err)
	assert.Equal(t, PermissionAll, got)
	got, err = ParsePermission([]string{"read"})
	require.NoError(t, err)
	assert.Equal(t, PermissionRead, got)
	_, err = ParsePermission("flows.write")
	assert.Error(t, err, "finer scopes are refused, not silently widened")

	assert.Equal(t, PermissionRead, PermissionAll.Narrow(PermissionRead))
	assert.Equal(t, PermissionAll, PermissionAll.Narrow("*"))
	assert.Equal(t, PermissionRead, PermissionRead.Narrow(PermissionAll), "a scope never widens")
	assert.True(t, PermissionAll.CanWrite())
	assert.False(t, PermissionRead.CanWrite())
	assert.True(t, PermissionRead.CanRead())
	assert.False(t, PermissionNone.CanRead())
}

// nodeREDHash is a hash of "password" made by bcryptjs 2.4.3, the library
// behind Node-RED's `node-red admin hash-pw`, at Node-RED's cost of 8.
const nodeREDHash = "$2a$08$Sb9JIXRMuWsKL2uwaiC/sugpdeBoYFUQwBbfrUnZDPrEJxBf4vc32"

func TestUsersAuthenticate(t *testing.T) {
	hash, err := HashPassword("s3cret")
	require.NoError(t, err)
	cost, err := bcrypt.Cost([]byte(hash))
	require.NoError(t, err)
	assert.Equal(t, 10, cost)

	users, err := NewUsers([]User{
		{Username: "admin", PasswordHash: hash, Permission: PermissionAll},
		{Username: "nr", PasswordHash: nodeREDHash, Permission: PermissionRead},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, users.Len())

	u, ok := users.Authenticate("admin", "s3cret")
	require.True(t, ok)
	assert.Equal(t, PermissionAll, u.Permission)
	_, ok = users.Authenticate("admin", "wrong")
	assert.False(t, ok)
	_, ok = users.Authenticate("nobody", "s3cret")
	assert.False(t, ok)
	u, ok = users.Authenticate("nr", "password")
	assert.True(t, ok, "a hash from Node-RED's settings works")
	assert.Equal(t, PermissionRead, u.Permission)

	_, err = HashPassword("")
	assert.Error(t, err)
}

func TestNewUsersRejectsBadConfig(t *testing.T) {
	for name, users := range map[string][]User{
		"no name":         {{PasswordHash: nodeREDHash, Permission: PermissionAll}},
		"plain password":  {{Username: "a", PasswordHash: "password", Permission: PermissionAll}},
		"no permission":   {{Username: "a", PasswordHash: nodeREDHash}},
		"duplicate users": {{Username: "a", PasswordHash: nodeREDHash, Permission: PermissionAll}, {Username: "a", PasswordHash: nodeREDHash, Permission: PermissionRead}},
	} {
		_, err := NewUsers(users)
		assert.Error(t, err, name)
	}
}

func TestSessionsLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	s, err := OpenSessions(path, time.Hour)
	require.NoError(t, err)
	now := time.Now()
	s.now = func() time.Time { return now }

	token, expiry, err := s.Create("admin", PermissionAll)
	require.NoError(t, err)
	assert.Equal(t, time.Hour, expiry)
	assert.GreaterOrEqual(t, len(token), 40)
	sess, ok := s.Lookup(token)
	require.True(t, ok)
	assert.Equal(t, "admin", sess.Username)
	assert.Equal(t, PermissionAll, sess.Permission)
	_, ok = s.Lookup("forged")
	assert.False(t, ok)
	_, ok = s.Lookup("")
	assert.False(t, ok)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), token, "only a hash of the token is stored")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// A restart keeps the session.
	again, err := OpenSessions(path, time.Hour)
	require.NoError(t, err)
	again.now = s.now
	_, ok = again.Lookup(token)
	assert.True(t, ok)

	// Expiry.
	now = now.Add(time.Hour)
	_, ok = s.Lookup(token)
	assert.False(t, ok)

	// Revoke.
	now = now.Add(-time.Hour)
	other, _, err := s.Create("reader", PermissionRead)
	require.NoError(t, err)
	require.NoError(t, s.Revoke(other))
	_, ok = s.Lookup(other)
	assert.False(t, ok)
	require.NoError(t, s.Revoke("unknown"))
}

func TestSessionsFollowTheConfiguredUsers(t *testing.T) {
	s, err := OpenSessions("", 0)
	require.NoError(t, err)
	assert.Equal(t, DefaultExpiry, s.expiry)
	keep, _, _ := s.Create("admin", PermissionAll)
	narrowed, _, _ := s.Create("demoted", PermissionAll)
	gone, _, _ := s.Create("removed", PermissionRead)

	users, err := NewUsers([]User{
		{Username: "admin", PasswordHash: nodeREDHash, Permission: PermissionAll},
		{Username: "demoted", PasswordHash: nodeREDHash, Permission: PermissionRead},
	})
	require.NoError(t, err)
	require.NoError(t, s.RevokeUsersExcept(users))
	_, ok := s.Lookup(keep)
	assert.True(t, ok)
	_, ok = s.Lookup(narrowed)
	assert.False(t, ok, "a user whose permission shrank logs in again")
	_, ok = s.Lookup(gone)
	assert.False(t, ok)
	assert.Equal(t, []string{"admin"}, s.Usernames())
}

func TestBrokenSessionsFileLogsEveryoneOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	require.NoError(t, os.WriteFile(path, []byte("{broken"), 0o600))
	s, err := OpenSessions(path, time.Hour)
	require.NoError(t, err)
	assert.Empty(t, s.Usernames())
	_, _, err = s.Create("a", PermissionAll)
	require.NoError(t, err)
	raw, _ := os.ReadFile(path)
	assert.True(t, strings.HasPrefix(string(raw), "{"))
}
