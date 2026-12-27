package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoModules(t *testing.T) {
	parts, err := goModules("../..")
	require.NoError(t, err)
	var names []string
	for _, p := range parts {
		names = append(names, p.name)
	}
	assert.Contains(t, names, "github.com/gopcua/opcua")
	assert.Contains(t, names, "github.com/Microsoft/go-winio", "only in the binary for Windows")
	assert.NotContains(t, names, "github.com/stretchr/testify", "only for tests")
}

func TestNpmPackages(t *testing.T) {
	web := t.TempDir()
	put := func(name, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(web, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(web, name), []byte(text), 0o644))
	}
	put("package-lock.json", `{"packages":{"":{},"node_modules/@a/b":{"version":"1.0.0"},"node_modules/@a/b/node_modules/c":{"version":"2.0.0"},"node_modules/tool":{"dev":true}}}`)
	put("node_modules/@a/b/LICENSE.md", "terms of b")
	_, err := npmPackages(web)
	assert.Error(t, err, "c is not there")
	put("node_modules/@a/b/node_modules/c/index.js", "")
	_, err = npmPackages(web)
	assert.ErrorContains(t, err, "c (npm) 2.0.0 has no license file")
	put("node_modules/@a/b/node_modules/c/COPYING", "terms of c")
	put("node_modules/@a/b/node_modules/c/NOTICE", "notice of c")
	parts, err := npmPackages(web)
	require.NoError(t, err)

	var b bytes.Buffer
	require.NoError(t, write(&b, parts))
	for _, want := range []string{"@a/b (npm) 1.0.0", "terms of b", "c (npm) 2.0.0", "terms of c", "notice of c"} {
		assert.Contains(t, b.String(), want)
	}
	assert.NotContains(t, b.String(), "tool")
}
