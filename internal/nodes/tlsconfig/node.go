// Package tlsconfig provides the "tls-config" config node - a reusable TLS
// client/server certificate configuration referenced by ID from other
// nodes (http request, http-listener, mqtt-broker, tcp in, ...), rather than being
// wired into a flow itself (see docs/NODE_PALETTE_PLAN.md, Phase 6's
// config-node concept).
//
// A consuming node resolves this node's live instance via
// registry.NodeRuntime.GetNode(configNodeID) (populated from a plain
// string config property, e.g. Config["tls"] = "<tls-config node ID>") and
// type-asserts it to Provider - a direct Go import between the two node
// packages, not a registry-mediated interface, since only a handful of
// node types need it.
//
// CertType "files"/"pem"/"env" are the three ways Node-RED lets a
// cert/key/CA reach this node (a path on disk, inline PEM text, or an env var
// holding PEM text); "p12" is a PKCS#12 file (.p12, .pfx) that holds all of
// them. Inline, the private key is the secret property keyPem, so it lives in
// the credential store and never in a flow file; the "key" property only
// holds a path or an env var name.
//
// use.go is for nodes that connect with TLS, expiry.go watches when the
// certificates end.
package tlsconfig

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"os"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Provider is implemented by tls-config nodes (this package's Node),
// exposing a ready-to-use *tls.Config to a consuming node.
type Provider interface {
	TLSConfig() (*tls.Config, error)
}

// Node holds a TLS-config node's configuration.
type Node struct {
	// CertType is "files" (Cert/Key/CA are filesystem paths), "pem"
	// (Cert/Key/CA are literal PEM text), or "env" (Cert/Key/CA name
	// environment variables holding PEM text). Default "files".
	CertType string
	Cert     string
	// Key is the private key's path ("files") or env var name ("env").
	Key string
	// KeyPEM is the private key as PEM text ("pem"), a secret property.
	KeyPEM string
	CA     string
	// ServerName overrides the TLS ServerName (SNI) sent to the peer;
	// empty uses the connection's own target host.
	ServerName string
	// Passphrase decrypts an encrypted private key (a secret property).
	Passphrase string
	// P12 is the path of a PKCS#12 file ("p12"), opened with Passphrase.
	P12 string
	// VerifyServerCert, if false, sets InsecureSkipVerify - only for
	// testing against a self-signed peer, never recommended in production.
	VerifyServerCert bool

	rt       *registry.NodeRuntime
	stop     chan struct{}
	stopOnce sync.Once
	closed   bool // guarded by watchedMu
}

// material is what a node loads: PEM text, the key not encrypted.
type material struct{ cert, key, ca []byte }

// TLSConfig builds a *tls.Config from Node's configuration, loading
// Cert/Key/CA per CertType. Returns a zero-value-safe *tls.Config with just
// ServerName/InsecureSkipVerify set if no certificate is configured (valid
// for a client that only needs to verify the server, not present a client
// certificate).
func (n *Node) TLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{
		ServerName:         n.ServerName,
		InsecureSkipVerify: !n.VerifyServerCert,
	}

	m, err := n.load()
	if err != nil {
		return nil, err
	}
	if len(m.cert) > 0 || len(m.key) > 0 {
		cert, err := tls.X509KeyPair(m.cert, m.key)
		if err != nil {
			return nil, fmt.Errorf("tls-config: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	if len(m.ca) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(m.ca) {
			return nil, fmt.Errorf("tls-config: no valid certificates found in CA PEM data")
		}
		cfg.RootCAs = pool
	}

	return cfg, nil
}

// Identity is equal for nodes that load the same certificates the same way,
// so that listeners of several flows can tell whether they fit on one port.
func (n *Node) Identity() string {
	sum := sha256.New()
	for _, part := range []string{n.CertType, n.Cert, n.Key, n.KeyPEM, n.CA, n.P12, n.Passphrase} {
		fmt.Fprintf(sum, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func (n *Node) load() (*material, error) {
	if n.CertType == "p12" {
		return n.loadP12()
	}
	certPEM, keyPEM, caPEM, err := n.loadPEM()
	if err != nil {
		return nil, err
	}
	if n.Passphrase != "" {
		if keyPEM, err = decryptKey(keyPEM, n.Passphrase); err != nil {
			return nil, err
		}
	} else if bytes.Contains(keyPEM, []byte("ENCRYPTED")) {
		return nil, fmt.Errorf("tls-config: the private key is encrypted; set the passphrase")
	}
	return &material{cert: certPEM, key: keyPEM, ca: caPEM}, nil
}

func (n *Node) loadPEM() (certPEM, keyPEM, caPEM []byte, err error) {
	switch n.CertType {
	case "", "files":
		if certPEM, err = readIfSet(n.Cert); err != nil {
			return nil, nil, nil, err
		}
		if keyPEM, err = readIfSet(n.Key); err != nil {
			return nil, nil, nil, err
		}
		if caPEM, err = readIfSet(n.CA); err != nil {
			return nil, nil, nil, err
		}
		return certPEM, keyPEM, caPEM, nil
	case "pem":
		return []byte(n.Cert), []byte(n.KeyPEM), []byte(n.CA), nil
	case "env":
		for _, name := range []string{n.Cert, n.Key, n.CA} {
			if hostguard.IsSetting(name) {
				return nil, nil, nil, fmt.Errorf("tls-config: %s is a setting of the server and not available to flows", name)
			}
			if _, ok := hostguard.LookupEnv(name); name != "" && !ok {
				return nil, nil, nil, fmt.Errorf("tls-config: the variable %s is not set, or not released to flows (setting flows.env)", name)
			}
		}
		cert, _ := hostguard.LookupEnv(n.Cert)
		key, _ := hostguard.LookupEnv(n.Key)
		ca, _ := hostguard.LookupEnv(n.CA)
		return []byte(cert), []byte(key), []byte(ca), nil
	default:
		return nil, nil, nil, fmt.Errorf("tls-config: unsupported certType %q", n.CertType)
	}
}

func readIfSet(name string) ([]byte, error) {
	if name == "" {
		return nil, nil
	}
	path, err := hostguard.File(name)
	if err != nil {
		return nil, fmt.Errorf("tls-config: read %s: %w", name, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("tls-config: read %s: %w", name, err)
	}
	return data, nil
}

// Validate checks the configuration; SetConfig calls it.
func (n *Node) Validate() error {
	switch n.CertType {
	case "", "files", "pem", "env":
		return nil
	case "p12":
		if n.P12 == "" {
			return fmt.Errorf("tls-config: the PKCS#12 file is missing")
		}
		return nil
	default:
		return fmt.Errorf("tls-config: unsupported certType %q", n.CertType)
	}
}

// SetConfig implements registry.Node. Config nodes have no ports and
// implement nothing else; consumers reach them through
// registry.NodeRuntime.GetNode.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.CertType = "files"
	if ct, ok := config["certType"].(string); ok && ct != "" {
		n.CertType = ct
	}
	if v, ok := config["cert"].(string); ok {
		n.Cert = v
	}
	if v, ok := config["key"].(string); ok {
		n.Key = v
	}
	if v, ok := config["ca"].(string); ok {
		n.CA = v
	}
	n.P12, _ = config["p12"].(string)
	n.KeyPEM, _ = config["keyPem"].(string)
	n.Passphrase, _ = config["passphrase"].(string)
	if v, ok := config["servername"].(string); ok {
		n.ServerName = v
	}
	if v, ok := config["verifyServerCert"].(bool); ok {
		n.VerifyServerCert = v
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("tls-config", func() registry.Node {
		return &Node{CertType: "files", VerifyServerCert: true}
	}, registry.NodeMetadata{
		ID:          "tls-config",
		Type:        "tls-config",
		Name:        "TLS Config",
		Description: "Certificates and keys for TLS connections",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"certType": {
					Type:    "string",
					Default: "files",
					Label:   "Source",
					Order:   1,
					Widget:  "select",
					Options: []registry.Option{{Value: "files", Label: "File paths"}, {Value: "pem", Label: "PEM text"}, {Value: "p12", Label: "PKCS#12 file (.p12, .pfx)"}, {Value: "env", Label: "Environment variables"}},
				},
				"cert": {
					Type:        "string",
					Default:     "",
					Label:       "Certificate",
					Order:       3,
					Widget:      "textarea",
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"files", "pem", "env"}},
				},
				"key": {
					Type:        "string",
					Default:     "",
					Label:       "Private key",
					Order:       4,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"files", "env"}},
				},
				"keyPem": {
					Type:        "string",
					Default:     "",
					Label:       "Private key",
					Order:       5,
					Widget:      "credential",
					Multiline:   true,
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"pem"}},
				},
				"ca": {
					Type:        "string",
					Default:     "",
					Label:       "CA certificate",
					Order:       6,
					Widget:      "textarea",
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"files", "pem", "env"}},
				},
				"p12": {
					Type:        "string",
					Default:     "",
					Label:       "File",
					Placeholder: "certs/press-07.p12",
					Order:       2,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"p12"}},
				},
				"passphrase": {
					Type:    "string",
					Default: "",
					Label:   "Passphrase",
					Order:   7,
					Widget:  "credential",
				},
				"servername": {
					Type:        "string",
					Default:     "",
					Label:       "Server name",
					Placeholder: "as in the certificate",
					Order:       8,
					Widget:      "text",
				},
				"verifyServerCert": {
					Type:    "boolean",
					Default: true,
					Label:   "Check the server's certificate",
					Order:   9,
					Widget:  "boolean",
				},
			},
		},
		Help: "**Certificates for TLS.** For nodes that connect to others (`http request`, `mqtt-broker`, `websocket-client`, `tcp in`, `tcp out`, `tcp request`) *CA* says whose servers to trust, and the certificate shows the server who is calling. For an `http-listener` and a listening `tcp in` it is the server's certificate, and *CA* checks the clients. Without a CA the certificate authorities of the computer count.\n\n" +
			"*Source*: file paths, a PKCS#12 file with certificate, key and CA in one, PEM text, or names of environment variables. The passphrase opens the PKCS#12 file or an encrypted private key: PKCS#8 with PBES2/AES, or the older encrypted PEM form. A key given as PEM text is kept with the credentials, not in the flow file.\n\n" +
			"The node shows how long its certificates are valid, in yellow for the last 30 days and in red once they have ended. Files are read again for every new connection and at least every twelve hours, so a renewed certificate needs no deploy.\n\n" +
			"*Server name* replaces the name sent to the server (SNI) and checked in the certificate. Turn the check of the certificate off only for tests.\n\n" + base.FilesHelp,
		Icon: "lock",
		Tags: []string{"config", "tls", "ssl", "certificate", "mtls", "pkcs12", "p12", "pfx"},
	})
	if err != nil {
		panic(err)
	}
}
