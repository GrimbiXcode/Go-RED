package main

import (
	"crypto/tls"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListenOnThisComputerOnly(t *testing.T) {
	listeners, err := listen("localhost", 0)
	require.NoError(t, err)
	for _, ln := range listeners {
		t.Cleanup(func() { _ = ln.Close() })
		assert.True(t, ln.Addr().(*net.TCPAddr).IP.IsLoopback(), ln.Addr())
	}
	_, err = listen("localhost", listeners[0].Addr().(*net.TCPAddr).Port)
	assert.Error(t, err, "taken")

	all, err := listen("", 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = all[0].Close() })
	assert.True(t, all[0].Addr().(*net.TCPAddr).IP.IsUnspecified())
}

func TestNetworkSettings(t *testing.T) {
	cfg, _, err := loadConfig([]string{"-host", "::1"}, envOf(map[string]string{"GORED_HOST": "0.0.0.0", "GORED_TLS_SELF_SIGNED": "true"}))
	require.NoError(t, err)
	assert.Equal(t, "::1", cfg.Host)
	assert.True(t, cfg.TLS.SelfSigned)

	file := filepath.Join(t.TempDir(), "c.yaml")
	require.NoError(t, os.WriteFile(file, []byte("host: 10.0.0.1\ntls: {cert: a, key: b}\n"), 0o600))
	cfg, _, err = loadConfig([]string{"-config", file}, envOf(nil))
	require.NoError(t, err)
	assert.Equal(t, TLSConfig{Cert: "a", Key: "b"}, cfg.TLS)

	for _, args := range [][]string{
		{"-host", "localhost:8080"}, {"-host", "http://x"},
		{"-tls-cert", "a"}, {"-tls-key", "a"}, {"-tls-cert", "a", "-tls-key", "b", "-tls-self-signed"},
		{"-no-auth", "-auth-token", testToken},
	} {
		_, _, err := loadConfig(args, envOf(nil))
		assert.Error(t, err, args)
	}
	_, _, err = loadConfig(nil, envOf(map[string]string{"GORED_NO_AUTH": "maybe"}))
	assert.Error(t, err)
}

func TestSelfSignedCertificate(t *testing.T) {
	config := Config{DataDir: filepath.Join(t.TempDir(), "data"), Host: "plant.example", TLS: TLSConfig{SelfSigned: true}}
	settings, err := serverTLS(config)
	require.NoError(t, err)
	first, err := settings.GetCertificate(nil)
	require.NoError(t, err)
	for _, name := range []string{"localhost", "127.0.0.1", "::1", "plant.example"} {
		assert.NoError(t, first.Leaf.VerifyHostname(name), name)
	}
	info, err := os.Stat(filepath.Join(config.DataDir, selfSignedKeyFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	again, err := selfSigned(config.DataDir, config.Host, time.Now())
	require.NoError(t, err)
	assert.Equal(t, first.Leaf.SerialNumber, again.Leaf.SerialNumber, "kept across a restart")
	renewed, err := selfSigned(config.DataDir, config.Host, time.Now().Add(selfSignedValidity-24*time.Hour))
	require.NoError(t, err)
	assert.NotEqual(t, first.Leaf.SerialNumber, renewed.Leaf.SerialNumber, "renewed before it expires")

	// A real connection, and no old TLS version.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.NotFoundHandler(), TLSConfig: settings}
	go func() { _ = server.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = server.Close() })
	_, err = tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS11, MinVersion: tls.VersionTLS10}) //nolint:gosec
	assert.Error(t, err)
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true}) //nolint:gosec
	require.NoError(t, err)
	_ = conn.Close()
}

func TestCertificateIsReloadedAndTheOldOneKept(t *testing.T) {
	dir := t.TempDir()
	_, err := selfSigned(dir, "", time.Now())
	require.NoError(t, err)
	certFile, keyFile := filepath.Join(dir, selfSignedCertFile), filepath.Join(dir, selfSignedKeyFile)
	source := &certificateSource{load: func() (*tls.Certificate, error) { return loadCertificate(certFile, keyFile) }}
	first, err := source.get(nil)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(certFile, []byte("half written"), 0o600))
	source.at = time.Now().Add(-2 * certificateReload)
	kept, err := source.get(nil)
	require.NoError(t, err)
	assert.Equal(t, first, kept)

	_, err = selfSigned(dir, "", time.Now())
	require.NoError(t, err)
	source.at = time.Now().Add(-2 * certificateReload)
	fresh, err := source.get(nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.Leaf.SerialNumber, fresh.Leaf.SerialNumber)

	_, err = serverTLS(Config{TLS: TLSConfig{Cert: "missing", Key: "missing"}})
	assert.Error(t, err, "a server must not start without its certificate")
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{"localhost": true, "a.localhost": true, "localhost.": true, "127.8.8.8": true, "::1": true, "[::1]": true, "": false, "0.0.0.0": false, "localhost.example": false, "10.0.0.1": false} {
		assert.Equal(t, want, isLoopbackHost(host), strconv.Quote(host))
	}
}
