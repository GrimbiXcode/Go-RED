// Package examples holds the flows that come with the program: templates for
// connecting other systems. The library shows them in the folder "Examples".
package examples

import (
	"embed"
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

// folder is where the library shows the examples.
const folder = "Examples/"

//go:embed flows
var files embed.FS

// Example is one of the flows, in the form of a library entry.
type Example struct {
	Path string
	Item dto.LibraryItem
}

var load = sync.OnceValue(func() []Example {
	var all []Example
	err := fs.WalkDir(files, "flows", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".json" {
			return err
		}
		data, err := files.ReadFile(name)
		if err != nil {
			return err
		}
		e := Example{Path: folder + strings.TrimSuffix(strings.TrimPrefix(name, "flows/"), ".json")}
		if err := json.Unmarshal(data, &e.Item); err != nil {
			return err
		}
		all = append(all, e)
		return nil
	})
	if err != nil {
		panic("examples: " + err.Error()) // the files are part of the program
	}
	slices.SortFunc(all, func(a, b Example) int { return strings.Compare(a.Path, b.Path) })
	return all
})

// All returns the examples, sorted by path.
func All() []Example { return load() }

// Get returns the example with a path.
func Get(path string) (Example, bool) {
	i := slices.IndexFunc(load(), func(e Example) bool { return e.Path == path })
	if i < 0 {
		return Example{}, false
	}
	return load()[i], true
}
