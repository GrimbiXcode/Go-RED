package adminauth

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlowRights(t *testing.T) {
	for in, want := range map[string]Permission{
		"read,develop":                          "develop",
		"deploy develop":                        "develop,deploy",
		"deploy:b,deploy:a,deploy:b":            "deploy:a,deploy:b",
		"develop:a,develop":                     "develop",
		"develop:a,dashboard:x":                 "develop:a", // reading includes looking
		"develop:a,dashboard:x:operate":         "develop:a,dashboard:x:operate",
		"*,develop:a":                           "*",
		"read,deploy:Halle-1,develop:hall_2":    "develop:hall_2,deploy:Halle-1",
		"dashboard:home:operate,dashboard:home": "dashboard:home:operate",
	} {
		p, err := ParsePermission(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, p, in)
	}
	for _, bad := range []string{"develop:", "deploy:a:b", "develop:-a", "admin", "deploy:ä", "read:a", "develop:a:operate", "flows.write"} {
		_, err := ParsePermission(bad)
		assert.Error(t, err, bad)
	}

	p := Permission("develop,deploy:hall")
	assert.True(t, p.CanRead())
	assert.False(t, p.CanWrite())
	assert.True(t, p.CanView("home"))
	assert.False(t, p.CanOperate("home"))
	assert.True(t, p.Develop().Covers(""))
	assert.True(t, p.Develop().Covers("any"))
	assert.True(t, p.Deploy().Covers("hall"))
	assert.False(t, p.Deploy().Covers(""))
	assert.False(t, p.Deploy().Covers("other"))
	assert.True(t, PermissionAll.Develop().All && PermissionAll.Deploy().All)
	for _, none := range []Permission{"", "read", "dashboard:home:operate", "develop:!"} {
		assert.True(t, none.Develop().None() && none.Deploy().None(), string(none))
	}
}

func TestNarrowFlowRights(t *testing.T) {
	for _, tc := range []struct{ user, scope, want Permission }{
		{"develop,deploy", "read", "read"},
		{"develop,deploy", "develop:a", "develop:a"},
		{"develop:a,develop:b,deploy:b", "develop:b,deploy", "develop:b,deploy:b"},
		{"develop:a", "deploy:a", "read"},
		{"develop:a", "*", "develop:a"},
		{"*", "deploy:a", "deploy:a"},
		{"develop", "dashboard:home:operate", "dashboard:home"},
		{"dashboard:home:operate", "develop", "dashboard:home"},
	} {
		assert.Equal(t, tc.want, tc.user.Narrow(tc.scope), "%s and %s", tc.user, tc.scope)
	}
}

func TestAreas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "areas.json")
	a, err := OpenAreas(path)
	require.NoError(t, err)
	assert.Empty(t, a.Of("f"))
	require.NoError(t, a.Set("f", "hall"))
	require.NoError(t, a.Set("g", "hall"))
	require.NoError(t, a.Set("g", ""))
	assert.Error(t, a.Set("f", "not good"))

	a, err = OpenAreas(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"f": "hall"}, a.All())

	for _, broken := range []string{"{", `{"flows":{}}`, `{"schemaVersion":1,"flows":{"f":"a b"}}`} {
		require.NoError(t, os.WriteFile(path, []byte(broken), 0o600))
		_, err = OpenAreas(path)
		assert.Error(t, err, broken)
	}
}

func TestRevokeUserExcept(t *testing.T) {
	s, err := OpenSessions("", 0)
	require.NoError(t, err)
	keep, _, err := s.Create("anna", "read")
	require.NoError(t, err)
	gone, _, err := s.Create("anna", "read")
	require.NoError(t, err)
	other, _, err := s.Create("ben", "read")
	require.NoError(t, err)
	require.NoError(t, s.RevokeUserExcept("anna", keep))
	for token, want := range map[string]bool{keep: true, gone: false, other: true} {
		_, ok := s.Lookup(token)
		assert.Equal(t, want, ok)
	}
}
