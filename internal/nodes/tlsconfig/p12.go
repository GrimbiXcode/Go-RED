package tlsconfig

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"

	"software.sslmate.com/src/go-pkcs12"
)

// loadP12 reads a PKCS#12 file. The certificates beside the own one are sent
// with it as its chain, and are the CAs to trust; a file without them trusts
// those of the computer.
func (n *Node) loadP12() (*material, error) {
	data, err := readIfSet(n.P12)
	if err != nil {
		return nil, err
	}
	var m material
	add := func(to *[]byte, cert *x509.Certificate) {
		*to = append(*to, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
	}
	key, cert, others, err := pkcs12.DecodeChain(data, n.Passphrase)
	if err != nil {
		if errors.Is(err, pkcs12.ErrIncorrectPassword) {
			return nil, fmt.Errorf("tls-config: %s: wrong passphrase", n.P12)
		}
		// Java writes files that hold only CAs.
		trusted, trustErr := pkcs12.DecodeTrustStore(data, n.Passphrase)
		if trustErr != nil || len(trusted) == 0 {
			return nil, fmt.Errorf("tls-config: read %s: %w", n.P12, err)
		}
		for _, ca := range trusted {
			add(&m.ca, ca)
		}
		return &m, nil
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("tls-config: read %s: %w", n.P12, err)
	}
	m.key = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	add(&m.cert, cert)
	for _, ca := range others {
		add(&m.cert, ca)
		add(&m.ca, ca)
	}
	return &m, nil
}
