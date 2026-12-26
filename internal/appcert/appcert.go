// Package appcert keeps the certificate this server identifies itself with to
// machines that ask for one, as OPC UA servers do. It is made on first use and
// signed by itself: whoever runs the machine compares and accepts it there.
package appcert

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

const (
	// File is the certificate in the directory given to Use, KeyFile its key.
	File, KeyFile = "certificate.pem", "key.pem"

	// Accepting a new one takes a visit to every machine.
	validity = 20 * 365 * 24 * time.Hour
	keyBits  = 2048 // what every security policy of OPC UA takes
)

// ErrNotKept means that Use was not called.
var ErrNotKept = errors.New("this server keeps no certificate of its own")

var (
	mu      sync.Mutex
	dir     string
	current *tls.Certificate
)

// Use sets the directory that holds the certificate. It makes the directory
// now: what is protected in it (hostguard.Protect) has to have a place.
func Use(directory string) {
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		slog.Warn("no place for the certificate of this server", "err", err)
	}
	dir, current = directory, nil
}

// Get returns the certificate and makes one if there is none yet. Leaf is
// set.
func Get() (*tls.Certificate, error) {
	mu.Lock()
	defer mu.Unlock()
	if current != nil {
		return current, nil
	}
	if dir == "" {
		return nil, ErrNotKept
	}
	uri := URI()
	cert, err := load()
	switch {
	case err == nil && len(cert.Leaf.URIs) == 1 && cert.Leaf.URIs[0].String() == uri:
		current = cert
		return cert, nil
	case err == nil:
		// The data directory was copied: two servers must not be the same one.
		slog.Warn("the certificate for machines belongs to another instance, making a new one; machines have to accept it", "uri", uri)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("the certificate of this server: %w", err)
	}
	if cert, err = create(uri); err != nil {
		return nil, fmt.Errorf("the certificate of this server: %w", err)
	}
	current = cert
	return cert, nil
}

// URI identifies this server as an application. The certificate holds it.
func URI() string { return "urn:go-red:" + instance.Current().ID }

// Name is what machines show for this server.
func Name() string {
	if name := instance.Current().Name; name != "" {
		return "Go-RED " + name
	}
	return "Go-RED"
}

// PEM is cert as a file.
func PEM(cert *tls.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Leaf.Raw})
}

// Fingerprint is the SHA-256 of a certificate (DER), as people compare it.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return Pairs(sum[:])
}

// Pairs writes bytes like "AB:12:…".
func Pairs(sum []byte) string {
	text := strings.ToUpper(hex.EncodeToString(sum))
	var b strings.Builder
	for i := 0; i < len(text); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(text[i : i+2])
	}
	return b.String()
}

func load() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, File), filepath.Join(dir, KeyFile))
	if err != nil {
		return nil, err
	}
	if cert.Leaf == nil {
		cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	}
	if _, ok := cert.PrivateKey.(*rsa.PrivateKey); err == nil && !ok {
		err = errors.New("the key is no RSA key")
	}
	return &cert, err
}

func create(uri string) (*tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	id, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		Subject:      pkix.Name{CommonName: shorten(Name()), Organization: []string{"Go-RED"}},
		NotBefore:    time.Now().Add(-24 * time.Hour), // clocks of machines are rarely exact
		NotAfter:     time.Now().Add(validity),
		// What OPC UA (part 6, 6.2.2) wants of a certificate signed by itself.
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment | x509.KeyUsageKeyEncipherment |
			x509.KeyUsageDataEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.SHA256WithRSA,
		URIs:                  []*url.URL{id},
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	if cert.Leaf, err = x509.ParseCertificate(der); err != nil {
		return nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The key first: without its certificate it is replaced next time.
	if err := write(KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600); err != nil {
		return nil, err
	}
	slog.Info("made a certificate for machines", "file", filepath.Join(dir, File), "sha256", Fingerprint(der))
	return cert, write(File, PEM(cert), 0o644)
}

// write replaces a file; a crash leaves the old or the new one.
func write(name string, data []byte, mode fs.FileMode) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// shorten keeps to the length a common name may have.
func shorten(name string) string {
	runes := []rune(name)
	if len(runes) > 64 {
		runes = runes[:64]
	}
	return string(runes)
}
