package appcert

import (
	"crypto/rsa"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

func TestCertificateIsKept(t *testing.T) {
	before := instance.Current()
	t.Cleanup(func() { instance.Set(before) })
	instance.Set(instance.Identity{ID: "one", Name: "Halle 1"})
	dir := filepath.Join(t.TempDir(), "certificate")
	Use(dir)
	cert, err := Get()
	require.NoError(t, err)
	assert.Equal(t, "urn:go-red:one", cert.Leaf.URIs[0].String())
	assert.IsType(t, &rsa.PrivateKey{}, cert.PrivateKey)
	assert.True(t, cert.Leaf.NotAfter.After(time.Now().AddDate(19, 0, 0)))
	assert.Equal(t, "Go-RED Halle 1", Name())
	block, _ := pem.Decode(PEM(cert))
	assert.Equal(t, cert.Certificate[0], block.Bytes)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, KeyFile))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	// The same one after a restart, also with another name.
	instance.Set(instance.Identity{ID: "one", Name: "Halle 2"})
	Use(dir)
	again, err := Get()
	require.NoError(t, err)
	assert.Equal(t, cert.Certificate, again.Certificate)

	// A copy of the data directory with a new ID is another server.
	instance.Set(instance.Identity{ID: "two"})
	Use(dir)
	other, err := Get()
	require.NoError(t, err)
	assert.Equal(t, "urn:go-red:two", other.Leaf.URIs[0].String())
	assert.NotEqual(t, cert.Certificate, other.Certificate)
}

// Machines have accepted the certificate, so a file that cannot be read is an
// error and no reason for a new one.
func TestDamagedFileIsNotReplaced(t *testing.T) {
	dir := t.TempDir()
	Use(dir)
	_, err := Get()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, KeyFile), []byte("x"), 0o600))
	Use(dir)
	_, err = Get()
	assert.Error(t, err)
	data, err := os.ReadFile(filepath.Join(dir, KeyFile))
	require.NoError(t, err)
	assert.Equal(t, "x", string(data))
}

func TestFingerprint(t *testing.T) {
	assert.Equal(t, "E3:B0:C4", Fingerprint(nil)[:8])
	assert.Equal(t, "AB:01", Pairs([]byte{0xab, 1}))
}
