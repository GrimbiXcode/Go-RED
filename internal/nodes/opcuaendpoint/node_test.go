package opcuaendpoint

import (
	"context"
	"encoding/pem"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/appcert"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/opcua/opcuatest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestConfig(t *testing.T) {
	config := func(add map[string]any) error {
		all := map[string]any{"url": "opc.tcp://plc"}
		for k, v := range add {
			all[k] = v
		}
		return (&Node{}).SetConfig(all)
	}
	value := func(name, id string) map[string]any { return map[string]any{"name": name, "nodeId": id} }
	for text, add := range map[string]map[string]any{
		"must look like opc.tcp://":    {"url": "http://plc"},
		"address must look like":       {"url": "opc.tcp://user:secret@plc"},
		"unknown security ":            {"security": "x"},
		"unknown security policy":      {"policy": "x"},
		"unknown login":                {"login": "x"},
		"user name is required":        {"login": "user"},
		"certificate to log in with":   {"login": "certificate"},
		"unknown trust":                {"trust": "x"},
		"with the certificate auth":    {"trust": "ca"},
		"must be positive":             {"timeoutMs": 0.0},
		"unknown permission":           {"writes": "x"},
		"is no SHA-256 fingerprint":    {"fingerprints": []any{"AB:12"}},
		"a value has no name":          {"values": []any{value("", "i=1")}},
		`two values with the name "a"`: {"values": []any{value("a", "i=1"), value("a", "i=2")}},
		`a: "Speed" is no node ID`:     {"values": []any{value("a", "Speed")}},
	} {
		err := config(add)
		assert.ErrorContains(t, err, text)
		assert.NotContains(t, err.Error(), "secret")
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": " opc.tcp://plc/line ", "fingerprints": []any{" "}, "values": []any{value("a", "i=1"), value("b", "i=2")}}))
	assert.Equal(t, "plc:4840", n.Target())
	assert.Equal(t, "opc.tcp://plc:4840/line", n.settings.URL)
	assert.Equal(t, opcua.ModeEncrypt, n.settings.Mode, "safe unless somebody chooses otherwise")
	assert.Equal(t, trustListed, n.trust)
	assert.ErrorIs(t, n.MayWrite(false), ErrReadOnly)
	assert.Error(t, n.MayCall())
	all, err := n.Values(nil)
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

func open(t *testing.T, config map[string]any) *Node {
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(registry.NewNodeRuntime(registry.RuntimeOptions{})))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestExplore(t *testing.T) {
	appcert.Use(t.TempDir())
	cert, err := appcert.Get()
	require.NoError(t, err)
	s := opcuatest.New(t, cert)
	config := map[string]any{"url": s.URL()}

	// Before anybody has accepted the server.
	n := open(t, config)
	r, err := n.Explore(context.Background(), registry.ExploreQuery{Kind: registry.ExplorePeer})
	require.NoError(t, err)
	assert.Equal(t, []string{"encrypted with Basic256Sha256"}, r.Offers)
	assert.Equal(t, appcert.Fingerprint(cert.Certificate[0]), r.Peer.SHA256)
	assert.Empty(t, r.Peer.PEM)
	block, _ := pem.Decode([]byte(r.Own.PEM))
	require.NotNil(t, block)
	assert.Equal(t, "CERTIFICATE", block.Type, "and no key")
	assert.Equal(t, r.Own.SHA256, appcert.Fingerprint(block.Bytes))
	_, err = n.Explore(context.Background(), registry.ExploreQuery{Kind: registry.ExploreItems})
	var untrusted *opcua.UntrustedError
	assert.ErrorAs(t, err, &untrusted)

	config["fingerprints"] = []any{r.Peer.SHA256}
	n = open(t, config)
	r, err = n.Explore(context.Background(), registry.ExploreQuery{Kind: registry.ExploreItems, Parent: "nsu=" + opcuatest.Namespace + ";s=Line"})
	require.NoError(t, err)
	assert.Contains(t, r.Items, registry.ExploreItem{ID: "nsu=" + opcuatest.Namespace + ";s=Speed", Name: "Speed", Kind: "variable", Type: "Float", Writable: true})
	_, err = n.Explore(context.Background(), registry.ExploreQuery{Kind: registry.ExploreItems, Parent: "x"})
	assert.Error(t, err)
	_, err = n.Explore(context.Background(), registry.ExploreQuery{Kind: "x"})
	assert.Error(t, err)
}

// Looking around reaches no more than flows may.
func TestExploreKeepsToReleasedTargets(t *testing.T) {
	nodetest.Release(t, hostguard.Policy{Network: []string{"10.0.0.0/8"}})
	n := open(t, map[string]any{"url": "opc.tcp://127.0.0.1:4840"})
	for _, kind := range []string{registry.ExplorePeer, registry.ExploreItems} {
		_, err := n.Explore(context.Background(), registry.ExploreQuery{Kind: kind})
		assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased)
	}
}

func TestShort(t *testing.T) {
	for want, err := range map[string]error{
		"certificate not accepted": &opcua.UntrustedError{}, "not connected": opcua.ErrNotConnected, "no answer": opcua.ErrUncertain,
		"BadNodeIdUnknown": opcua.Status(0x80340000), "error": errors.New("x"),
	} {
		assert.Equal(t, want, short(err))
	}
}
