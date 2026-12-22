package history

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"
)

// Errors of branches and remotes.
var (
	ErrBranchName   = errors.New("invalid branch name")
	ErrBranchExists = errors.New("the branch exists already")
	ErrCurrent      = errors.New("this is the current branch")
	ErrUnmerged     = errors.New("the branch has versions that no other branch has")
	ErrNoRemote     = errors.New("the project has no remote repository")
	ErrURL          = errors.New("the address must start with https:// or http://")
	ErrInsecure     = errors.New("a token is only sent over https")
	ErrAuth         = errors.New("the Git server refused the login")
	ErrRepository   = errors.New("the Git server has no such repository")
	ErrUnreachable  = errors.New("the Git server cannot be reached")
	ErrRejected     = errors.New("the remote repository has newer versions")
	ErrRefused      = errors.New("the Git server refused the versions")
)

const (
	origin         = git.DefaultRemoteName
	maxBranchName  = 100
	trackingPrefix = "refs/remotes/" + origin + "/"
)

// Branch is a branch and its newest version.
type Branch struct {
	Name, Head string
	RemoteOnly bool
}

// Status is where the repository stands.
type Status struct {
	Branch   string // empty when a version is checked out instead of a branch
	Head     string
	Branches []Branch
	// Remote is nil without a remote repository.
	Remote *RemoteStatus
}

// RemoteStatus is what the last fetch or push saw of the current branch.
type RemoteStatus struct {
	URL, Head     string
	Ahead, Behind int
}

// Auth is a login at the Git server.
type Auth struct{ Username, Token string }

// Status reads branches and remote.
func (r *Repo) Status() (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Status{Branch: "main", Branches: []Branch{}}
	repo, err := r.open()
	if err != nil {
		return s, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return s, nil
	}
	s.Branch = currentBranch(repo)
	c, err := head(repo)
	if err != nil {
		return s, err
	}
	s.Head = hashOf(c)

	refs, err := repo.References()
	if err != nil {
		return s, err
	}
	remote := map[string]string{}
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() != plumbing.HashReference {
			return nil
		}
		if name, ok := strings.CutPrefix(ref.Name().String(), trackingPrefix); ok {
			remote[name] = ref.Hash().String()
		} else if ref.Name().IsBranch() {
			s.Branches = append(s.Branches, Branch{Name: ref.Name().Short(), Head: ref.Hash().String()})
		}
		return nil
	})
	if err != nil {
		return s, err
	}
	for name, hash := range remote {
		if !slices.ContainsFunc(s.Branches, func(b Branch) bool { return b.Name == name }) {
			s.Branches = append(s.Branches, Branch{Name: name, Head: hash, RemoteOnly: true})
		}
	}
	slices.SortFunc(s.Branches, func(a, b Branch) int { return strings.Compare(a.Name, b.Name) })

	address, ok := remoteURL(repo)
	if !ok {
		return s, nil
	}
	s.Remote = &RemoteStatus{URL: address, Head: remote[s.Branch]}
	s.Remote.Ahead, s.Remote.Behind, err = distance(repo, s.Head, s.Remote.Head)
	return s, err
}

func currentBranch(repo *git.Repository) string {
	ref, err := repo.Reference(plumbing.HEAD, false)
	if err != nil || ref.Type() != plumbing.SymbolicReference {
		return ""
	}
	return ref.Target().Short()
}

// remoteURL leaves out a password somebody wrote into the address.
func remoteURL(repo *git.Repository) (string, bool) {
	remote, err := repo.Remote(origin)
	if err != nil || len(remote.Config().URLs) == 0 {
		return "", false
	}
	address := remote.Config().URLs[0]
	if u, err := url.Parse(address); err == nil && u.User != nil {
		u.User = nil
		address = u.String()
	}
	return address, true
}

// distance counts the versions only a has and those only b has.
func distance(repo *git.Repository, a, b string) (onlyA, onlyB int, err error) {
	if a == b {
		return 0, 0, nil
	}
	reach := func(hash string) (map[plumbing.Hash]bool, error) {
		out := map[plumbing.Hash]bool{}
		if hash == "" {
			return out, nil
		}
		c, err := commit(repo, hash)
		if err != nil {
			return nil, err
		}
		return out, ancestors(c, func(c *object.Commit) error { out[c.Hash] = true; return nil })
	}
	inA, err := reach(a)
	if err != nil {
		return 0, 0, err
	}
	inB, err := reach(b)
	if err != nil {
		return 0, 0, err
	}
	for hash := range inA {
		if !inB[hash] {
			onlyA++
		}
	}
	for hash := range inB {
		if !inA[hash] {
			onlyB++
		}
	}
	return onlyA, onlyB, nil
}

// Version returns a version without its files.
func (r *Repo) Version(hash string) (Version, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, c, err := r.find(hash)
	if err != nil {
		return Version{}, err
	}
	return toVersion(c), nil
}

// Base returns the version two others both come from, "" when there is none.
func (r *Repo) Base(a, b string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a == "" || b == "" {
		return "", nil
	}
	repo, x, err := r.find(a)
	if err != nil {
		return "", err
	}
	y, err := commit(repo, b)
	if err != nil {
		return "", err
	}
	bases, err := x.MergeBase(y)
	if err != nil || len(bases) == 0 {
		return "", err
	}
	return bases[0].Hash.String(), nil
}

func branchRef(name string) (plumbing.ReferenceName, error) {
	ref := plumbing.NewBranchReferenceName(name)
	if name == "" || name == "HEAD" || len(name) > maxBranchName || strings.HasPrefix(name, "-") || ref.Validate() != nil {
		return "", ErrBranchName
	}
	return ref, nil
}

// CreateBranch makes a branch at a version and switches to it. "" is the
// current version; there may be none yet.
func (r *Repo) CreateBranch(name, from string) error {
	ref, err := branchRef(name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.openOrInit()
	if err != nil {
		return err
	}
	c, err := head(repo)
	if err != nil {
		return err
	}
	if from == "" {
		from = hashOf(c)
	}
	if _, err := repo.Reference(ref, false); err == nil || currentBranch(repo) == name {
		return ErrBranchExists
	}
	return r.switchTo(repo, ref, from)
}

// Switch goes to a branch; one only the remote has is created here.
func (r *Repo) Switch(name string) error {
	ref, err := branchRef(name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil {
		return fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return ErrNotFound
	}
	target, err := repo.Reference(ref, true)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		target, err = repo.Reference(plumbing.ReferenceName(trackingPrefix+name), true)
	}
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return r.switchTo(repo, ref, target.Hash().String())
}

// Advance moves the current branch to a version that continues it.
func (r *Repo) Advance(hash string) (Version, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, c, err := r.find(hash)
	if err != nil {
		return Version{}, err
	}
	if err := r.checkout(repo, c); err != nil {
		return Version{}, err
	}
	return toVersion(c), moveHead(repo, c.Hash)
}

func (r *Repo) checkout(repo *git.Repository, c *object.Commit) error {
	now, err := head(repo)
	if err != nil {
		return err
	}
	old, err := entries(now)
	if err != nil {
		return err
	}
	next, err := entries(c)
	if err != nil {
		return err
	}
	if err := r.checkWorktree(repo, old, next); err != nil {
		return err
	}
	return r.updateWorktree(repo, old, next)
}

func (r *Repo) switchTo(repo *git.Repository, ref plumbing.ReferenceName, hash string) error {
	if hash != "" {
		c, err := commit(repo, hash)
		if err != nil {
			return err
		}
		if err := r.checkout(repo, c); err != nil {
			return err
		}
		if err := repo.Storer.SetReference(plumbing.NewHashReference(ref, c.Hash)); err != nil {
			return err
		}
	}
	return repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, ref))
}

// CheckFiles says whether a version with these other files can be written
// (see LocalChangesError), before anything is changed for it.
func (r *Repo) CheckFiles(next Files) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil || repo == nil {
		return err
	}
	c, err := head(repo)
	if err != nil {
		return err
	}
	old, err := entries(c)
	if err != nil {
		return err
	}
	return r.checkWorktree(repo, old, next)
}

// DeleteBranch removes a branch here, not on the remote. Without force it
// refuses to lose versions.
func (r *Repo) DeleteBranch(name string, force bool) error {
	ref, err := branchRef(name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil {
		return fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return ErrNotFound
	}
	target, err := repo.Reference(ref, true)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if currentBranch(repo) == name {
		return ErrCurrent
	}
	if !force {
		kept, err := keptElsewhere(repo, target)
		if err != nil {
			return err
		}
		if !kept {
			return ErrUnmerged
		}
	}
	return repo.Storer.RemoveReference(ref)
}

// keptElsewhere says whether another branch, here or on the remote, has
// everything a branch has.
func keptElsewhere(repo *git.Repository, branch *plumbing.Reference) (bool, error) {
	refs, err := repo.References()
	if err != nil {
		return false, err
	}
	kept := false
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if kept || ref.Type() != plumbing.HashReference || ref.Name() == branch.Name() || !ref.Name().IsBranch() && !ref.Name().IsRemote() {
			return nil
		}
		behind, _, err := distance(repo, branch.Hash().String(), ref.Hash().String())
		kept = behind == 0
		return err
	})
	return kept, err
}

func checkURL(address string, auth *Auth) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ErrURL
	}
	if auth != nil && u.Scheme == "http" && u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return ErrInsecure
	}
	return nil
}

func (a *Auth) method() transport.AuthMethod {
	if a == nil {
		return nil
	}
	name := a.Username
	if name == "" {
		name = "git" // any name does with the tokens of the usual servers
	}
	return &http.BasicAuth{Username: name, Password: a.Token}
}

// SetRemote connects the project to a repository after looking at it, so a
// wrong address or login changes nothing. A project without versions
// continues on the branch the remote has as its main one.
func (r *Repo) SetRemote(ctx context.Context, address string, auth *Auth) error {
	if err := checkURL(address, auth); err != nil {
		return err
	}
	cfg := &config.RemoteConfig{Name: origin, URLs: []string{address}, Fetch: []config.RefSpec{"+refs/heads/*:" + trackingPrefix + "*"}}
	refs, err := git.NewRemote(memory.NewStorage(), cfg).ListContext(ctx, &git.ListOptions{Auth: auth.method()})
	if err != nil && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return remoteError(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.openOrInit()
	if err != nil {
		return err
	}
	if err := removeRemote(repo); err != nil {
		return err
	}
	if _, err := repo.CreateRemote(cfg); err != nil {
		return fmt.Errorf("remote: %w", err)
	}
	if c, err := head(repo); err != nil || c != nil {
		return err
	}
	for _, ref := range refs {
		if ref.Name() == plumbing.HEAD && ref.Type() == plumbing.SymbolicReference && ref.Target().IsBranch() {
			return repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, ref.Target()))
		}
	}
	return nil
}

// RemoveRemote disconnects the project; its versions stay.
func (r *Repo) RemoveRemote() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil || repo == nil {
		return err
	}
	return removeRemote(repo)
}

func removeRemote(repo *git.Repository) error {
	if err := repo.DeleteRemote(origin); err != nil && !errors.Is(err, git.ErrRemoteNotFound) {
		return fmt.Errorf("remote: %w", err)
	}
	refs, err := repo.References()
	if err != nil {
		return err
	}
	var gone []plumbing.ReferenceName
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if strings.HasPrefix(ref.Name().String(), trackingPrefix) {
			gone = append(gone, ref.Name())
		}
		return nil
	})
	for _, name := range gone {
		err = errors.Join(err, repo.Storer.RemoveReference(name))
	}
	return err
}

func (r *Repo) connected(auth *Auth) (*git.Repository, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return nil, ErrNoRemote
	}
	remote, err := repo.Remote(origin)
	if err != nil {
		return nil, ErrNoRemote
	}
	u, err := url.Parse(remote.Config().URLs[0])
	if err != nil {
		return nil, ErrURL
	}
	u.User = nil // a login in the address, set with the git program, still works
	return repo, checkURL(u.String(), auth)
}

// Fetch gets the versions of the remote; it changes no branch. It does not
// block the other methods while it waits for the network.
func (r *Repo) Fetch(ctx context.Context, auth *Auth) error {
	repo, err := r.connected(auth)
	if err != nil {
		return err
	}
	err = repo.FetchContext(ctx, &git.FetchOptions{
		RemoteName: origin, Auth: auth.method(), Prune: true, Tags: git.NoTags,
		RefSpecs: []config.RefSpec{"+refs/heads/*:" + trackingPrefix + "*"},
	})
	if err == nil || errors.Is(err, git.NoErrAlreadyUpToDate) || errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil
	}
	return remoteError(err)
}

// Push sends the current branch. ErrRejected means that the remote has
// versions that have to be fetched and merged first.
func (r *Repo) Push(ctx context.Context, auth *Auth) error {
	repo, err := r.connected(auth)
	if err != nil {
		return err
	}
	branch := currentBranch(repo)
	ref, err := branchRef(branch)
	if err != nil {
		return err
	}
	if _, err := repo.Reference(ref, false); err != nil {
		return ErrNothingToCommit
	}
	err = repo.PushContext(ctx, &git.PushOptions{
		RemoteName: origin, Auth: auth.method(),
		RefSpecs: []config.RefSpec{config.RefSpec(ref.String() + ":" + ref.String())},
	})
	switch {
	case err == nil, errors.Is(err, git.NoErrAlreadyUpToDate):
		return nil
	case errors.Is(err, git.ErrNonFastForwardUpdate), errors.Is(err, git.ErrForceNeeded), strings.Contains(err.Error(), "non-fast-forward"), strings.Contains(err.Error(), "fetch first"):
		return ErrRejected
	case strings.Contains(err.Error(), "command error on "), strings.Contains(err.Error(), string(capability.ReportStatus)):
		return fmt.Errorf("%w: %v", ErrRefused, err)
	}
	return remoteError(err)
}

// remoteError sorts what can go wrong with a Git server. The details are
// for the log.
func remoteError(err error) error {
	kind := ErrUnreachable
	switch {
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed), errors.Is(err, transport.ErrInvalidAuthMethod):
		kind = ErrAuth
	case errors.Is(err, transport.ErrRepositoryNotFound):
		kind = ErrRepository
	}
	return fmt.Errorf("%w: %w", kind, err)
}
