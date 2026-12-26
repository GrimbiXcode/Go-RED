package file

import (
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
)

const (
	defaultKeep = 5
	maxKeep     = 1000
)

// writing holds locks for paths, so that the nodes that write to one file do
// not mix their messages or rotate it twice. Paths may share a lock.
var writing [64]sync.Mutex

func lockOf(path string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(path))
	return &writing[h.Sum32()%uint32(len(writing))]
}

// rotate makes room for a new file when the one at path has reached its size
// with add more bytes, or is from an earlier day: name becomes name.1, the
// former name.1 name.2 and so on, and the oldest is overwritten. Callers hold
// the lock of path.
func (n *Node) rotate(name, path string, add int, now time.Time) error {
	if n.RotateBytes <= 0 && !n.RotateDaily {
		return nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	tooLarge := n.RotateBytes > 0 && info.Size()+int64(add) > n.RotateBytes
	if !tooLarge && !(n.RotateDaily && startsNewDay(info.ModTime(), now)) {
		return nil
	}

	// All names are checked first: flows may be released single files.
	paths := make([]string, n.Keep+1)
	paths[0] = path
	for i := 1; i <= n.Keep; i++ {
		old := name + "." + strconv.Itoa(i)
		if paths[i], err = hostguard.File(old); err != nil {
			return fmt.Errorf("%s: %w", old, err)
		}
	}
	// Names that are missing leave nothing to move further on.
	last := 1
	for last < n.Keep && exists(paths[last]) {
		last++
	}
	for i := last; i > 0; i-- {
		if err := os.Rename(paths[i-1], paths[i]); err != nil {
			return err
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// startsNewDay reports whether now is on a later day than the last change.
func startsNewDay(changed, now time.Time) bool {
	y1, m1, d1 := changed.In(now.Location()).Date()
	y2, m2, d2 := now.Date()
	return now.After(changed) && (y1 != y2 || m1 != m2 || d1 != d2)
}
