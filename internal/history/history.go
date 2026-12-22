// Package history keeps versions of the flows in a Git repository: what
// Node-RED calls a project. A version is a set of files (a Snapshot); what
// they contain is up to the caller. The repository is an ordinary one with a
// worktree, so the git command line can read it, add a remote and push it.
// It is written in Go (go-git) and needs no git installation.
package history

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

var (
	// ErrNothingToCommit is returned by Commit when nothing changed.
	ErrNothingToCommit = errors.New("nothing changed since the last version")
	// ErrNotFound is returned for a version that does not exist.
	ErrNotFound = errors.New("version not found")
)

// Snapshot maps slash-separated paths to file contents.
type Snapshot map[string][]byte

// Version is one commit.
type Version struct {
	Hash, Parent, Message, Author string
	Time                          time.Time
}

// ChangeKind says how a file differs.
type ChangeKind string

// Kinds of changes.
const (
	Added    ChangeKind = "added"
	Removed  ChangeKind = "removed"
	Modified ChangeKind = "changed"
)

// Change is one file that differs between two snapshots.
type Change struct {
	Path string
	Kind ChangeKind
}

// Repo is the repository. It owns the folders given to New: a commit makes
// them equal to the snapshot. Other files (a README, say) are left alone.
type Repo struct {
	dir     string
	folders []string
	mu      sync.Mutex
}

// New returns the repository at dir, which the first commit creates.
// Snapshot paths have to be inside one of the folders.
func New(dir string, folders ...string) *Repo { return &Repo{dir: dir, folders: folders} }

// open returns nil without an error when there is no repository yet.
func (r *Repo) open() (*git.Repository, error) {
	repo, err := git.PlainOpen(r.dir)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, nil
	}
	return repo, err
}

func (r *Repo) owns(path string) bool {
	return fs.ValidPath(path) && !strings.Contains(path, `\`) &&
		slices.ContainsFunc(r.folders, func(f string) bool { return strings.HasPrefix(path, f+"/") })
}

// head returns the current commit, nil when there is none.
func head(repo *git.Repository) (*object.Commit, error) {
	ref, err := repo.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return repo.CommitObject(ref.Hash())
}

func toVersion(c *object.Commit) Version {
	v := Version{Hash: c.Hash.String(), Message: strings.TrimSpace(c.Message), Author: c.Author.Name, Time: c.Author.When.UTC()}
	if len(c.ParentHashes) > 0 {
		v.Parent = c.ParentHashes[0].String()
	}
	return v
}

func (r *Repo) files(c *object.Commit) (Snapshot, error) {
	out := Snapshot{}
	if c == nil {
		return out, nil
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	err = tree.Files().ForEach(func(f *object.File) error {
		if !r.owns(f.Name) || !f.Mode.IsRegular() {
			return nil
		}
		reader, err := f.Reader()
		if err != nil {
			return err
		}
		defer reader.Close()
		data, err := io.ReadAll(reader)
		out[f.Name] = data
		return err
	})
	return out, err
}

// Diff lists the files that differ, sorted by path.
func Diff(before, after Snapshot) []Change {
	changes := []Change{}
	for path, data := range after {
		if old, ok := before[path]; !ok {
			changes = append(changes, Change{path, Added})
		} else if !bytes.Equal(old, data) {
			changes = append(changes, Change{path, Modified})
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changes = append(changes, Change{path, Removed})
		}
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return changes
}

// Log returns up to limit versions, newest first, starting after the
// version with the hash after ("" for the newest).
func (r *Repo) Log(after string, limit int) ([]Version, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Version{}
	repo, err := r.open()
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return out, nil
	}
	var c *object.Commit
	if after == "" {
		c, err = head(repo)
	} else if c, err = commit(repo, after); err == nil {
		c, err = parent(c)
	}
	for ; err == nil && c != nil && len(out) < limit; c, err = parent(c) {
		out = append(out, toVersion(c))
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func parent(c *object.Commit) (*object.Commit, error) {
	if c.NumParents() == 0 {
		return nil, nil
	}
	p, err := c.Parent(0)
	if errors.Is(err, object.ErrParentNotFound) || errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, nil // a shallow clone ends here
	}
	return p, err
}

func commit(repo *git.Repository, hash string) (*object.Commit, error) {
	if !plumbing.IsHash(hash) {
		return nil, ErrNotFound
	}
	c, err := repo.CommitObject(plumbing.NewHash(hash))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, ErrNotFound
	}
	return c, err
}

// Get returns a version and its files.
func (r *Repo) Get(hash string) (Version, Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil {
		return Version{}, nil, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return Version{}, nil, ErrNotFound
	}
	c, err := commit(repo, hash)
	if err != nil {
		return Version{}, nil, err
	}
	files, err := r.files(c)
	return toVersion(c), files, err
}

// Commit saves a snapshot as a new version on the current branch.
func (r *Repo) Commit(now Snapshot, message, author string) (Version, error) {
	for path := range now {
		if !r.owns(path) {
			return Version{}, fmt.Errorf("invalid path %q", path)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err == nil && repo == nil {
		repo, err = git.PlainInitWithOptions(r.dir, &git.PlainInitOptions{
			InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
		})
	}
	if err != nil {
		return Version{}, fmt.Errorf("open history: %w", err)
	}
	c, err := head(repo)
	if err != nil {
		return Version{}, fmt.Errorf("read history: %w", err)
	}
	old, err := r.files(c)
	if err != nil {
		return Version{}, fmt.Errorf("read version: %w", err)
	}
	changes := Diff(old, now)
	if len(changes) == 0 {
		return Version{}, ErrNothingToCommit
	}
	tree, err := repo.Worktree()
	if err != nil {
		return Version{}, fmt.Errorf("open worktree: %w", err)
	}
	if err := r.write(now); err != nil {
		return Version{}, fmt.Errorf("write version: %w", err)
	}
	for _, change := range changes {
		if change.Kind == Removed {
			_, err = tree.Remove(change.Path)
		} else {
			err = tree.AddWithOptions(&git.AddOptions{Path: change.Path, SkipStatus: true})
		}
		if err != nil {
			return Version{}, fmt.Errorf("stage %s: %w", change.Path, err)
		}
	}
	signature := &object.Signature{Name: author, Email: "go-red@localhost", When: time.Now()}
	hash, err := tree.Commit(message, &git.CommitOptions{Author: signature, Committer: signature})
	if err != nil {
		return Version{}, fmt.Errorf("commit: %w", err)
	}
	c, err = repo.CommitObject(hash)
	if err != nil {
		return Version{}, fmt.Errorf("read version: %w", err)
	}
	return toVersion(c), nil
}

// write writes the snapshot's files into the worktree. os.Root keeps every
// path inside it, even through a symbolic link a pulled commit brought.
func (r *Repo) write(now Snapshot) error {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for path, data := range now {
		name := filepath.FromSlash(path)
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := root.WriteFile(name, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
