package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func openCreds(t *testing.T, dir, secret string) (*CredentialStore, bool) {
	t.Helper()
	d, err := OpenDataDir(dir)
	require.NoError(t, err)
	s, generated, err := OpenCredentialStore(d, CredentialOptions{Secret: secret})
	require.NoError(t, err)
	return s, generated
}

func TestCredentialStoreEncryptsAndReloads(t *testing.T) {
	dir := t.TempDir()
	s, generated := openCreds(t, dir, "my secret")
	assert.False(t, generated)
	require.NoError(t, s.SetFlow("f1", map[string]map[string]any{"n1": {"password": "hunter2"}}))

	raw, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hunter2")
	assert.NotContains(t, string(raw), "password")
	info, err := os.Stat(filepath.Join(dir, "credentials.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	var file credentialFile
	require.NoError(t, json.Unmarshal(raw, &file))
	assert.Equal(t, "aes-256-gcm", file.Cipher)

	s, _ = openCreds(t, dir, "my secret")
	assert.Equal(t, map[string]map[string]any{"n1": {"password": "hunter2"}}, s.Flow("f1"))

	d, _ := OpenDataDir(dir)
	_, _, err = OpenCredentialStore(d, CredentialOptions{Secret: "wrong"})
	assert.ErrorIs(t, err, ErrCredentialSecret)
}

func TestCredentialStoreGeneratedKey(t *testing.T) {
	dir := t.TempDir()
	s, generated := openCreds(t, dir, "")
	assert.True(t, generated)
	require.NoError(t, s.SetFlow("f", map[string]map[string]any{"n": {"password": "pw"}}))
	info, err := os.Stat(filepath.Join(dir, ".credential-secret"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	s, _ = openCreds(t, dir, "")
	assert.Equal(t, "pw", s.Flow("f")["n"]["password"], "the generated key is reused")

	// Setting a credentialSecret later re-encrypts with it.
	s, generated = openCreds(t, dir, "explicit")
	assert.False(t, generated)
	assert.Equal(t, "pw", s.Flow("f")["n"]["password"])
	_, err = os.Stat(filepath.Join(dir, ".credential-secret"))
	assert.True(t, os.IsNotExist(err), "the generated key is no longer needed")
	s, _ = openCreds(t, dir, "explicit")
	assert.Equal(t, "pw", s.Flow("f")["n"]["password"])
}

func TestCredentialStoreSetFlow(t *testing.T) {
	dir := t.TempDir()
	s, _ := openCreds(t, dir, "k")
	require.NoError(t, s.SetFlow("f", map[string]map[string]any{"n": {"password": "a"}, "empty": {}}))
	got := s.Flow("f")
	assert.Equal(t, map[string]map[string]any{"n": {"password": "a"}}, got)
	got["n"]["password"] = "changed"
	assert.Equal(t, "a", s.Flow("f")["n"]["password"], "Flow returns a copy")

	require.NoError(t, s.DeleteFlow("f"))
	assert.Nil(t, s.Flow("f"))
	_, err := os.Stat(filepath.Join(dir, "credentials.json"))
	assert.True(t, os.IsNotExist(err), "no credentials, no file")
}

func TestCredentialStoreRejectsBrokenFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "credentials.json"), []byte("{"), 0o600))
	d, _ := OpenDataDir(dir)
	_, _, err := OpenCredentialStore(d, CredentialOptions{Secret: "k"})
	assert.Error(t, err)
}

func secretsOf(nodeType string) []string {
	switch nodeType {
	case "mqtt-broker":
		return []string{"password"}
	case "tls-config":
		return []string{"keyPem", "passphrase"}
	}
	return nil
}

func newCredFlowStore(t *testing.T, dir string) *CredentialFlowStore {
	t.Helper()
	flows, err := NewFlowStoreWithOptions(dir, Options{BackupKeep: 5})
	require.NoError(t, err)
	creds, _ := openCreds(t, dir, "secret")
	return NewCredentialFlowStore(flows, creds, secretsOf)
}

func brokerFlow(password any) *engine.Flow {
	f := engine.NewFlow("f1", "f1")
	f.Nodes["b"] = &engine.Node{ID: "b", Type: "mqtt-broker", Config: map[string]any{"broker": "localhost", "username": "u", "password": password}}
	f.Nodes["d"] = &engine.Node{ID: "d", Type: "debug", Config: map[string]any{"password": "not a secret here"}}
	return f
}

// A reference is no secret: it is in the flow file, and wins over a value
// from before.
func TestCredentialFlowStoreKeepsReferences(t *testing.T) {
	const ref = "${secret:mqtt}"
	dir := t.TempDir()
	s := newCredFlowStore(t, dir)
	require.NoError(t, s.SaveFlow(brokerFlow("hunter2")))
	require.NoError(t, s.SaveFlow(brokerFlow(ref)))
	assert.Empty(t, s.Credentials().Flow("f1"))
	files, _ := filepath.Glob(filepath.Join(dir, "*", "f1.json"))
	require.Len(t, files, 1)
	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.Contains(t, string(raw), ref)

	require.NoError(t, s.Credentials().SetFlow("f1", map[string]map[string]any{"b": {"password": "old"}}))
	loaded, err := s.LoadFlow("f1")
	require.NoError(t, err)
	assert.Equal(t, ref, loaded.Nodes["b"].Config["password"])
}

func TestCredentialFlowStoreKeepsSecretsOutOfFlowFiles(t *testing.T) {
	dir := t.TempDir()
	s := newCredFlowStore(t, dir)
	require.NoError(t, s.SaveFlow(brokerFlow("hunter2")))
	require.NoError(t, s.SaveFlow(brokerFlow("hunter2"))) // makes a backup

	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	require.NotEmpty(t, files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "hunter2", f)
	}

	loaded, err := s.LoadFlow("f1")
	require.NoError(t, err)
	assert.Equal(t, "hunter2", loaded.Nodes["b"].Config["password"])
	assert.Equal(t, "not a secret here", loaded.Nodes["d"].Config["password"], "only schema secrets move")

	all, err := newCredFlowStore(t, dir).LoadAllFlows()
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "hunter2", all[0].Nodes["b"].Config["password"], "after a restart too")

	// A placeholder keeps the stored value, an empty value clears it.
	require.NoError(t, s.SaveFlow(brokerFlow(registry.SecretPlaceholder)))
	loaded, _ = s.LoadFlow("f1")
	assert.Equal(t, "hunter2", loaded.Nodes["b"].Config["password"])
	require.NoError(t, s.SaveFlow(brokerFlow("")))
	loaded, _ = s.LoadFlow("f1")
	assert.NotContains(t, loaded.Nodes["b"].Config, "password")

	require.NoError(t, s.SaveFlow(brokerFlow("x")))
	require.NoError(t, s.DeleteFlow("f1"))
	assert.Nil(t, s.creds.Flow("f1"))
}

func TestCredentialFlowStoreMovesPlaintextSecrets(t *testing.T) {
	dir := t.TempDir()
	// A flow file from before credentials were separated.
	flows, err := NewFlowStoreWithOptions(dir, Options{BackupKeep: 5})
	require.NoError(t, err)
	require.NoError(t, flows.SaveFlow(brokerFlow("legacy-pw")))

	s := newCredFlowStore(t, dir)
	all, err := s.LoadAllFlows()
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "legacy-pw", all[0].Nodes["b"].Config["password"])

	raw, err := os.ReadFile(filepath.Join(dir, "flows", "f1.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "legacy-pw", "the flow file is rewritten without the secret")
	assert.True(t, strings.Contains(string(raw), `"username": "u"`))
	backups, err := flows.Backups("f1")
	require.NoError(t, err)
	assert.Empty(t, backups, "the rewrite makes no backup of the plaintext")
	assert.Equal(t, "legacy-pw", s.creds.Flow("f1")["b"]["password"])

	loaded, err := newCredFlowStore(t, dir).LoadFlow("f1")
	require.NoError(t, err)
	assert.Equal(t, "legacy-pw", loaded.Nodes["b"].Config["password"])
}

func TestCredentialSubflowStoreKeepsSecretsOutOfSubflowFiles(t *testing.T) {
	dir := t.TempDir()
	subflows, err := NewSubflowStore(dir, Options{BackupKeep: 5})
	require.NoError(t, err)
	sf := engine.NewSubflow("sf1", "Broker")
	sf.Nodes["b"] = &engine.Node{ID: "b", Type: "mqtt-broker", Config: map[string]any{"broker": "localhost", "password": "legacy-pw"}}
	// A subflow file that holds its secret in the clear.
	require.NoError(t, subflows.SaveSubflow(sf))

	creds, _ := openCreds(t, dir, "secret")
	s := NewCredentialSubflowStore(subflows, creds, secretsOf)
	all, err := s.LoadAllSubflows()
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "legacy-pw", all[0].Nodes["b"].Config["password"])
	raw, err := os.ReadFile(filepath.Join(dir, "subflows", "sf1.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "legacy-pw", "the file is rewritten without the secret")
	assert.Equal(t, "legacy-pw", creds.Flow("subflow:sf1")["b"]["password"])
	assert.Nil(t, creds.Flow("sf1"), "subflow keys never collide with flow IDs")

	// Saving keeps it apart, a placeholder keeps the value, delete drops it.
	sf.Nodes["b"].Config["password"] = registry.SecretPlaceholder
	require.NoError(t, s.SaveSubflow(sf))
	assert.Equal(t, "legacy-pw", creds.Flow("subflow:sf1")["b"]["password"])
	require.NoError(t, s.DeleteSubflow("sf1"))
	assert.Nil(t, creds.Flow("subflow:sf1"))
}

// TestCredentialFlowStoreTakesOverTheTLSKey: a version 5 flow file holds a
// tls-config PEM key in the plain property key; loading migrates it to the
// secret keyPem and moves it into the credential store.
func TestCredentialFlowStoreTakesOverTheTLSKey(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "flows"), 0o755))
	writeRawFlowFile(t, dir, "f1", tlsFile("f1", "PRIVATE-KEY"))
	writeRawFlowFile(t, dir, "f2", `{"schemaVersion": 5, "id": "f2", "name": "x", "nodes": {"t": {"id": "t", "type": "tls-config",
		"config": {"certType": "files", "key": "/etc/tls/client.key"}}}}`)

	s := newCredFlowStore(t, dir)
	all, err := s.LoadAllFlows()
	require.NoError(t, err)
	require.Len(t, all, 2)
	byID := map[string]*engine.Flow{all[0].ID: all[0], all[1].ID: all[1]}
	assert.Equal(t, "PRIVATE-KEY", byID["f1"].Nodes["t"].Config["keyPem"])
	assert.NotContains(t, byID["f1"].Nodes["t"].Config, "key")
	assert.Equal(t, "/etc/tls/client.key", byID["f2"].Nodes["t"].Config["key"], "a path stays a path")

	raw, err := os.ReadFile(filepath.Join(dir, "flows", "f1.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "PRIVATE-KEY")
	assert.Equal(t, "PRIVATE-KEY", s.creds.Flow("f1")["t"]["keyPem"])
}

// A type can be missing for a while: an extension that did not start, or a
// build without its pack.
func TestSecretsOfAMissingTypeStayHidden(t *testing.T) {
	dir := t.TempDir()
	open := func(reg *registry.NodeRegistry) (*CredentialFlowStore, *CredentialSubflowStore) {
		creds, _ := openCreds(t, dir, "s")
		flows, err := NewFlowStore(dir)
		require.NoError(t, err)
		subflows, err := NewSubflowStore(dir, Options{})
		require.NoError(t, err)
		f, sf := NewCredentialFlowStore(flows, creds, reg.SecretFields), NewCredentialSubflowStore(subflows, creds, reg.SecretFields)
		f.Learn, sf.Learn = reg.LearnSecrets, reg.LearnSecrets
		return f, sf
	}
	with := registry.NewNodeRegistry()
	require.NoError(t, with.RegisterFactory("ext", func() registry.Node { return nil }, registry.NodeMetadata{Type: "ext",
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{"key": {Type: "string", Widget: registry.WidgetCredential}}}}))
	nodes := func() map[string]*engine.Node {
		return map[string]*engine.Node{"n": {ID: "n", Type: "ext", Config: map[string]any{"key": "hunter2", "url": "u"}}}
	}
	flows, subflows := open(with)
	flow := engine.NewFlow("f", "F")
	flow.Nodes = nodes()
	require.NoError(t, flows.SaveFlow(flow))
	require.NoError(t, subflows.SaveSubflow(&engine.Subflow{ID: "s", Name: "S", Nodes: nodes()}))

	without := registry.NewNodeRegistry()
	flows, subflows = open(without)
	loaded, err := flows.LoadAllFlows()
	require.NoError(t, err)
	loadedSubflows, err := subflows.LoadAllSubflows()
	require.NoError(t, err)
	assert.Equal(t, []string{"key"}, without.SecretFields("ext"))
	loaded[0].Name = "changed"
	require.NoError(t, flows.SaveFlow(loaded[0]))
	require.NoError(t, subflows.SaveSubflow(loadedSubflows[0]))
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		assert.NotContains(t, string(data), "hunter2", path)
		return err
	}))

	flows, _ = open(with)
	again, err := flows.LoadFlow("f")
	require.NoError(t, err)
	assert.Equal(t, "hunter2", again.Nodes["n"].Config["key"], "it is there when the type is back")
}
