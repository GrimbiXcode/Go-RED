package mqttbroker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"url":                "tcp://localhost:1883",
		"clientId":           "my-client",
		"username":           "u",
		"password":           "p",
		"cleanSession":       false,
		"keepAliveSec":       float64(30),
		"useTLS":             true,
		"insecureSkipVerify": true,
	}))
	assert.Equal(t, "tcp://localhost:1883", n.URL)
	assert.Equal(t, "my-client", n.ClientID)
	assert.Equal(t, "u", n.Username)
	assert.Equal(t, "p", n.Password)
	assert.False(t, n.CleanSession)
	assert.Equal(t, 30, n.KeepAliveSec)
	assert.True(t, n.UseTLS)
	assert.True(t, n.InsecureSkipVerify)
	assert.NotNil(t, n.Client(), "SetConfig should have built the underlying client")
	require.NoError(t, n.Close())
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{}).Validate())
	assert.NoError(t, (&Node{URL: "tcp://localhost:1883"}).Validate())
}

func TestNode_Close_NoClient_NoPanic(t *testing.T) {
	n := &Node{}
	assert.NotPanics(t, func() {
		require.NoError(t, n.Close())
	})
}
