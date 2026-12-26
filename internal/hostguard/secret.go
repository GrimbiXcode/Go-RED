package hostguard

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// maxSecretSize bounds a secret file. Certificates and keys are far smaller.
const maxSecretSize = 1 << 20

// secretName is what registry.SecretRef can refer to: never a path.
var secretName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ErrNoSecrets is returned by Secret when the administrator releases none.
var ErrNoSecrets = errors.New("this server releases no secrets to flows (setting flows.secrets)")

// Secret reads the file name of the directory in Policy.Secrets, as Docker
// and Kubernetes provide secrets. One line break at the end does not count.
// The server's own secrets are refused, and name must not be a path.
func Secret(name string) (string, error) {
	dir := active.Load().Secrets
	if dir == "" {
		return "", ErrNoSecrets
	}
	file, err := secretFile(dir, name)
	if err != nil {
		if errors.Is(err, ErrProtected) {
			return "", fmt.Errorf("secret %q belongs to the server and is not available to flows", name)
		}
		// The path is for the log only.
		slog.Warn("a secret for flows cannot be used", "secret", name, "directory", dir, "err", err)
		return "", fmt.Errorf("there is no secret %q on this server that can be read (setting flows.secrets)", name)
	}
	value, err := ReadSecretFile(file)
	if err != nil {
		slog.Warn("a secret for flows cannot be used", "secret", name, "directory", dir, "err", err)
		return "", fmt.Errorf("secret %q is empty, too large or cannot be read", name)
	}
	return value, nil
}

// Secrets returns the names Secret takes, sorted, and whether the
// administrator releases secrets at all.
func Secrets() (names []string, released bool) {
	dir := active.Load().Secrets
	if dir == "" {
		return nil, false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn("the secrets for flows cannot be listed", "directory", dir, "err", err)
		return nil, true
	}
	for _, e := range entries {
		if _, err := secretFile(dir, e.Name()); err == nil {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, true
}

// secretFile returns the path of a secret, which must be a regular file or
// a link to one.
func secretFile(dir, name string) (string, error) {
	if !secretName.MatchString(name) {
		return "", errors.New("not a name of a secret")
	}
	abs, err := filepath.Abs(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	return abs, checkOwn(abs)
}

// ReadSecretFile returns the content of a file with one secret, without the
// line break that editors and echo leave at its end.
func ReadSecretFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSecretSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSecretSize {
		return "", fmt.Errorf("%s is larger than %d bytes", path, maxSecretSize)
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if value == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return value, nil
}

// inSecrets reports whether a resolved path is below the directory of the
// secrets for flows, under whatever name. Flows get these only where a node
// asks for a secret, not as files.
func (p Policy) inSecrets(resolved string) bool {
	if p.Secrets == "" {
		return false
	}
	root, err := os.Stat(p.Secrets)
	if err != nil {
		return false
	}
	for dir := resolved; ; {
		if info, err := os.Stat(dir); err == nil && os.SameFile(root, info) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
