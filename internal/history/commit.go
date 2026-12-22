package history

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// maxFile bounds what is read into memory; the files can come from a remote.
const maxFile = 32 << 20

// File is a file of a version.
type File struct {
	Hash plumbing.Hash
	Mode filemode.FileMode
}

func (f File) regular() bool {
	return f.Mode == filemode.Regular || f.Mode == filemode.Executable || f.Mode == filemode.Deprecated
}

// Files are all files of a version by their path, also those that do not
// belong to the project.
type Files map[string]File

// LocalChangesError says that a file of the project folder that does not
// belong to the project was edited there and would be overwritten.
type LocalChangesError struct{ Path string }

func (e LocalChangesError) Error() string {
	return fmt.Sprintf("%s has changes in the project folder that are in no version", e.Path)
}

// Save describes a new version.
type Save struct {
	Files           Snapshot // the project's files, all of them
	Message, Author string
	// Head is the version this one continues, when the caller cares.
	Head *string
	// Merged is the version that is merged with this one.
	Merged string
	// Others replaces the files that do not belong to the project; nil keeps
	// them. OtherData has the content of those among them that are new.
	Others    Files
	OtherData Snapshot
}

func entries(c *object.Commit) (Files, error) {
	out := Files{}
	if c == nil {
		return out, nil
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		name, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if entry.Mode != filemode.Dir {
			out[name] = File{entry.Hash, entry.Mode}
		}
	}
}

func readBlob(repo *git.Repository, f File) ([]byte, error) {
	blob, err := repo.BlobObject(f.Hash)
	if err != nil {
		return nil, err
	}
	if blob.Size > maxFile {
		return nil, errors.New("file is too large")
	}
	reader, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

// Files returns everything a version contains; none for "".
func (r *Repo) Files(hash string) (Files, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if hash == "" {
		return Files{}, nil
	}
	_, c, err := r.find(hash)
	if err != nil {
		return nil, err
	}
	return entries(c)
}

// Read returns the content of a file; nil for one that is no plain file
// (a link, a submodule) or is too large to be merged.
func (r *Repo) Read(f File) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.open()
	if err != nil || repo == nil || !f.regular() {
		return nil
	}
	data, err := readBlob(repo, f)
	if err != nil {
		return nil
	}
	return data
}

func (r *Repo) find(hash string) (*git.Repository, *object.Commit, error) {
	repo, err := r.open()
	if err != nil {
		return nil, nil, fmt.Errorf("open history: %w", err)
	}
	if repo == nil {
		return nil, nil, ErrNotFound
	}
	c, err := commit(repo, hash)
	return repo, c, err
}

func (r *Repo) openOrInit() (*git.Repository, error) {
	repo, err := r.open()
	if err == nil && repo == nil {
		repo, err = git.PlainInitWithOptions(r.dir, &git.PlainInitOptions{
			InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
		})
	}
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	return repo, nil
}

// Commit saves a new version on the current branch. Without a change it
// returns ErrNothingToCommit, unless it is a merge.
func (r *Repo) Commit(s Save) (Version, error) {
	for name := range s.Files {
		if !r.Owns(name) {
			return Version{}, fmt.Errorf("invalid path %q", name)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, err := r.openOrInit()
	if err != nil {
		return Version{}, err
	}
	c, err := head(repo)
	if err != nil {
		return Version{}, fmt.Errorf("read history: %w", err)
	}
	if s.Head != nil && *s.Head != hashOf(c) {
		return Version{}, ErrMoved
	}
	old, err := entries(c)
	if err != nil {
		return Version{}, fmt.Errorf("read version: %w", err)
	}

	next := Files{}
	others := s.Others
	if others == nil {
		others = old
	}
	for name, f := range others {
		if !r.Owns(name) {
			next[name] = f
		}
	}
	add := func(name string, data []byte, mode filemode.FileMode) error {
		hash, err := store(repo, plumbing.BlobObject, func(w io.Writer) error { _, err := w.Write(data); return err })
		next[name] = File{hash, mode}
		return err
	}
	for name, data := range s.OtherData {
		if err := add(name, data, others[name].Mode); err != nil {
			return Version{}, fmt.Errorf("write version: %w", err)
		}
	}
	for name, data := range s.Files {
		if err := add(name, data, filemode.Regular); err != nil {
			return Version{}, fmt.Errorf("write version: %w", err)
		}
	}
	if maps.Equal(old, next) && s.Merged == "" {
		return Version{}, ErrNothingToCommit
	}

	tree, err := storeTree(repo, next)
	if err != nil {
		return Version{}, fmt.Errorf("write version: %w", err)
	}
	signature := object.Signature{Name: s.Author, Email: "go-red@localhost", When: time.Now()}
	made := &object.Commit{Author: signature, Committer: signature, Message: s.Message, TreeHash: tree}
	if c != nil {
		made.ParentHashes = append(made.ParentHashes, c.Hash)
	}
	if s.Merged != "" {
		other, err := commit(repo, s.Merged)
		if err != nil {
			return Version{}, err
		}
		made.ParentHashes = append(made.ParentHashes, other.Hash)
	}
	if err := r.checkWorktree(repo, old, next); err != nil {
		return Version{}, err
	}
	encoded := repo.Storer.NewEncodedObject()
	if err := made.Encode(encoded); err != nil {
		return Version{}, fmt.Errorf("commit: %w", err)
	}
	hash, err := repo.Storer.SetEncodedObject(encoded)
	if err != nil {
		return Version{}, fmt.Errorf("commit: %w", err)
	}
	if err := r.updateWorktree(repo, old, next); err != nil {
		return Version{}, fmt.Errorf("write worktree: %w", err)
	}
	if err := moveHead(repo, hash); err != nil {
		return Version{}, fmt.Errorf("commit: %w", err)
	}
	return r.version(repo, hash)
}

func (r *Repo) version(repo *git.Repository, hash plumbing.Hash) (Version, error) {
	c, err := repo.CommitObject(hash)
	if err != nil {
		return Version{}, fmt.Errorf("read version: %w", err)
	}
	return toVersion(c), nil
}

func hashOf(c *object.Commit) string {
	if c == nil {
		return ""
	}
	return c.Hash.String()
}

// moveHead makes the current branch (or a detached head) point to hash.
func moveHead(repo *git.Repository, hash plumbing.Hash) error {
	ref, err := repo.Reference(plumbing.HEAD, false)
	if err != nil {
		return err
	}
	name := plumbing.HEAD
	if ref.Type() == plumbing.SymbolicReference {
		name = ref.Target()
	}
	return repo.Storer.SetReference(plumbing.NewHashReference(name, hash))
}

func store(repo *git.Repository, kind plumbing.ObjectType, write func(io.Writer) error) (plumbing.Hash, error) {
	o := repo.Storer.NewEncodedObject()
	o.SetType(kind)
	w, err := o.Writer()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := errors.Join(write(w), w.Close()); err != nil {
		return plumbing.ZeroHash, err
	}
	return repo.Storer.SetEncodedObject(o)
}

// storeTree writes the tree objects of files and returns the root.
func storeTree(repo *git.Repository, files Files) (plumbing.Hash, error) {
	tree := &object.Tree{}
	folders := map[string]Files{}
	for name, f := range files {
		folder, rest, nested := strings.Cut(name, "/")
		if !nested {
			tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: f.Mode, Hash: f.Hash})
			continue
		}
		if folders[folder] == nil {
			folders[folder] = Files{}
		}
		folders[folder][rest] = f
	}
	for name, content := range folders {
		if _, both := files[name]; both {
			return plumbing.ZeroHash, fmt.Errorf("%s is a file and a folder", name)
		}
		hash, err := storeTree(repo, content)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash})
	}
	slices.SortFunc(tree.Entries, func(a, b object.TreeEntry) int { return strings.Compare(sortName(a), sortName(b)) })
	o := repo.Storer.NewEncodedObject()
	if err := tree.Encode(o); err != nil {
		return plumbing.ZeroHash, err
	}
	return repo.Storer.SetEncodedObject(o)
}

// sortName is how git orders the entries of a tree.
func sortName(e object.TreeEntry) string {
	if e.Mode == filemode.Dir {
		return e.Name + "/"
	}
	return e.Name
}

// inWorktree says whether a file is written to the project folder. Links and
// submodules are not, and neither is a path that is not harmless on every
// system: the names come from a remote.
func inWorktree(name string, f File) bool {
	if !f.regular() || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		part = strings.ToLower(strings.TrimRight(part, ". "))
		if part == "" || part == ".git" || strings.HasPrefix(part, "git~") {
			return false
		}
	}
	return true
}

// checkWorktree refuses to overwrite somebody's work in the project folder.
func (r *Repo) checkWorktree(repo *git.Repository, old, next Files) error {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for name := range changedPaths(old, next) {
		if r.Owns(name) {
			continue // the engine has the truth
		}
		was, had := old[name]
		if !inWorktree(name, next[name]) && !(had && inWorktree(name, was)) {
			continue
		}
		data, err := root.ReadFile(filepath.FromSlash(name))
		if err != nil {
			continue // not there: nothing gets lost
		}
		if had {
			if before, err := readBlob(repo, was); err == nil && bytes.Equal(before, data) {
				continue
			}
		}
		if after, err := readBlob(repo, next[name]); err == nil && bytes.Equal(after, data) {
			continue
		}
		return LocalChangesError{name}
	}
	return nil
}

func changedPaths(old, next Files) map[string]bool {
	out := map[string]bool{}
	for name, f := range next {
		if was, ok := old[name]; !ok || was != f {
			out[name] = true
		}
	}
	for name := range old {
		if _, ok := next[name]; !ok {
			out[name] = true
		}
	}
	return out
}

// updateWorktree writes what differs between two versions, and the project's
// own files in any case, into the project folder, and sets the index to
// match. os.Root keeps every path inside, even through a symbolic link
// somebody put there.
func (r *Repo) updateWorktree(repo *git.Repository, old, next Files) error {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	changed := changedPaths(old, next)
	for name := range changed {
		was, had := old[name]
		if _, stays := next[name]; stays || !had || !inWorktree(name, was) {
			continue
		}
		if err := root.Remove(filepath.FromSlash(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if root.Remove(filepath.FromSlash(dir)) != nil {
				break // not empty
			}
		}
	}
	idx := &index.Index{Version: 2}
	for name, f := range next {
		idx.Entries = append(idx.Entries, &index.Entry{Name: name, Hash: f.Hash, Mode: f.Mode})
		if !inWorktree(name, f) || !changed[name] && !r.Owns(name) {
			continue
		}
		data, err := readBlob(repo, f)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		file := filepath.FromSlash(name)
		if now, err := root.ReadFile(file); err == nil && bytes.Equal(now, data) {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		perm := os.FileMode(0o644)
		if f.Mode == filemode.Executable {
			perm = 0o755
		}
		if err := root.WriteFile(file, data, perm); err != nil {
			return err
		}
	}
	return repo.Storer.SetIndex(idx)
}
