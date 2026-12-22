package main

import (
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectServer is a server with everything a project consists of, on disk.
type projectServer struct {
	t      *testing.T
	e      *engine.FlowEngine
	h      http.Handler
	dir    string
	points *points.Manager
	boards *dashboard.Store
	config Config
}

func newProjectServer(t *testing.T) *projectServer {
	t.Helper()
	cfg := defaultConfig()
	cfg.DataDir = t.TempDir()
	reg := registry.GetGlobalRegistry()
	flows, subflows, err := openFlowStore(cfg, reg)
	require.NoError(t, err)
	data, err := state.OpenDataDir(cfg.DataDir)
	require.NoError(t, err)
	manager, err := points.Open(data)
	require.NoError(t, err)
	boards, err := dashboard.Open(data)
	require.NoError(t, err)
	e := engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100, DefaultTimeout: 5 * time.Second, Points: manager}, reg)
	e.SetFlowStore(flows)
	e.SetSubflowStore(subflows)
	require.NoError(t, e.Start())
	t.Cleanup(func() { e.Stop() })
	h := newRouter(e, reg, nil, routerOptions{WebDir: t.TempDir(), Project: newProject(data.Project()), Credentials: flows.Credentials(), Points: manager, Dashboards: boards, RateLimitPerMinute: 1000})
	return &projectServer{t, e, h, data.Project(), manager, boards, cfg}
}

func (p *projectServer) call(want int, method, path string, body, out any) {
	p.t.Helper()
	w := do(p.t, p.h, method, path, body)
	require.Equal(p.t, want, w.Code, "%s %s: %s", method, path, w.Body.String())
	if out != nil {
		decodeBody(p.t, w, out)
	}
}

func (p *projectServer) code(want int, code, method, path string, body any) {
	p.t.Helper()
	var e dto.ErrorResponse
	p.call(want, method, path, body, &e)
	assert.Equal(p.t, code, e.Code, e.Error)
}

func (p *projectServer) status() (s dto.ProjectStatus) {
	p.t.Helper()
	p.call(200, "GET", "/api/project", nil, &s)
	return s
}

func (p *projectServer) save(message string, files ...string) (v dto.ProjectVersion) {
	p.t.Helper()
	p.call(201, "POST", "/api/project/versions", dto.SaveVersionRequest{Message: message, Files: files}, &v)
	return v
}

func (p *projectServer) current() (c dto.ProjectContent) {
	p.t.Helper()
	p.call(200, "GET", "/api/project/versions/current", nil, &c)
	return c
}

func (p *projectServer) merge(kind, version string, more ...func(*dto.ProjectMergeRequest)) (r dto.ProjectMergeResult) {
	p.t.Helper()
	request := dto.ProjectMergeRequest{Kind: kind, Version: version, Head: p.status().Head}
	for _, f := range more {
		f(&request)
	}
	p.call(200, "POST", "/api/project/merge", request, &r)
	return r
}

func (p *projectServer) flow(id string, nodes map[string]any, more ...any) {
	p.t.Helper()
	if do(p.t, p.h, "GET", "/api/flows/"+id, nil).Code == 404 {
		createFlow(p.t, p.h, id, strings.ToUpper(id))
	}
	body := map[string]any{"nodes": nodes, "connections": []any{}}
	if len(more) > 0 {
		body["connections"] = more
	}
	p.call(200, "PUT", "/api/flows/"+id, body, nil)
}

func function(code string) map[string]any {
	return map[string]any{"id": "f", "type": "function", "name": "calc", "config": map[string]any{"func": code}}
}

func broker(password string) map[string]any {
	return map[string]any{"id": "b", "type": "mqtt-broker", "config": map[string]any{"url": "tcp://127.0.0.1:1", "username": "u", "password": password}}
}

func (p *projectServer) password(flow, node string) any {
	for _, f := range p.e.GetAllFlows() {
		if f.ID == flow && f.Nodes[node] != nil {
			return f.Nodes[node].Config["password"]
		}
	}
	return "no node"
}

func TestProjectBranches(t *testing.T) {
	p := newProjectServer(t)
	s := p.status()
	assert.Equal(t, "main", s.Branch)
	assert.Zero(t, s.Changes)

	p.flow("a", map[string]any{"b": broker("hunter2"), "f": function("return 1")})
	p.call(201, "POST", "/api/points", dto.PointDefinition{Path: "x/y", Kind: "number", Unit: "C"}, nil)
	_, err := p.boards.AddTile("home", "S", "x/y", "")
	require.NoError(t, err)
	assert.Equal(t, 3, p.status().Changes)
	first := p.save("first")
	assert.Zero(t, p.status().Changes)

	// A new branch takes the unsaved changes along.
	p.flow("a", map[string]any{"f": function("return 2")})
	p.flow("extra", map[string]any{"b": broker("other")})
	p.call(201, "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "test/x"}, &s)
	assert.Equal(t, "test/x", s.Branch)
	assert.Equal(t, 2, s.Changes)
	p.code(409, "exists", "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "main"})
	p.code(400, "name", "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "a b"})
	p.code(409, "unsaved", "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"})
	p.save("only one", "flows/extra.json")
	assert.Equal(t, 1, p.status().Changes)
	require.NoError(t, p.points.Replace(nil))
	require.NoError(t, p.boards.Reset("home"))
	p.save("rest")
	before := p.current()
	require.NoError(t, p.e.DeployFlow("extra"))

	// Everything is as it was on the other branch, and back.
	p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"}, &s)
	assert.Zero(t, s.Changes)
	c := p.current()
	require.Len(t, c.Flows, 1)
	assert.Equal(t, "return 1", c.Flows[0].Nodes["f"].Config["func"])
	require.Len(t, c.Points, 1)
	assert.Equal(t, "C", c.Points[0].Unit)
	require.Len(t, c.Dashboards, 1)
	assert.False(t, p.e.IsDeployed("extra"))
	p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "test/x"}, nil)
	assert.Equal(t, before, p.current())
	assert.Equal(t, registry.SecretPlaceholder, p.password("extra", "b"), "the password was kept for it")

	p.code(409, "current", "DELETE", "/api/project/branches/test/x", nil)
	p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"}, nil)
	p.code(409, "unmerged", "DELETE", "/api/project/branches/test/x", nil)
	p.call(200, "DELETE", "/api/project/branches/test/x?force=1", nil, &s)
	assert.Len(t, s.Branches, 1)
	p.call(404, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "test/x"}, nil)

	p.flow("a", map[string]any{"b": broker("hunter2")})
	p.save("later")
	p.call(201, "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "old", From: first.Hash}, &s)
	assert.Equal(t, first.Hash, s.Head)
	assert.Zero(t, s.Changes)
	assert.Len(t, p.current().Flows[0].Nodes, 2)
}

func TestSecretsSurviveSwitching(t *testing.T) {
	p := newProjectServer(t)
	p.flow("a", map[string]any{"f": function("1")})
	p.save("without")
	p.call(201, "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "with"}, nil)
	p.flow("a", map[string]any{"f": function("1"), "b": broker("hunter2")})
	p.save("with")
	files, err := filepath.Glob(filepath.Join(p.dir, "*", "*.json"))
	require.NoError(t, err)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "hunter2")
	}
	for range 2 {
		p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"}, nil)
		assert.Equal(t, "no node", p.password("a", "b"))
		p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "with"}, nil)
		assert.Equal(t, registry.SecretPlaceholder, p.password("a", "b"))
	}
	creds, _, err := openFlowStore(p.config, registry.GetGlobalRegistry())
	require.NoError(t, err)
	assert.Equal(t, "hunter2", creds.Credentials().Flow("a")["b"]["password"])
	assert.Empty(t, creds.Credentials().Flow("parked:a"))
}

func TestProjectMerge(t *testing.T) {
	p := newProjectServer(t)
	p.flow("a", map[string]any{"f": function("return 1"), "g": map[string]any{"id": "g", "type": "debug", "config": map[string]any{}}})
	first := p.save("first")
	p.call(201, "POST", "/api/project/branches", dto.ProjectBranchRequest{Name: "b"}, nil)
	p.flow("a", map[string]any{"f": function("return 2"), "g": map[string]any{"id": "g", "type": "debug", "name": "renamed", "config": map[string]any{}}})
	theirs := p.save("theirs")
	p.call(200, "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "main"}, nil)

	// Nothing of our own: no merge version.
	assert.Len(t, p.merge("merge", theirs.Hash, func(r *dto.ProjectMergeRequest) { r.Preview = true }).After.Flows, 1)
	assert.Equal(t, first.Hash, p.status().Head, "a preview changes nothing")

	p.flow("a", map[string]any{"f": function("return 3"), "g": map[string]any{"id": "g", "type": "debug", "position": map[string]any{"x": 50, "y": 5}, "config": map[string]any{}}})
	p.code(409, "unsaved", "POST", "/api/project/merge", dto.ProjectMergeRequest{Kind: "merge", Version: theirs.Hash, Head: first.Hash})
	ours := p.save("ours")
	p.code(409, "moved", "POST", "/api/project/merge", dto.ProjectMergeRequest{Kind: "merge", Version: theirs.Hash, Head: first.Hash})

	r := p.merge("merge", theirs.Hash)
	assert.Nil(t, r.Version)
	require.Len(t, r.Conflicts, 1)
	c := r.Conflicts[0]
	assert.Equal(t, dto.ProjectConflict{
		Key: "flows/a.json#/nodes/f/config/func", Kind: "flow", ID: "a", Name: "A", ItemKind: "node", ItemID: "f", ItemName: "calc", NodeType: "function",
		Property: "func", Base: "return 1", Ours: "return 3", Theirs: "return 2",
	}, c)
	assert.Equal(t, ours.Hash, p.status().Head)

	settle := func(r *dto.ProjectMergeRequest) {
		r.Resolutions = map[string]dto.ProjectResolution{c.Key: {Use: "custom", Value: "return 5"}}
	}
	r = p.merge("merge", theirs.Hash, settle)
	require.NotNil(t, r.Version)
	assert.Equal(t, theirs.Hash, r.Version.Merged)
	s := p.status()
	assert.Equal(t, r.Version.Hash, s.Head)
	assert.Zero(t, s.Changes)
	nodes := p.current().Flows[0].Nodes
	assert.Equal(t, "return 5", nodes["f"].Config["func"])
	assert.Equal(t, "renamed", nodes["g"].Name)
	assert.Equal(t, 50.0, nodes["g"].Position.X)
	assert.True(t, p.merge("merge", theirs.Hash).UpToDate)

	// Undo, repeat, go back.
	p.flow("a", map[string]any{"f": function("return 5")})
	removed := p.save("removed")
	p.flow("n", map[string]any{})
	p.save("new flow")
	require.NotNil(t, p.merge("revert", removed.Hash).Version)
	content := p.current()
	require.Len(t, content.Flows, 2)
	assert.Contains(t, content.Flows[0].Nodes, "g")
	require.NotNil(t, p.merge("pick", removed.Hash).Version)
	assert.NotContains(t, p.current().Flows[0].Nodes, "g")
	assert.True(t, p.merge("pick", removed.Hash).UpToDate)
	r = p.merge("reset", first.Hash)
	require.NotNil(t, r.Version)
	assert.Equal(t, `Reset to "first"`, r.Version.Message)
	content = p.current()
	require.Len(t, content.Flows, 1)
	assert.Equal(t, "return 1", content.Flows[0].Nodes["f"].Config["func"])
	assert.True(t, p.merge("reset", first.Hash).UpToDate)

	p.call(400, "POST", "/api/project/merge", dto.ProjectMergeRequest{Kind: "x"}, nil)
	p.call(404, "POST", "/api/project/merge", dto.ProjectMergeRequest{Kind: "merge", Version: "x"}, nil)

	var versions []dto.ProjectVersion
	p.call(200, "GET", "/api/project/versions?file=flows/n.json", nil, &versions)
	assert.Len(t, versions, 2)
	p.call(400, "GET", "/api/project/versions?file=../x", nil, nil)
}

func TestSubflowsThatChangeTheirNesting(t *testing.T) {
	p := newProjectServer(t)
	put := func(id string, uses ...string) {
		nodes := map[string]dto.Node{}
		for _, u := range uses {
			nodes["n"+u] = dto.Node{ID: "n" + u, Type: "subflow:" + u, Config: map[string]any{}}
		}
		sf := dto.Subflow{ID: id, Name: id, Nodes: nodes}
		if do(t, p.h, "GET", "/api/subflows/"+id, nil).Code == 404 {
			p.call(201, "POST", "/api/subflows", sf, nil)
			return
		}
		p.call(200, "PUT", "/api/subflows/"+id, sf, nil)
	}
	put("y")
	put("x", "y")
	one := p.save("x has y")
	put("x")
	put("y", "x")
	put("w", "y")
	put("v", "w")
	two := p.save("y has x")
	for _, v := range []dto.ProjectVersion{one, two, one} {
		require.NotNil(t, p.merge("reset", v.Hash).Version)
		assert.Zero(t, p.status().Changes)
	}
	assert.Len(t, p.current().Subflows, 2)
}

// TestRefusedVersionChangesNothing uses a repository somebody broke.
func TestRefusedVersionChangesNothing(t *testing.T) {
	p := newProjectServer(t)
	p.flow("a", map[string]any{"f": function("1")})
	p.save("first")
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@localhost"}, args...)...)
		cmd.Dir = p.dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	broken := func(branch, file, content string) string {
		git("checkout", "-q", "-b", branch, "main")
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(p.dir, file)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(p.dir, file), []byte(content), 0o644))
		git("add", "-A")
		git("commit", "-q", "-m", branch)
		hash := git("rev-parse", "HEAD")
		git("checkout", "-q", "main")
		return hash
	}
	before := p.current()
	recursive := `{"name":"s","nodes":{"n":{"id":"n","type":"subflow:s","config":{}}}}`
	for name, file := range map[string][2]string{
		"text":      {"flows/new.json", "<<<<<<<"},
		"array":     {"flows/new.json", "[]"},
		"shape":     {"flows/new.json", `{"nodes":5}`},
		"recursion": {"subflows/s.json", recursive},
		"point":     {"points/definitions.json", `{"points":[{"path":"/../","kind":"number"}]}`},
		"tile":      {"dashboards/d.json", `{"name":"D","sections":[{"id":"s","tiles":[{"id":"t","size":"giant"}]}]}`},
	} {
		hash := broken(name, file[0], file[1])
		p.code(422, "invalid", "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: name})
		p.code(422, "invalid", "POST", "/api/project/merge", dto.ProjectMergeRequest{Kind: "merge", Version: hash, Head: p.status().Head})
		assert.Equal(t, before, p.current(), name)
		assert.Equal(t, "main", p.status().Branch)
		assert.Empty(t, git("status", "--porcelain"))
	}

	// Files that are no flows are merged too.
	hash := broken("readme", "README.md", "hello\n")
	require.NotNil(t, p.merge("merge", hash).Version)
	assert.FileExists(t, filepath.Join(p.dir, "README.md"))
	other := broken("readme2", "README.md", "you\n")
	git("checkout", "-q", "main")
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "README.md"), []byte("me\n"), 0o644))
	p.code(409, "localfile", "POST", "/api/project/switch", dto.ProjectBranchRequest{Name: "readme2"})
	git("commit", "-q", "-am", "mine")
	r := p.merge("merge", other)
	require.Len(t, r.Conflicts, 1)
	assert.Equal(t, "README.md", r.Conflicts[0].Name)
	r = p.merge("merge", other, func(r *dto.ProjectMergeRequest) {
		r.Resolutions = map[string]dto.ProjectResolution{"README.md#": {Use: "theirs"}}
	})
	require.NotNil(t, r.Version)
	data, err := os.ReadFile(filepath.Join(p.dir, "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "you\n", string(data))
	assert.Empty(t, git("status", "--porcelain"))
}

func TestProjectRemote(t *testing.T) {
	exe, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "flows.git")
	require.NoError(t, exec.Command("git", "init", "-q", "--bare", "-b", "main", repo).Run())
	require.NoError(t, exec.Command("git", "-C", repo, "config", "http.receivepack", "true").Run())
	backend := &cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(exe)), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	if _, err := os.Stat(backend.Path); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); password != "s3cret" || user != "ada" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()

	ada, bob := newProjectServer(t), newProjectServer(t)
	remote := dto.ProjectRemoteRequest{URL: server.URL + "/flows.git", Username: "ada", Token: "wrong"}
	ada.code(502, "auth", "PUT", "/api/project/remote", remote)
	ada.code(409, "noremote", "POST", "/api/project/fetch", nil)
	assert.Nil(t, ada.status().Remote)
	remote.Token = "s3cret"
	ada.flow("a", map[string]any{"b": broker("hunter2"), "f": function("return 1")})
	ada.save("first")
	var s dto.ProjectStatus
	ada.call(200, "PUT", "/api/project/remote", remote, &s)
	assert.True(t, s.Remote.HasToken)
	assert.Equal(t, 1, s.Remote.Ahead)
	assert.NotEmpty(t, s.Remote.FetchedAt)
	assert.NotContains(t, do(t, ada.h, "GET", "/api/project", nil).Body.String(), "s3cret")
	config, err := os.ReadFile(filepath.Join(ada.dir, ".git", "config"))
	require.NoError(t, err)
	assert.NotContains(t, string(config), "s3cret")
	ada.call(200, "POST", "/api/project/push", nil, &s)
	assert.Zero(t, s.Remote.Ahead)

	bob.call(200, "PUT", "/api/project/remote", remote, &s)
	assert.Equal(t, 1, s.Remote.Behind)
	require.NotNil(t, bob.merge("merge", s.Remote.Head).Version)
	assert.Equal(t, s.Remote.Head, bob.status().Head)
	assert.Zero(t, bob.status().Changes)

	// The stored token serves the same server only.
	remote.Token = ""
	bob.call(200, "PUT", "/api/project/remote", remote, nil)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer other.Close()
	bob.code(502, "auth", "PUT", "/api/project/remote", dto.ProjectRemoteRequest{URL: other.URL + "/flows.git", Username: "ada"})
	assert.Equal(t, server.URL+"/flows.git", bob.status().Remote.URL)

	ada.flow("a", map[string]any{"b": broker("hunter2"), "f": function("return 2")})
	ada.save("second")
	ada.call(200, "POST", "/api/project/push", nil, nil)
	bob.flow("new", map[string]any{})
	bob.save("bob")
	bob.code(409, "rejected", "POST", "/api/project/push", nil)
	bob.call(200, "POST", "/api/project/fetch", nil, &s)
	require.NotNil(t, bob.merge("merge", s.Remote.Head).Version)
	bob.call(200, "POST", "/api/project/push", nil, &s)
	assert.Equal(t, []int{0, 0}, []int{s.Remote.Ahead, s.Remote.Behind})
	assert.Len(t, bob.current().Flows, 2)

	bob.call(200, "DELETE", "/api/project/remote", nil, nil)
	assert.Nil(t, bob.status().Remote)
}
