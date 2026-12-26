package hostguard

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
)

// Everything releases all of a kind in a Policy.
const Everything = "*"

// Policy is what the administrator releases to flows. An empty list
// releases nothing of its kind.
type Policy struct {
	// Files are directories, or single files, flows may read and write. A
	// relative file name in a flow starts at the first of them.
	Files []string
	// Env are names of environment variables; a * at the end stands for any
	// rest. Variables without secrets, such as TZ, are always released.
	Env []string
	// Commands are what the exec node may run: a path, a name looked up in
	// PATH, or a directory followed by /*.
	Commands []string
	// Network is where flows may connect to: addresses, CIDR ranges, names
	// or *.name, each with an optional :port or :from-to. A name releases
	// whatever address it has. "*" leaves out the metadata services of cloud
	// providers and the server's own port, which need an entry of their own.
	Network []string
	// Secrets is a directory whose files flows may name in credential
	// properties (Secret). They cannot read them as files.
	Secrets string
	// DenyNetwork takes away from Network, in the same notation.
	DenyNetwork []string

	allow, deny []target // Network and DenyNetwork, parsed by SetPolicy
}

// Errors that name the setting to change; flows and their authors see them.
var (
	ErrFileNotReleased    = errors.New("this server does not release this path to flows (setting flows.files)")
	ErrCommandNotReleased = errors.New("this server does not release this command to flows (setting flows.commands)")
)

// active is the policy in force. Without a server, as in tests of nodes,
// flows reach files, variables and the network but run no commands.
var active atomic.Pointer[Policy]

func init() {
	active.Store(&Policy{Files: []string{Everything}, Env: []string{Everything}, Network: []string{Everything}, allow: []target{{all: true}}})
}

// SetPolicy puts p in force and returns the one before. The server calls it
// at startup, before any flow runs.
func SetPolicy(p Policy) (before Policy, err error) {
	if err := p.Check(); err != nil {
		return *active.Load(), err
	}
	p.allow, _ = parseTargets("network", p.Network)
	p.deny, _ = parseTargets("denyNetwork", p.DenyNetwork)
	for _, entry := range p.Commands {
		if entry == Everything || strings.HasSuffix(entry, "*") {
			continue
		}
		if _, err := commandPath(entry); err != nil {
			slog.Warn("a command released to flows was not found", "command", entry, "err", err)
		}
	}
	if p.Secrets != "" {
		if info, err := os.Stat(p.Secrets); err != nil || !info.IsDir() {
			slog.Warn("the directory of the secrets for flows was not found", "directory", p.Secrets)
		}
	}
	return *active.Swap(&p), nil
}

// Check reports settings that cannot work or defeat themselves.
func (p Policy) Check() error {
	for _, name := range p.Env {
		if i := strings.IndexByte(name, '*'); strings.Contains(name, "=") || i >= 0 && i != len(name)-1 {
			return fmt.Errorf("env: %q is not a variable name, with a * only at its end", name)
		}
	}
	if _, err := parseTargets("network", p.Network); err != nil {
		return err
	}
	if _, err := parseTargets("denyNetwork", p.DenyNetwork); err != nil {
		return err
	}
	if slices.Contains(p.Files, Everything) {
		return nil
	}
	for _, entry := range p.Commands {
		if entry == Everything {
			continue
		}
		dir, all := strings.CutSuffix(filepath.ToSlash(entry), "/*")
		target := dir
		if !all {
			var err error
			if target, err = commandPath(entry); err != nil {
				continue // SetPolicy says so
			}
		} else if strings.Contains(dir, "*") {
			return fmt.Errorf("commands: %q can only have a * for all files of a directory", entry)
		}
		if resolved, err := resolve(target); err == nil && p.holds(resolved) {
			return fmt.Errorf("commands: flows could replace %q, because files releases its directory to them", entry)
		}
	}
	return nil
}

// FilesRestricted reports whether flows reach only some files.
func FilesRestricted() bool { return !slices.Contains(active.Load().Files, Everything) }

// File checks the path a flow names and returns the absolute path to use in
// its place. The error is ErrProtected or ErrFileNotReleased for a file that
// is not for flows. The file need not exist.
func File(name string) (string, error) {
	p := active.Load()
	if slices.Contains(p.Files, Everything) {
		abs, err := filepath.Abs(name)
		if err != nil {
			return "", err
		}
		return abs, checkProtected(abs)
	}
	if len(p.Files) == 0 {
		return "", ErrFileNotReleased
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(p.Files[0], name)
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	resolved, err := resolve(abs)
	if err != nil || !p.holds(resolved) {
		// Not why: that would tell which files exist elsewhere.
		return "", ErrFileNotReleased
	}
	return abs, checkProtected(abs)
}

// holds reports whether a resolved path is one of the released files or
// below one of the released directories.
func (p Policy) holds(resolved string) bool {
	for _, root := range p.Files {
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if abs, err = resolve(abs); err != nil {
			continue
		}
		if rel, err := filepath.Rel(abs, resolved); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// resolve follows every link of an absolute path, whose end may not exist
// yet. A link to something that does not exist is an error: writing to it
// would create a file wherever it points.
func resolve(abs string) (string, error) {
	rest := ""
	for p := abs; ; {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if _, err := os.Lstat(p); err == nil {
			return "", fmt.Errorf("%s is a link to nowhere", p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		rest, p = filepath.Join(filepath.Base(p), rest), parent
	}
}

// Command returns the path of the program to run for a command a flow
// names, or ErrCommandNotReleased.
func Command(name string) (string, error) {
	p := active.Load()
	if slices.Contains(p.Commands, Everything) {
		return name, nil
	}
	if len(p.Commands) == 0 {
		return "", ErrCommandNotReleased
	}
	path, err := commandPath(name)
	if err != nil {
		return "", ErrCommandNotReleased
	}
	for _, entry := range p.Commands {
		if dir, all := strings.CutSuffix(filepath.ToSlash(entry), "/*"); all {
			if real, err := filepath.EvalSymlinks(filepath.FromSlash(dir + "/")); err == nil && samePath(real, filepath.Dir(path)) {
				return path, nil
			}
		} else if released, err := commandPath(entry); err == nil && samePath(released, path) {
			return path, nil
		}
	}
	return "", ErrCommandNotReleased
}

// CommandsReleased reports whether flows may run any command at all.
func CommandsReleased() bool { return len(active.Load().Commands) > 0 }

// commandPath finds a command and follows links in its directory, but not
// the program's own: with BusyBox every command is a link to the same file,
// and releasing one must not release them all.
func commandPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(path)), nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// harmless are the variables every flow and command may see: programs need
// them, and none holds a secret.
var harmless = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "HOSTNAME", "LANG", "LANGUAGE", "LC_*", "TZ", "TMPDIR",
	"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "USERNAME", "COMPUTERNAME",
}

// envReleased reports whether flows may see a variable. The server's own
// settings never are.
func envReleased(name string) bool {
	if IsSetting(name) {
		return false
	}
	matches := func(entry string) bool {
		if prefix, any := strings.CutSuffix(entry, "*"); any {
			return len(name) >= len(prefix) && sameEnv(name[:len(prefix)], prefix)
		}
		return sameEnv(name, entry)
	}
	return slices.ContainsFunc(harmless, matches) || slices.ContainsFunc(active.Load().Env, matches)
}

func sameEnv(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// CommandEnviron is the environment of a command a flow starts: what the
// flow itself may see.
func CommandEnviron() []string {
	var env []string
	for _, kv := range os.Environ() {
		if name, _, ok := strings.Cut(kv, "="); ok && name != "" && envReleased(name) {
			env = append(env, kv)
		}
	}
	return env
}
