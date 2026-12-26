package state

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

func TestDeployStateWithoutSecrets(t *testing.T) {
	fields := func(string) []string { return []string{"password"} }
	node := func(id, secret string) *engine.Node {
		return &engine.Node{ID: id, Type: "db", Config: map[string]any{"host": "h", "password": secret}}
	}
	at := time.Now()
	given := engine.DeployState{
		Flow:     &engine.Flow{ID: "f", Name: "F", Order: 3, UpdatedAt: at, DeployedAt: at, Nodes: map[string]*engine.Node{"n": node("n", "pw-flow")}},
		Subflows: []*engine.Subflow{{ID: "s", Name: "S", UpdatedAt: at, Nodes: map[string]*engine.Node{"n": node("n", "pw-sub")}}},
		Shared:   []*engine.Node{node("n", "pw-shared")},
	}
	data, secrets, err := EncodeDeploy(given, fields)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "pw-")
	password := []string{"password"}
	assert.Equal(t, SecretNames{"/n": password, "s/n": password, engine.SharedFlowID + "/n": password}, secrets.Names(), "the same ID in three places")

	got, err := DecodeDeploy(data, currentSchemaVersion)
	require.NoError(t, err)
	assert.Zero(t, got.Flow.Order)
	assert.True(t, got.Flow.UpdatedAt.IsZero())
	assert.NotContains(t, got.Flow.Nodes["n"].Config, "password")
	assert.Equal(t, "h", got.Flow.Nodes["n"].Config["host"])

	// A node that became another type does not get the secrets of the old one.
	got.Shared[0].Type = "mail"
	secrets.Fill(got, nil)
	assert.Equal(t, "pw-flow", got.Flow.Nodes["n"].Config["password"])
	assert.Equal(t, "pw-sub", got.Subflows[0].Nodes["n"].Config["password"])
	assert.NotContains(t, got.Shared[0].Config, "password")
}

func TestDeploySecretsOfSeveralStates(t *testing.T) {
	known := DeploySecrets{"/a": {parkedType: "db", "password": "1", "token": "t"}, "/b": {parkedType: "db", "password": "b"}}
	known.Add(DeploySecrets{"/a": {parkedType: "db", "password": "2"}, "/b": {parkedType: "mail", "key": "k"}})
	assert.Equal(t, DeploySecrets{"/a": {parkedType: "db", "password": "2", "token": "t"}, "/b": {parkedType: "mail", "key": "k"}}, known)
	assert.Equal(t, DeploySecrets{"/a": {parkedType: "db", "password": "2"}}, known.Only(SecretNames{"/a": {"password"}, "/b": {"password"}, "/c": {"x"}}))
}

func TestDeployStateIsMigrated(t *testing.T) {
	data := []byte(`{
		"flow": {"id":"f","nodes":{"w":{"id":"w","type":"websocket out","config":{}},"t":{"id":"t","type":"tcp in","config":{"splitLines":true}}}},
		"subflows": [{"id":"s","nodes":{"t":{"id":"t","type":"tcp in","config":{"splitLines":true}}}}]
	}`)
	got, err := DecodeDeploy(data, 9)
	require.NoError(t, err)
	assert.Equal(t, "line", got.Flow.Nodes["t"].Config["split"])
	assert.Equal(t, "line", got.Subflows[0].Nodes["t"].Config["split"])

	_, err = DecodeDeploy(data, currentSchemaVersion+1)
	assert.Error(t, err, "written by a newer build")
	_, err = DecodeDeploy([]byte(`{`), currentSchemaVersion)
	assert.ErrorIs(t, err, ErrCorruptFlowFile)
}
