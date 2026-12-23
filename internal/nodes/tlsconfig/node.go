// Package tlsconfig provides the "tls-config" config node - a reusable TLS
// client/server certificate configuration referenced by ID from other
// nodes (http request, http-listener), rather than being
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
// Node-RED's PKCS#12 (.pfx/.p12) certificate bundles are not supported
// here (would need an extra dependency, golang.org/x/crypto/pkcs12, for a
// format most deployments don't use) - see docs/NODE_PALETTE_PLAN.md for
// the documented scope cut. CertType "files"/"pem"/"env" cover the same
// three ways Node-RED lets a cert/key/CA reach this node (a path on disk,
// inline PEM text, or an env var holding PEM text). Inline, the private key
// is the secret property keyPem, so it lives in the credential store and
// never in a flow file; the "key" property only holds a path or an env var
// name.
package tlsconfig

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"os"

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
	// VerifyServerCert, if false, sets InsecureSkipVerify - only for
	// testing against a self-signed peer, never recommended in production.
	VerifyServerCert bool
}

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

	certPEM, keyPEM, caPEM, err := n.loadMaterial()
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
	if len(certPEM) > 0 || len(keyPEM) > 0 {
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("tls-config: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	if len(caPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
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
	for _, part := range []string{n.CertType, n.Cert, n.Key, n.KeyPEM, n.CA, n.Passphrase} {
		fmt.Fprintf(sum, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func (n *Node) loadMaterial() (certPEM, keyPEM, caPEM []byte, err error) {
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
					Options: []registry.Option{{Value: "files", Label: "File paths"}, {Value: "pem", Label: "PEM text"}, {Value: "env", Label: "Environment variables"}},
				},
				"cert": {
					Type:    "string",
					Default: "",
					Label:   "Certificate",
					Order:   2,
					Widget:  "textarea",
				},
				"key": {
					Type:        "string",
					Default:     "",
					Label:       "Private key",
					Order:       3,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"files", "env"}},
				},
				"keyPem": {
					Type:        "string",
					Default:     "",
					Label:       "Private key",
					Order:       4,
					Widget:      "credential",
					Multiline:   true,
					VisibleWhen: &registry.Condition{Property: "certType", Values: []string{"pem"}},
				},
				"ca": {
					Type:    "string",
					Default: "",
					Label:   "CA certificate",
					Order:   5,
					Widget:  "textarea",
				},
				"passphrase": {
					Type:    "string",
					Default: "",
					Label:   "Passphrase",
					Order:   6,
					Widget:  "credential",
				},
				"servername": {
					Type:        "string",
					Default:     "",
					Label:       "Server name",
					Placeholder: "as in the certificate",
					Order:       7,
					Widget:      "text",
				},
				"verifyServerCert": {
					Type:    "boolean",
					Default: true,
					Label:   "Check the server's certificate",
					Order:   8,
					Widget:  "boolean",
				},
			},
		},
		Help: "**TLS material** for nodes that talk to servers over TLS (`http request`), where it is the client's certificate, and for an `http-listener`, where it is the server's and *CA* checks the clients. Certificate, key and CA can be file paths, PEM text or environment variable names, depending on *Source*.\n\nThe passphrase opens an encrypted private key: PKCS#8 with PBES2/AES, or the older encrypted PEM form. A key given as PEM text is kept with the credentials, not in the flow file. *Server name* replaces the name sent to the server (SNI) and checked in the certificate. Turn the check of the certificate off only for tests.\n\n" + base.FilesHelp,
		Icon: "lock",
		Tags: []string{"config", "tls", "ssl", "certificate"},
	})
	if err != nil {
		panic(err)
	}
}
