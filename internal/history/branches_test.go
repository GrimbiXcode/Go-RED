package history

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRepo(t *testing.T) *Repo {
	t.Helper()
	return New(filepath.Join(t.TempDir(), "project"), "flows")
}

func save(t *testing.T, r *Repo, content string, more ...func(*Save)) Version {
	t.Helper()
	s := Save{Files: Snapshot{"flows/a.json": []byte(content)}, Message: content, Author: "ada"}
	for _, f := range more {
		f(&s)
	}
	v, err := r.Commit(s)
	require.NoError(t, err)
	return v
}

func status(t *testing.T, r *Repo) Status {
	t.Helper()
	s, err := r.Status()
	require.NoError(t, err)
	return s
}

// gitCmd runs the real git, which has to understand what this package writes.
func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	cmd := exec.Command("git", append([]string{"-c", "user.name=git", "-c", "user.email=git@localhost"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func TestBranchesAndMerges(t *testing.T) {
	r := newRepo(t)
	assert.Equal(t, Status{Branch: "main", Branches: []Branch{}}, status(t, r))
	first := save(t, r, "1")
	require.NoError(t, r.CreateBranch("feature/x", ""))
	assert.ErrorIs(t, r.CreateBranch("main", ""), ErrBranchExists)
	for _, name := range []string{"", "HEAD", "-x", "a b", "a..b", "x.lock", "../x", strings.Repeat("x", 200)} {
		assert.ErrorIs(t, r.CreateBranch(name, ""), ErrBranchName, name)
	}
	second := save(t, r, "2")
	s := status(t, r)
	assert.Equal(t, "feature/x", s.Branch)
	assert.Equal(t, []Branch{{Name: "feature/x", Head: second.Hash}, {Name: "main", Head: first.Hash}}, s.Branches)

	require.NoError(t, r.Switch("main"))
	data, err := os.ReadFile(filepath.Join(r.dir, "flows", "a.json"))
	require.NoError(t, err)
	assert.Equal(t, "1", string(data))
	assert.ErrorIs(t, r.Switch("nothing"), ErrNotFound)
	assert.ErrorIs(t, r.DeleteBranch("main", true), ErrCurrent)
	assert.ErrorIs(t, r.DeleteBranch("feature/x", false), ErrUnmerged)

	third := save(t, r, "3")
	base, err := r.Base(third.Hash, second.Hash)
	require.NoError(t, err)
	assert.Equal(t, first.Hash, base)
	stale := first.Hash
	_, err = r.Commit(Save{Files: Snapshot{}, Message: "x", Author: "ada", Head: &stale})
	assert.ErrorIs(t, err, ErrMoved)
	merged := save(t, r, "3", func(s *Save) { s.Merged = second.Hash })
	assert.Equal(t, third.Hash, merged.Parent)
	assert.Equal(t, second.Hash, merged.Merged)
	require.NoError(t, r.DeleteBranch("feature/x", false))

	hashes := func(o LogOptions) (out []string) {
		o.Limit = 10
		versions, err := r.Log(o)
		require.NoError(t, err)
		for _, v := range versions {
			out = append(out, v.Message)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"3", "3", "2", "1"}, hashes(LogOptions{}))
	assert.ElementsMatch(t, []string{"3", "2", "1"}, hashes(LogOptions{File: "flows/a.json"}), "the merge changed nothing itself")
	assert.Empty(t, hashes(LogOptions{File: "flows/b.json"}))
	assert.Equal(t, []string{"2", "1"}, hashes(LogOptions{Head: second.Hash}))

	assert.Empty(t, gitCmd(t, r.dir, "status", "--porcelain"))
	gitCmd(t, r.dir, "fsck", "--strict")
}

func TestOtherFilesAreKept(t *testing.T) {
	r := newRepo(t)
	save(t, r, "1")
	write := func(name, content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(r.dir, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o644))
	}
	write("README.md", "one")
	write("docs/a.txt", "a")
	write("flows/notes.txt", "n")
	gitCmd(t, r.dir, "add", "-A")
	gitCmd(t, r.dir, "commit", "-m", "files")
	v := save(t, r, "2")
	files, err := r.Files(v.Hash)
	require.NoError(t, err)
	assert.Len(t, files, 4)
	assert.Equal(t, "one", string(r.Read(files["README.md"])))

	// Going back removes them, and takes care of what was edited.
	require.NoError(t, r.CreateBranch("old", v.Parent))
	gitCmd(t, r.dir, "rm", "-r", "README.md", "docs")
	gitCmd(t, r.dir, "commit", "-m", "gone")
	assert.NoDirExists(t, filepath.Join(r.dir, "docs"))
	write("README.md", "mine")
	assert.Equal(t, LocalChangesError{"README.md"}, r.Switch("main"))
	assert.Equal(t, "old", status(t, r).Branch)
	write("README.md", "one")
	require.NoError(t, r.Switch("main"))
	assert.FileExists(t, filepath.Join(r.dir, "docs", "a.txt"))
	assert.Empty(t, gitCmd(t, r.dir, "status", "--porcelain"))
}

func TestHostileNamesStayOutOfTheWorktree(t *testing.T) {
	plain := File{Mode: filemode.Regular}
	for _, name := range []string{"../x", ".git/config", "a/.GIT/hooks/x", ".git./x", "git~1/x", `a\b`, "c:x", "/x", "a//b", ""} {
		assert.False(t, inWorktree(name, plain), name)
	}
	assert.True(t, inWorktree("docs/.gitignore", plain))
	assert.False(t, inWorktree("link", File{Mode: filemode.Symlink}))
	assert.False(t, inWorktree("module", File{Mode: filemode.Submodule}))
}

// gitServer serves bare repositories over HTTP, with a login.
func gitServer(t *testing.T) (address, root string) {
	t.Helper()
	root = t.TempDir()
	gitCmd(t, root, "init", "--bare", "-b", "trunk", "flows.git")
	gitCmd(t, filepath.Join(root, "flows.git"), "config", "http.receivepack", "true")
	path := filepath.Join(gitCmd(t, root, "--exec-path"), "git-http-backend")
	if _, err := os.Stat(path); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	backend := &cgi.Handler{Path: path, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, password, _ := req.BasicAuth(); password != "secret" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)
	return server.URL, root
}

func TestRemote(t *testing.T) {
	address, root := gitServer(t)
	ctx := context.Background()
	auth := &Auth{Token: "secret"}
	ada, bob := newRepo(t), newRepo(t)

	assert.ErrorIs(t, ada.Fetch(ctx, nil), ErrNoRemote)
	assert.ErrorIs(t, ada.SetRemote(ctx, address+"/flows.git", &Auth{Token: "wrong"}), ErrAuth)
	assert.ErrorIs(t, ada.SetRemote(ctx, address+"/other.git", auth), ErrRepository)
	assert.ErrorIs(t, ada.SetRemote(ctx, "http://127.0.0.1:1/x.git", nil), ErrUnreachable)
	assert.ErrorIs(t, ada.SetRemote(ctx, "http://git.example.com/x.git", auth), ErrInsecure)
	for _, bad := range []string{"", "file:///etc", "/tmp/x", "ssh://git@host/x", "git@host:x", "https://user:pw@host/x", "ext::sh"} {
		assert.ErrorIs(t, ada.SetRemote(ctx, bad, nil), ErrURL, bad)
	}
	assert.Nil(t, status(t, ada).Remote)

	// The first one brings the flows, the second one starts from them.
	require.NoError(t, ada.SetRemote(ctx, address+"/flows.git", auth))
	require.NoError(t, ada.Fetch(ctx, auth))
	first := save(t, ada, "1")
	branch := status(t, ada).Branch
	require.NoError(t, ada.Push(ctx, auth))
	require.NoError(t, ada.Push(ctx, auth))
	assert.Equal(t, &RemoteStatus{URL: address + "/flows.git", Head: first.Hash}, status(t, ada).Remote)
	gitCmd(t, filepath.Join(root, "flows.git"), "symbolic-ref", "HEAD", "refs/heads/"+branch)

	require.NoError(t, bob.SetRemote(ctx, address+"/flows.git", auth))
	require.NoError(t, bob.Fetch(ctx, auth))
	s := status(t, bob)
	assert.Equal(t, branch, s.Branch)
	assert.Equal(t, 1, s.Remote.Behind)
	v, err := bob.Advance(first.Hash)
	require.NoError(t, err)
	assert.Equal(t, first, v)
	assert.Empty(t, gitCmd(t, bob.dir, "status", "--porcelain"))

	// Both go on.
	save(t, ada, "2")
	require.NoError(t, ada.Push(ctx, auth))
	mine := save(t, bob, "3")
	assert.ErrorIs(t, bob.Push(ctx, auth), ErrRejected)
	require.NoError(t, bob.Fetch(ctx, auth))
	s = status(t, bob)
	assert.Equal(t, []int{1, 1}, []int{s.Remote.Ahead, s.Remote.Behind})
	assert.Equal(t, mine.Hash, s.Head, "fetching changes no branch")
	save(t, bob, "3", func(o *Save) { o.Merged = s.Remote.Head })
	require.NoError(t, bob.Push(ctx, auth))
	assert.Zero(t, status(t, bob).Remote.Ahead)

	// A branch of the remote can be used here, and goes when it is gone.
	require.NoError(t, bob.CreateBranch("extra", ""))
	require.NoError(t, bob.Push(ctx, auth))
	require.NoError(t, ada.Fetch(ctx, auth))
	assert.Contains(t, status(t, ada).Branches, Branch{Name: "extra", Head: status(t, bob).Head, RemoteOnly: true})
	require.NoError(t, ada.Switch("extra"))
	assert.Equal(t, status(t, bob).Head, status(t, ada).Head)

	// A server that says no.
	hook := filepath.Join(root, "flows.git", "hooks", "pre-receive")
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755))
	save(t, ada, "4")
	assert.ErrorIs(t, ada.Push(ctx, auth), ErrRefused)

	gitCmd(t, ada.dir, "remote", "set-url", "origin", "https://user:pw@host/x.git")
	assert.Equal(t, "https://host/x.git", status(t, ada).Remote.URL)
	require.NoError(t, ada.RemoveRemote())
	s = status(t, ada)
	assert.Nil(t, s.Remote)
	assert.Len(t, s.Branches, 2)
}
