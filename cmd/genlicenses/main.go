// Command genlicenses writes the licenses of the third-party code that is in
// a release: Go itself, the Go modules of both variants on all systems we
// build for, and the npm packages in the editor. It fails if one has no
// license file, so that nothing is shipped without its terms.
//
//	go run ./cmd/genlicenses -o THIRD_PARTY_LICENSES.txt   (after npm ci in web/)
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// part is something a release contains, with the files that hold its terms.
type part struct {
	name, version string
	files         []string
}

func main() {
	log.SetFlags(0)
	out := flag.String("o", "THIRD_PARTY_LICENSES.txt", "file to write")
	flag.Parse()
	parts, err := collect(".")
	if err != nil {
		log.Fatal(err)
	}
	var b bytes.Buffer
	if err := write(&b, parts); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, b.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("%s: licenses of %d parts", *out, len(parts))
}

func collect(root string) ([]part, error) {
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	std, err := licensed("Go (runtime and standard library)", runtime.Version(), strings.TrimSpace(string(goroot)))
	if err != nil {
		return nil, err
	}
	jsonata, err := licensed("JSONata (internal/jsonata is a port of it)", "", filepath.Join(root, "internal", "jsonata"))
	if err != nil {
		return nil, err
	}
	modules, err := goModules(root)
	if err != nil {
		return nil, err
	}
	packages, err := npmPackages(filepath.Join(root, "web"))
	if err != nil {
		return nil, err
	}
	return slices.Concat([]part{std, jsonata}, modules, packages), nil
}

// goModules are the modules the binary is made of. The variant "core" has
// nothing that the other one lacks.
func goModules(root string) ([]part, error) {
	found := map[string]part{}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, goarch := range []string{"amd64", "arm64"} {
			cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", "./cmd/go-red")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
			cmd.Stderr = os.Stderr
			list, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("go list: %w", err)
			}
			lines := bufio.NewScanner(bytes.NewReader(list))
			for lines.Scan() {
				f := strings.Split(lines.Text(), "\t")
				if len(f) != 3 {
					continue
				}
				if _, ok := found[f[0]]; ok {
					continue
				}
				if found[f[0]], err = licensed(f[0], f[1], f[2]); err != nil {
					return nil, err
				}
			}
		}
	}
	return sorted(found), nil
}

// npmPackages are the packages that are not only for development.
func npmPackages(web string) ([]part, error) {
	raw, err := os.ReadFile(filepath.Join(web, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Version   string
			Dev, Peer bool
		}
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("package-lock.json: %w", err)
	}
	found := map[string]part{}
	for path, p := range lock.Packages {
		if path == "" || p.Dev || p.Peer {
			continue
		}
		name := path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		one, err := licensed(name+" (npm)", p.Version, filepath.Join(web, filepath.FromSlash(path)))
		if err != nil {
			return nil, err
		}
		found[path] = one
	}
	return sorted(found), nil
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents)([-_.].*)?$`)

func licensed(name, version, dir string) (part, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return part{}, fmt.Errorf("%s: %w", name, err)
	}
	p := part{name: name, version: version}
	for _, e := range entries {
		if !e.IsDir() && licenseFile.MatchString(e.Name()) && filepath.Ext(e.Name()) != ".go" {
			p.files = append(p.files, filepath.Join(dir, e.Name()))
		}
	}
	if len(p.files) == 0 {
		return part{}, fmt.Errorf("%s %s has no license file in %s", name, version, dir)
	}
	return p, nil
}

func sorted(found map[string]part) []part {
	var out []part
	for _, p := range found {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b part) int { return strings.Compare(a.name+a.version, b.name+b.version) })
	return out
}

func write(w io.Writer, parts []part) error {
	fmt.Fprintln(w, "Go-RED contains the following third-party software. Each part is under its own license.")
	for _, p := range parts {
		fmt.Fprintf(w, "\n%s\n%s\n%s\n", strings.Repeat("=", 78), strings.TrimSpace(p.name+" "+p.version), strings.Repeat("=", 78))
		for _, file := range p.files {
			text, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(strings.ReplaceAll(string(text), "\r\n", "\n")))
		}
	}
	return nil
}
