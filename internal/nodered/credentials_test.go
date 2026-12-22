package nodered

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The files in testdata were written by Node-RED 4.1.20 with
// credentialSecret "go-red-test-secret", after deploying flows with an
// MQTT broker, an HTTP request (digest) and an HTTP proxy, all with
// credentials.
const nodeRED4Secret = "go-red-test-secret"

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return data
}

func TestDecryptCredentialsFromNodeRED4(t *testing.T) {
	creds, err := DecryptCredentials(readTestdata(t, "nodered4-flows_cred.json"), nodeRED4Secret)
	require.NoError(t, err)
	assert.Equal(t, Credentials{
		"b0b0b0b0b0b0b0b0": {"user": "mqtt-user", "password": "mqtt-pass"},
		"d2d2d2d2d2d2d2d2": {"user": "http-user", "password": "http-pass"},
		"e3e3e3e3e3e3e3e3": {"username": "proxy-user", "password": "proxy-pass"},
	}, creds)

	_, err = DecryptCredentials(readTestdata(t, "nodered4-flows_cred.json"), "")
	assert.ErrorIs(t, err, ErrCredentialsEncrypted)
	_, err = DecryptCredentials(readTestdata(t, "nodered4-flows_cred.json"), "wrong")
	assert.ErrorIs(t, err, ErrCredentialSecret)

	plain, err := DecryptCredentials([]byte(`{"n1": {"password": "p"}}`), "")
	require.NoError(t, err, "credentialSecret: false writes the file in the clear")
	assert.Equal(t, "p", plain["n1"]["password"])
}

func TestImportEnvelopeFromNodeRED4(t *testing.T) {
	env := &Envelope{
		Flows:            readTestdata(t, "nodered4-flows.json"),
		Credentials:      readTestdata(t, "nodered4-flows_cred.json"),
		CredentialSecret: nodeRED4Secret,
	}
	raw, err := json.Marshal(env)
	require.NoError(t, err)
	parsed, ok := ParseEnvelope(raw)
	require.True(t, ok)

	result, err := ImportEnvelope(parsed)
	require.NoError(t, err)
	require.Len(t, result.Flows, 1)
	assert.Empty(t, result.Warnings)
	nodes := result.Flows[0].Nodes
	broker := nodes["b0b0b0b0b0b0b0b0"].Config
	assert.Equal(t, "mqtt-user", broker["username"])
	assert.Equal(t, "mqtt-pass", broker["password"])
	http := nodes["d2d2d2d2d2d2d2d2"].Config
	assert.Equal(t, "digest", http["authType"])
	assert.Equal(t, "http-pass", http["password"])

	// A wrong secret imports the flows without secrets and says so.
	parsed.CredentialSecret = "wrong"
	result, err = ImportEnvelope(parsed)
	require.NoError(t, err)
	require.NotEmpty(t, result.Warnings)
	assert.Contains(t, result.Warnings[0], "does not decrypt")
	assert.NotContains(t, result.Flows[0].Nodes["b0b0b0b0b0b0b0b0"].Config, "password")
}

func TestParseEnvelopeIgnoresOtherBodies(t *testing.T) {
	for _, body := range []string{`[]`, `{"id": "f", "nodes": {}}`, `{"flows": {}}`, `not json`} {
		_, ok := ParseEnvelope([]byte(body))
		assert.False(t, ok, body)
	}
}
