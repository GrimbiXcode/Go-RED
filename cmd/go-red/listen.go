package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// TLSConfig is the encryption of the editor's port, the "tls" section of
// the config file.
type TLSConfig struct {
	// Cert and Key are PEM files; Cert may hold the whole chain. Renewed
	// files are picked up while the server runs.
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
	// SelfSigned makes the server create its own certificate.
	SelfSigned bool `yaml:"selfSigned"`
}

func (c TLSConfig) off() bool { return c.Cert == "" && c.Key == "" && !c.SelfSigned }

func (c TLSConfig) validate() error {
	if (c.Cert == "") != (c.Key == "") {
		return errors.New("tls: cert and key belong together")
	}
	if c.SelfSigned && c.Cert != "" {
		return errors.New("tls: selfSigned makes its own certificate, so it does not go with cert and key")
	}
	return nil
}

const (
	selfSignedCertFile = ".tls-cert.pem"
	selfSignedKeyFile  = ".tls-key.pem"
	// Some systems refuse certificates that last longer.
	selfSignedValidity = 825 * 24 * time.Hour
	selfSignedRenew    = 30 * 24 * time.Hour
	// certificateReload is how old a loaded certificate may get.
	certificateReload = time.Minute
)

// listen opens port on host: every address when it is empty, both loopback
// addresses for localhost.
func listen(host string, port int) ([]net.Listener, error) {
	p := strconv.Itoa(port)
	if host != "localhost" {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, p))
		if err != nil {
			return nil, err
		}
		return []net.Listener{ln}, nil
	}
	v4, err4 := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", p))
	if errors.Is(err4, syscall.EADDRINUSE) {
		return nil, err4
	}
	// Browsers may try ::1 first: another program there would get what is
	// meant for this one.
	v6, err6 := net.Listen("tcp6", net.JoinHostPort("::1", p))
	if errors.Is(err6, syscall.EADDRINUSE) {
		if v4 != nil {
			_ = v4.Close()
		}
		return nil, err6
	}
	var out []net.Listener
	if v4 != nil {
		out = append(out, v4)
	}
	if v6 != nil {
		out = append(out, v6)
	}
	if len(out) == 0 {
		return nil, errors.Join(err4, err6)
	}
	return out, nil
}

// serverTLS returns the TLS settings of the editor's port, nil without
// encryption. A certificate that cannot be used is an error now; later, the
// last one that worked stays.
func serverTLS(config Config) (*tls.Config, error) {
	c := config.TLS
	if c.off() {
		return nil, nil
	}
	load := func() (*tls.Certificate, error) { return loadCertificate(c.Cert, c.Key) }
	if c.SelfSigned {
		load = func() (*tls.Certificate, error) { return selfSigned(config.DataDir, config.Host, time.Now()) }
	}
	source := &certificateSource{load: load}
	if _, err := source.get(nil); err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: source.get}, nil
}

func loadCertificate(certFile, keyFile string) (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &cert, nil
}

type certificateSource struct {
	load func() (*tls.Certificate, error)

	mu     sync.Mutex
	loaded *tls.Certificate
	at     time.Time
}

func (s *certificateSource) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded != nil && time.Since(s.at) < certificateReload {
		return s.loaded, nil
	}
	fresh, err := s.load()
	if err != nil {
		if s.loaded == nil {
			return nil, err
		}
		slog.Warn("the TLS certificate could not be read again, the old one stays in use", "err", err)
		fresh = s.loaded
	}
	s.loaded, s.at = fresh, time.Now()
	return s.loaded, nil
}

// selfSigned returns the server's own certificate from dataDir and makes a
// new one if there is none, or if it is about to expire.
func selfSigned(dataDir, host string, now time.Time) (*tls.Certificate, error) {
	certFile, keyFile := filepath.Join(dataDir, selfSignedCertFile), filepath.Join(dataDir, selfSignedKeyFile)
	cert, err := loadCertificate(certFile, keyFile)
	if err == nil && now.Add(selfSignedRenew).Before(cert.Leaf.NotAfter) {
		return cert, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	names, addresses := certificateNames(host)
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Go-RED", Organization: []string{"Go-RED (self-signed)"}},
		NotBefore:    now.Add(-time.Hour), NotAfter: now.Add(selfSignedValidity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: names, IPAddresses: addresses,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if _, err := state.OpenDataDir(dataDir); err != nil {
		return nil, err
	}
	if err := state.WriteFileAtomic(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, err
	}
	if err := state.WriteFileAtomic(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, err
	}
	// What a browser shows, to compare before trusting it.
	slog.Info("created a self-signed certificate", "file", certFile, "names", names, "sha256", fmt.Sprintf("% X", sha256.Sum256(der)))
	return loadCertificate(certFile, keyFile)
}

// certificateNames are the names and addresses this computer goes by.
func certificateNames(host string) ([]string, []net.IP) {
	names := []string{"localhost"}
	addresses := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	if name, err := os.Hostname(); err == nil && name != "" && !slices.Contains(names, name) {
		names = append(names, name)
	}
	if ip := net.ParseIP(host); host != "" && ip == nil && !slices.Contains(names, host) {
		names = append(names, host)
	}
	found, _ := net.InterfaceAddrs()
	for _, a := range found {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
			addresses = append(addresses, n.IP)
		}
	}
	return names, addresses
}
