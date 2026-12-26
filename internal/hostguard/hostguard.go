// Package hostguard keeps the server's own secrets away from the flows it
// runs. A flow may read the environment and files of its host, but not the
// server's settings: whoever can edit flows, or call an endpoint a flow
// offers, must not learn the access token or the key of the credentials
// that way. Everything else, files, variables and commands of the host and
// the computers it can connect to, a flow only reaches as far as the
// administrator releases it (Policy).
//
// It is not a sandbox: a command the administrator releases is not
// restrained, and neither are extensions.
package hostguard

import (
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

// settingPrefix marks the environment variables that configure the server.
const settingPrefix = "GORED_"

// ErrProtected is returned by File for a file flows may not use.
var ErrProtected = errors.New("this file belongs to the server and is not available to flows")

// warned holds the settings a flow asked for, to log each of them once.
var warned sync.Map

// IsSetting reports whether an environment variable configures the server
// (GORED_*, in any case because Windows does not distinguish it).
func IsSetting(name string) bool {
	return len(name) >= len(settingPrefix) && strings.EqualFold(name[:len(settingPrefix)], settingPrefix)
}

// LookupEnv is os.LookupEnv for flows: the server's settings, and what the
// policy does not release, read as unset.
func LookupEnv(name string) (string, bool) {
	if !envReleased(name) {
		if _, ok := os.LookupEnv(name); ok {
			if _, seen := warned.LoadOrStore(strings.ToUpper(name), true); !seen {
				if IsSetting(name) {
					slog.Warn("a flow asked for a server setting; it reads as unset", "variable", name)
				} else {
					slog.Warn("a flow asked for a variable that is not released to flows; it reads as unset (setting flows.env)", "variable", name)
				}
			}
		}
		return "", false
	}
	return os.LookupEnv(name)
}

// Environ is os.Environ without the server's settings, for processes
// the administrator configured, such as extensions.
func Environ() []string {
	all := os.Environ()
	env := make([]string, 0, len(all))
	for _, kv := range all {
		if !IsSetting(kv) {
			env = append(env, kv)
		}
	}
	return env
}

var (
	protectedMu sync.RWMutex
	protected   []string
)

// Protect adds files flows may neither read nor change. They need not exist
// yet. The server calls it at startup, before any flow runs.
func Protect(files ...string) {
	protectedMu.Lock()
	defer protectedMu.Unlock()
	for _, f := range files {
		if f == "" {
			continue
		}
		if abs, err := filepath.Abs(f); err == nil {
			f = abs
		}
		protected = append(protected, f)
	}
}

// checkProtected returns ErrProtected for a file flows may not use as such:
// what checkOwn refuses, and the secrets the administrator releases to
// credential properties only.
func checkProtected(abs string) error {
	if err := checkOwn(abs); err != nil {
		return err
	}
	resolved, err := resolve(abs)
	if err != nil {
		resolved = abs
	}
	if active.Load().inSecrets(resolved) {
		return ErrProtected
	}
	return nil
}

// checkOwn returns ErrProtected if abs is one of the server's secret
// files, by whatever path, link or spelling it is reached, or shows the
// environment or command line of a process. The file need not exist.
func checkOwn(abs string) error {
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		// A new file, or one that cannot be opened either.
		resolved = abs
	}
	if isProcessSecret(filepath.ToSlash(resolved)) {
		return ErrProtected
	}

	info, statErr := os.Stat(abs)
	dir, dirErr := os.Stat(filepath.Dir(resolved))

	protectedMu.RLock()
	defer protectedMu.RUnlock()
	for _, p := range protected {
		if statErr == nil {
			// The same file under any name, hard links included.
			if other, err := os.Stat(p); err == nil && os.SameFile(info, other) {
				return ErrProtected
			}
			continue
		}
		// Not there yet: the same name in the same directory.
		if !strings.EqualFold(filepath.Base(resolved), filepath.Base(p)) || dirErr != nil {
			continue
		}
		if other, err := os.Stat(filepath.Dir(p)); err == nil && os.SameFile(dir, other) {
			return ErrProtected
		}
	}
	return nil
}

// isProcessSecret matches /proc/<pid>/environ and cmdline, also below
// task/<tid>: the settings of this server, or of the process that started
// it, in clear text. /proc/cmdline, the kernel's, is not one of them.
func isProcessSecret(file string) bool {
	rest, ok := strings.CutPrefix(path.Clean(file), "/proc/")
	if !ok || !strings.Contains(rest, "/") {
		return false
	}
	base := path.Base(rest)
	return base == "environ" || base == "cmdline"
}
