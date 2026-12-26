// Package history keeps versions of the flows in a Git repository: what
// Node-RED calls a project. A version is a set of files (a Snapshot); what
// they contain is up to the caller. The repository is an ordinary one with a
// worktree, so the git command line can read it, add a remote and push it.
// It is written in Go (go-git) and needs no git installation. The current
// state of the flows is not the worktree but the engine's: the worktree only
// follows the newest version.
package history

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

var (
	// ErrNothingToCommit is returned by Commit when nothing changed.
	ErrNothingToCommit = errors.New("nothing changed since the last version")
	// ErrNotFound is returned for a version that does not exist.
	ErrNotFound = errors.New("version not found")
	// ErrMoved is returned by Commit when the branch is not where Save.Head
	// says any more.
	ErrMoved = errors.New("the project has a newer version")
)

// Snapshot maps slash-separated paths to file contents.
type Snapshot map[string][]byte

// Version is one commit.
type Version struct {
	Hash, Parent, Message, Author string
	// Merged is the second parent of a merge.
	Merged string
	Time   time.Time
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

// _shared.json holds the shared config nodes (engine.SharedFlowID).
var fileName = regexp.MustCompile(`^(_shared|[A-Za-z0-9][A-Za-z0-9_-]{0,127})\.json$`)

// Owns says whether path is a file of the project. The others in the
// repository, a README for example, are kept as they are.
func (r *Repo) Owns(path string) bool {
	folder, name, _ := strings.Cut(path, "/")
	return slices.Contains(r.folders, folder) && fileName.MatchString(name)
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
	if len(c.ParentHashes) > 1 {
		v.Merged = c.ParentHashes[1].String()
	}
	return v
}

func (r *Repo) files(repo *git.Repository, c *object.Commit) (Snapshot, error) {
	out := Snapshot{}
	all, err := entries(c)
	if err != nil {
		return nil, err
	}
	for path, f := range all {
		if !r.Owns(path) || !f.regular() {
			continue
		}
		if out[path], err = readBlob(repo, f); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return out, nil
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

// LogOptions selects versions.
type LogOptions struct {
	Head  string // the newest one to start at; empty for the current branch
	After string // continue behind this one
	File  string // only versions that changed this file
	Limit int
}

// Log returns versions, newest first, with those that were merged.
func (r *Repo) Log(opts LogOptions) ([]Version, error) {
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
	var start *object.Commit
	if opts.Head == "" {
		start, err = head(repo)
	} else {
		start, err = commit(repo, opts.Head)
	}
	if err != nil || start == nil {
		return out, err
	}
	seen := opts.After == ""
	err = ancestors(start, func(c *object.Commit) error {
		if !seen {
			seen = c.Hash.String() == opts.After
			return nil
		}
		if opts.File != "" {
			if changed, err := changedFile(c, opts.File); err != nil || !changed {
				return err
			}
		}
		out = append(out, toVersion(c))
		if len(out) >= opts.Limit {
			return storer.ErrStop
		}
		return nil
	})
	if err == nil && !seen {
		err = ErrNotFound
	}
	return out, err
}

// ancestors calls f for c and everything before it, newest first. A shallow
// clone ends where its history does.
func ancestors(c *object.Commit, f func(*object.Commit) error) error {
	err := object.NewCommitIterCTime(c, nil, nil).ForEach(f)
	if errors.Is(err, plumbing.ErrObjectNotFound) || errors.Is(err, object.ErrParentNotFound) {
		return nil
	}
	return err
}

// changedFile says whether c differs from all of its parents in a file.
func changedFile(c *object.Commit, path string) (bool, error) {
	at := func(c *object.Commit) (plumbing.Hash, error) {
		tree, err := c.Tree()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		entry, err := tree.FindEntry(path)
		if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) {
			return plumbing.ZeroHash, nil
		}
		if err != nil {
			return plumbing.ZeroHash, err
		}
		return entry.Hash, nil
	}
	now, err := at(c)
	if err != nil {
		return false, err
	}
	if c.NumParents() == 0 {
		return !now.IsZero(), nil
	}
	same := false
	err = c.Parents().ForEach(func(p *object.Commit) error {
		old, err := at(p)
		same = same || old == now
		return err
	})
	return !same, err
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
	files, err := r.files(repo, c)
	return toVersion(c), files, err
}

// maxMatched is how many versions Match looks at.
const maxMatched = 500

// Match returns for each set of files the version that saved them as they
// are, or nil. If several versions in a row have them, it is the first of
// those: the later ones changed something else.
func (r *Repo) Match(sets []Snapshot) ([]*Version, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Version, len(sets))
	repo, err := r.open()
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return out, nil
	}
	start, err := head(repo)
	if err != nil || start == nil {
		return out, err
	}
	hashes, open := make([]map[string]plumbing.Hash, len(sets)), map[int]bool{}
	for i, files := range sets {
		hashes[i] = map[string]plumbing.Hash{}
		for path, data := range files {
			hashes[i][path] = plumbing.ComputeHash(plumbing.BlobObject, data)
		}
		open[i] = len(files) > 0
	}
	seen := 0
	err = ancestors(start, func(c *object.Commit) error {
		files, err := entries(c)
		if err != nil {
			return err
		}
		searching := false
		for i := range sets {
			if !open[i] {
				continue
			}
			same := true
			for path, hash := range hashes[i] {
				same = same && files[path].Hash == hash
			}
			if same {
				v := toVersion(c)
				out[i] = &v
			} else if out[i] != nil {
				open[i] = false
			}
			searching = searching || open[i]
		}
		if seen++; !searching || seen >= maxMatched {
			return storer.ErrStop
		}
		return nil
	})
	return out, err
}
