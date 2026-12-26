package httpresponse

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpin"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// errNoSuchFile is answered with 404 and is no error of the flow: clients ask
// for files that do not exist.
var errNoSuchFile = errors.New("there is no such file")

// indexFile answers for a folder, a name that is empty or ends with "/".
const indexFile = "index.html"

// open finds the file msg asks for.
func (n *Node) open(ctx context.Context, msg registry.Msg) (*httpin.File, error) {
	name, err := base.ResolveText(n.File, base.Resolver(ctx, msg))
	if err != nil {
		return nil, fmt.Errorf("the file name: %w", err)
	}
	if n.Folder != "" {
		if name, err = below(n.Folder, name); err != nil {
			return nil, err
		}
	} else if name == "" {
		return nil, errors.New("the file name is empty")
	}
	path, err := hostguard.File(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	info, err := os.Stat(path) // before opening: a pipe would block
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		return nil, errNoSuchFile
	}
	if !info.Mode().IsRegular() {
		return nil, errNoSuchFile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &httpin.File{Name: filepath.Base(path), Modified: info.ModTime(), Size: info.Size(), Content: f}, nil
}

// below joins a name from a client to folder. Names that lead out of it, and
// hidden files and folders, do not exist.
func below(folder, name string) (string, error) {
	name = strings.TrimLeft(name, "/")
	if name == "" || strings.HasSuffix(name, "/") {
		name += indexFile
	}
	if strings.ContainsAny(name, "\\\x00") {
		return "", errNoSuchFile
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return "", errNoSuchFile
		}
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return "", errNoSuchFile
	}
	return filepath.Join(folder, local), nil
}
