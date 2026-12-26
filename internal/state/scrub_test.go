package state

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plaintextFile is a flow or subflow file from before the credential
// store: a broker with its password in the clear.
func plaintextFile(id, node, password string) string {
	return `{"schemaVersion": 3, "id": "` + id + `", "name": "x", "nodes": {"` + node + `": {"id": "` + node +
		`", "type": "mqtt-broker", "config": {"broker": "localhost", "password": "` + password + `"}},` +
		`"d": {"id": "d", "type": "debug", "config": {"password": "not a secret"}}}}`
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestScrubSecretsCleansBackupsAndQuarantine(t *testing.T) {
	dir := t.TempDir()
	data, err := OpenDataDir(dir)
	require.NoError(t, err)
	creds, _ := openCreds(t, dir, "secret")
	// The store already knows the current password of f1/b: an old backup
	// must not replace it.
	require.NoError(t, creds.SetFlow("f1", map[string]map[string]any{"b": {"password": "current-pw"}}))

	files := map[string]string{
		"backups/f1.20250101T000000Z.json":             plaintextFile("f1", "b", "old-pw-1"),
		"backups/f1.20250201T000000Z.json":             plaintextFile("f1", "gone", "old-pw-2"),
		"backups/f2.20250101T000000Z.json":             plaintextFile("f2", "b", "old-pw-3"),
		"quarantine/f3.20250101T000000Z.json":          plaintextFile("f3", "b", "old-pw-4"),
		"backups/subflows/sf.20250101T000000Z.json":    plaintextFile("sf", "b", "old-pw-5"),
		"quarantine/subflows/sf.20250101T000000Z.json": plaintextFile("sf", "c", "old-pw-6"),
		"backups/f4.20250101T000000Z.json":             `{"id": "f4", "nodes": {}}`,
	}
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	writeFile(t, filepath.Join(dir, "quarantine/f5.20250101T000000Z.json"), `{"broken`)

	// Where a secret is may stay.
	const reference = "backups/f7.20250101T000000Z.json"
	writeFile(t, filepath.Join(dir, reference), plaintextFile("f7", "b", "${secret:mqtt}"))

	n, err := ScrubSecrets(data, creds, secretsOf)
	require.NoError(t, err)
	assert.Equal(t, 6, n)
	kept, err := os.ReadFile(filepath.Join(dir, reference))
	require.NoError(t, err)
	assert.Contains(t, string(kept), "${secret:mqtt}")

	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		require.NoError(t, err)
		if info.IsDir() || filepath.Base(path) == "credentials.json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "-pw-", path)
		return nil
	})
	raw, err := os.ReadFile(filepath.Join(dir, "backups/f1.20250101T000000Z.json"))
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(raw), `"not a secret"`), "only schema secrets go")
	assert.True(t, strings.Contains(string(raw), `"broker": "localhost"`), "the rest of the file stays")
	assert.True(t, strings.Contains(string(raw), `"schemaVersion": `+strconv.Itoa(currentSchemaVersion)), "a rewritten file is migrated")

	assert.Equal(t, "current-pw", creds.Flow("f1")["b"]["password"], "what the store holds wins")
	assert.Equal(t, "old-pw-2", creds.Flow("f1")["gone"]["password"])
	assert.Equal(t, "old-pw-3", creds.Flow("f2")["b"]["password"])
	assert.Equal(t, "old-pw-4", creds.Flow("f3")["b"]["password"])
	assert.Equal(t, "old-pw-5", creds.Flow("subflow:sf")["b"]["password"])
	assert.Equal(t, "old-pw-6", creds.Flow("subflow:sf")["c"]["password"])

	// Once is enough: the marker stops a second run.
	writeFile(t, filepath.Join(dir, "backups/f6.20250101T000000Z.json"), plaintextFile("f6", "b", "later"))
	n, err = ScrubSecrets(data, creds, secretsOf)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Nil(t, creds.Flow("f6"))
}

func TestScrubSecretsWithoutBackups(t *testing.T) {
	dir := t.TempDir()
	data, err := OpenDataDir(dir)
	require.NoError(t, err)
	creds, _ := openCreds(t, dir, "secret")
	n, err := ScrubSecrets(data, creds, secretsOf)
	require.NoError(t, err)
	assert.Zero(t, n)
	_, err = os.Stat(filepath.Join(dir, scrubbedMarker))
	assert.NoError(t, err)
}

// tlsFile is a schema version 5 file with a tls-config node whose PEM key
// sits in the plain property key.
func tlsFile(id, key string) string {
	return `{"schemaVersion": 5, "id": "` + id + `", "name": "x", "nodes": {"t": {"id": "t", "type": "tls-config",` +
		`"config": {"certType": "pem", "cert": "CERT", "key": "` + key + `"}}}}`
}

func TestScrubSecretsRunsAgainForTheTLSKey(t *testing.T) {
	dir := t.TempDir()
	data, err := OpenDataDir(dir)
	require.NoError(t, err)
	creds, _ := openCreds(t, dir, "secret")
	// A data directory an older build scrubbed already.
	writeFile(t, filepath.Join(dir, scrubbedMarker), "secrets in backups and quarantine moved to credentials.json\n")
	writeFile(t, filepath.Join(dir, "backups/f1.20250101T000000Z.json"), tlsFile("f1", "PRIVATE-KEY-1"))
	writeFile(t, filepath.Join(dir, "backups/f2.20250101T000000Z.json"), `{"schemaVersion": 999, "id": "f2", "nodes": {}}`)

	n, err := ScrubSecrets(data, creds, secretsOf)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	raw, err := os.ReadFile(filepath.Join(dir, "backups/f1.20250101T000000Z.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "PRIVATE-KEY-1")
	assert.Contains(t, string(raw), `"cert": "CERT"`)
	assert.Equal(t, "PRIVATE-KEY-1", creds.Flow("f1")["t"]["keyPem"])
	assert.Equal(t, strconv.Itoa(scrubVersion)+"\n", readString(t, filepath.Join(dir, scrubbedMarker)))

	n, err = ScrubSecrets(data, creds, secretsOf)
	require.NoError(t, err)
	assert.Zero(t, n, "the new marker stops the next run")
}

func readString(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}
