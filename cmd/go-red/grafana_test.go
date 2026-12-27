package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The templates in grafana/ ask only for metrics that /metrics has.
func TestGrafanaTemplates(t *testing.T) {
	source, err := os.ReadFile("ops.go")
	require.NoError(t, err)
	exported := map[string]string{} // name to type
	for _, m := range regexp.MustCompile(`header\("(gored_\w+)", ".*", "(\w+)"\)`).FindAllStringSubmatch(string(source), -1) {
		exported[m[1]] = m[2]
	}
	require.NotEmpty(t, exported)

	files, err := filepath.Glob("../../grafana/*.*")
	require.NoError(t, err)
	used, uids := 0, map[string]bool{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		if filepath.Ext(file) == ".json" {
			var dashboard struct {
				UID    string           `json:"uid"`
				Title  string           `json:"title"`
				Panels []map[string]any `json:"panels"`
			}
			require.NoError(t, json.Unmarshal(data, &dashboard), file)
			assert.False(t, uids[dashboard.UID], "uid %s twice", dashboard.UID)
			uids[dashboard.UID] = true
			assert.NotEmpty(t, dashboard.Title, file)
			assert.NotEmpty(t, dashboard.Panels, file)
		}
		for _, name := range regexp.MustCompile(`\bgored_[a-z_]+`).FindAllString(string(data), -1) {
			if base := strings.TrimSuffix(name, "_bucket"); exported[base] == "histogram" {
				name = base
			}
			assert.Contains(t, exported, name, file)
			used++
		}
	}
	assert.Len(t, uids, 3)
	assert.NotZero(t, used)
}
