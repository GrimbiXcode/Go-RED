package filein

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]interface{}{
		"filename": map[string]interface{}{"type": "str", "value": "/tmp/in.txt"},
		"format":   "lines",
		"allProps": true,
	}))
	assert.Equal(t, typedvalue.Value{Type: typedvalue.TypeString, Value: "/tmp/in.txt"}, n.Filename)
	assert.Equal(t, "lines", n.Format)
	assert.True(t, n.AllProps)
}

func TestNode_Validate(t *testing.T) {
	assert.Error(t, (&Node{Format: "bogus"}).Validate())
	assert.NoError(t, (&Node{Format: ""}).Validate())
	assert.NoError(t, (&Node{Format: "utf8"}).Validate())
	assert.NoError(t, (&Node{Format: "lines"}).Validate())
}

func TestNode_Receive_RawBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	require.NoError(t, os.WriteFile(path, []byte{0x00, 0x01, 0xFF}, 0o644))

	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: path}}
	outputs, err := nodetest.Ports(nil, n, map[string]interface{}{})
	require.NoError(t, err)
	require.Contains(t, outputs, "0")
	assert.Equal(t, []byte{0x00, 0x01, 0xFF}, outputs["0"]["payload"])
	assert.Equal(t, path, outputs["0"]["filename"])
}

func TestNode_Receive_UTF8(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.txt")
	require.NoError(t, os.WriteFile(path, []byte("hello world"), 0o644))

	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: path}, Format: "utf8"}
	outputs, err := nodetest.Ports(nil, n, map[string]interface{}{"topic": "t"})
	require.NoError(t, err)
	require.Contains(t, outputs, "0")
	assert.Equal(t, "hello world", outputs["0"]["payload"])
	assert.Equal(t, "t", outputs["0"]["topic"])
}

func TestNode_Receive_Lines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.txt")
	require.NoError(t, os.WriteFile(path, []byte("a\nb\nc"), 0o644))

	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: path}, Format: "lines"}
	rec, err := nodetest.Run(nil, n, registry.Msg{"topic": "t"})
	require.NoError(t, err)

	all := rec.Port(0)
	require.Len(t, all, 3)
	require.Equal(t, 3, rec.Len(), "every line goes out on port 0")
	first := all[0]
	assert.Equal(t, "a", first["payload"])
	assert.Equal(t, "t", first["topic"])
	firstParts := first["parts"].(map[string]interface{})
	assert.Equal(t, float64(0), firstParts["index"])
	assert.Equal(t, float64(3), firstParts["count"])

	assert.Equal(t, "b", all[1]["payload"])
	assert.Equal(t, "c", all[2]["payload"])
	lastParts := all[2]["parts"].(map[string]interface{})
	assert.Equal(t, float64(2), lastParts["index"])
}

func TestNode_Receive_Lines_AllProps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.txt")
	require.NoError(t, os.WriteFile(path, []byte("a\nb"), 0o644))

	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: path}, Format: "lines", AllProps: true}
	rec, err := nodetest.Run(nil, n, registry.Msg{"topic": "t", "extra": map[string]interface{}{"k": "kept"}})
	require.NoError(t, err)

	all := rec.Port(0)
	require.Len(t, all, 2)
	assert.Equal(t, map[string]interface{}{"k": "kept"}, all[0]["extra"])
	assert.Equal(t, map[string]interface{}{"k": "kept"}, all[1]["extra"])
	assert.Equal(t, "a", all[0]["payload"])
	assert.Equal(t, "b", all[1]["payload"])

	// Each line owns its message: changing one must not leak into another.
	all[0]["extra"].(map[string]interface{})["k"] = "changed"
	assert.Equal(t, "kept", all[1]["extra"].(map[string]interface{})["k"])
}

func TestNode_Receive_NoFilename_NoOp(t *testing.T) {
	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: ""}}
	outputs, err := nodetest.Ports(nil, n, map[string]interface{}{})
	require.NoError(t, err)
	assert.Empty(t, outputs)
}

func TestNode_Receive_MissingFile_Errors(t *testing.T) {
	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: "/nonexistent/path/does-not-exist.txt"}}
	_, err := nodetest.Run(nil, n, map[string]interface{}{})
	assert.Error(t, err)
}

func TestNode_Receive_RefusesFilesOfTheServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.key")
	require.NoError(t, os.WriteFile(path, []byte("secret"), 0o600))
	hostguard.Protect(path)
	n := &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: path}}
	outputs, err := nodetest.Ports(nil, n, map[string]any{})
	assert.ErrorIs(t, err, hostguard.ErrProtected)
	assert.Empty(t, outputs)
}
