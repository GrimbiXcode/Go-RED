// Package filestore reads and writes files on other computers: SFTP servers
// and S3 buckets. It knows nothing about flows; the nodes of
// internal/nodes/filetransfer use it.
package filestore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	// ErrExists is returned for a file that is there and may not be replaced.
	ErrExists = errors.New("a file with this name exists")
	// ErrTooLarge is returned for a file larger than the caller wants.
	ErrTooLarge = errors.New("the file is too large")
	// ErrName is returned for names that cannot be used.
	ErrName = errors.New("this name cannot be used")
	// ErrLogin is returned when the server does not accept the login.
	ErrLogin = errors.New("the server does not accept the login")
	// ErrDenied is returned when the user may not do something.
	ErrDenied = errors.New("the user of this connection may not do this")
	// ErrNotFound is returned for a file or folder that is not there.
	ErrNotFound = fs.ErrNotExist
)

// maxEntries is how many files a list may have.
const maxEntries = 100000

// File is a file or folder. Path is as the store takes it.
type File struct {
	Path     string
	Size     int64
	Modified time.Time
	Folder   bool
}

// Name is the last part of the path.
func (f File) Name() string { return path.Base(f.Path) }

// WriteOptions say how a file is written.
type WriteOptions struct {
	// Keep refuses to replace a file, with ErrExists.
	Keep bool
	// Direct writes under the final name at once. Otherwise nobody sees the
	// file before it is complete. S3 always works like that.
	Direct bool
	// ContentType is what S3 tells those who fetch the file.
	ContentType string
}

// Store is a place with files. Paths have slashes; those of a store with a
// base folder begin there. Folders that are missing are made.
type Store interface {
	// List returns what is in a folder, deep with everything below it but
	// without the folders. The order is that of the paths.
	List(ctx context.Context, folder string, deep bool) ([]File, error)
	Stat(ctx context.Context, name string) (File, error)
	Read(ctx context.Context, name string, most int64) ([]byte, error)
	Write(ctx context.Context, name string, data []byte, o WriteOptions) error
	// Remove removes a file; one that is not there is ErrNotFound.
	Remove(ctx context.Context, name string) error
	Move(ctx context.Context, from, to string, keep bool) error
}

// checkName refuses what could mean another place than it seems.
func checkName(name string) error {
	if slices.Contains(strings.Split(name, "/"), "..") {
		return fmt.Errorf("%w: %q has ..", ErrName, name)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: %q has control characters", ErrName, name)
	}
	return nil
}

// checkFile is checkName for a file, which needs a name of its own.
func checkFile(name string) error {
	if base := path.Base(path.Clean("/" + name)); base == "/" || strings.HasSuffix(name, "/") {
		return fmt.Errorf("%w: %q is not the name of a file", ErrName, name)
	}
	return checkName(name)
}

func sorted(files []File) []File {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return files
}
