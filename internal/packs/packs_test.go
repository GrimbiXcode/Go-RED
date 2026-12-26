package packs

import (
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const nodesPath = "github.com/GrimbiXcode/Go-RED/internal/nodes/"

func imports(t *testing.T, file string) (constraint string, packages map[string]bool) {
	t.Helper()
	source, err := os.ReadFile(file)
	require.NoError(t, err)
	parsed, err := parser.ParseFile(token.NewFileSet(), file, source, parser.ImportsOnly)
	require.NoError(t, err)
	packages = map[string]bool{}
	for _, spec := range parsed.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		require.NoError(t, err)
		packages[strings.TrimPrefix(path, nodesPath)] = true
	}
	constraint, _, _ = strings.Cut(string(source), "\n")
	return constraint, packages
}

// typesOf returns the registered types whose nodes are made in packages, each
// with its secret properties.
func typesOf(packages map[string]bool) map[string][]string {
	reg, types := registry.GetGlobalRegistry(), map[string][]string{}
	for _, meta := range reg.GetAllNodes() {
		nodeType, _ := reg.Lookup(meta.Type)
		if packages[strings.TrimPrefix(reflect.TypeOf(nodeType.Factory()).Elem().PkgPath(), nodesPath)] {
			types[meta.Type] = reg.SecretFields(meta.Type)
		}
	}
	return types
}

func TestPacksAreWhatTheirFilesImport(t *testing.T) {
	for _, p := range all {
		constraint, packages := imports(t, p.Name+".go")
		assert.Equal(t, "//go:build !core || with_"+p.Name, constraint)
		if included[p.Name] {
			assert.Equal(t, p.Types, typesOf(packages), p.Name)
		} else {
			assert.Empty(t, typesOf(packages), "%s is not in this build, no other package may bring it", p.Name)
		}
	}
}

// A node package that no pack has would never reach the server.
func TestEveryNodePackageIsInAPack(t *testing.T) {
	_, known := imports(t, "core.go")
	for _, p := range all {
		_, packages := imports(t, p.Name+".go")
		for name := range packages {
			assert.False(t, known[name], "%s is in two packs", name)
			known[name] = true
		}
	}
	entries, err := os.ReadDir("../nodes")
	require.NoError(t, err)
	for _, e := range entries {
		if !e.IsDir() || known[e.Name()] {
			continue
		}
		files, err := os.ReadDir("../nodes/" + e.Name())
		require.NoError(t, err)
		for _, f := range files {
			if strings.HasSuffix(f.Name(), "_test.go") || !strings.HasSuffix(f.Name(), ".go") {
				continue
			}
			source, err := os.ReadFile("../nodes/" + e.Name() + "/" + f.Name())
			require.NoError(t, err)
			assert.NotContains(t, string(source), "GetGlobalRegistry().RegisterFactory(", "%s registers a node but is in no pack", e.Name())
		}
	}
}

func TestVariant(t *testing.T) {
	before := included
	t.Cleanup(func() { included = before })
	included = map[string]bool{}
	assert.Equal(t, "core", Variant())
	assert.Equal(t, registry.AbsentType{Pack: "sql", Secrets: []string{"password"}}, Absent()["sql-connection"])
	assert.Empty(t, Included())
	included = map[string]bool{"modbus": true}
	assert.Equal(t, "custom", Variant())
	assert.Equal(t, []string{"modbus"}, Included())
	assert.NotContains(t, Absent(), "modbus read")
	for _, name := range Names() {
		include(name)
	}
	assert.Equal(t, "industrial", Variant())
	assert.Empty(t, Absent())
}
