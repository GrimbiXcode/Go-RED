package opcua

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // only shown, for tools that show nothing else
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uapolicy"

	"github.com/GrimbiXcode/Go-RED/internal/appcert"
)

// How messages are protected.
const (
	ModeEncrypt = "encrypt" // signed and encrypted
	ModeSign    = "sign"
	ModeNone    = "none"
)

var modes = map[string]ua.MessageSecurityMode{
	ModeEncrypt: ua.MessageSecurityModeSignAndEncrypt,
	ModeSign:    ua.MessageSecurityModeSign,
	ModeNone:    ua.MessageSecurityModeNone,
}

// IsMode reports whether mode is one of the modes.
func IsMode(mode string) bool { return modes[mode] != ua.MessageSecurityModeInvalid }

func modeName(mode ua.MessageSecurityMode) string {
	for name, m := range modes {
		if m == mode {
			return name
		}
	}
	return "unknown"
}

// PolicyBest takes the best of Policies that the server offers.
const PolicyBest = "best"

// Policies are the security policies, the best first. OldPolicies are broken
// or on their way there, and only taken if they are asked for.
var (
	Policies    = []string{"Aes256Sha256RsaPss", "Basic256Sha256", "Aes128Sha256RsaOaep"}
	OldPolicies = []string{"Basic256", "Basic128Rsa15"}
)

// IsPolicy reports whether policy is PolicyBest or one of the policies.
func IsPolicy(policy string) bool {
	return policy == PolicyBest || slices.Contains(Policies, policy) || slices.Contains(OldPolicies, policy)
}

const policyPrefix = "http://opcfoundation.org/UA/SecurityPolicy#"

// policyName is without the underscores that some URIs have.
func policyName(uri string) string {
	return strings.ReplaceAll(strings.TrimPrefix(uri, policyPrefix), "_", "")
}

// How flows log in.
const (
	LoginNone        = "none"
	LoginUser        = "user"
	LoginCertificate = "certificate"
)

var logins = map[string]ua.UserTokenType{
	LoginNone:        ua.UserTokenTypeAnonymous,
	LoginUser:        ua.UserTokenTypeUserName,
	LoginCertificate: ua.UserTokenTypeCertificate,
}

// IsLogin reports whether login is one of the ways to log in.
func IsLogin(login string) bool { _, ok := logins[login]; return ok }

const binaryTransport = "http://opcfoundation.org/UA-Profile/Transport/uatcp-uasc-uabinary"

// Offer is one way a server lets clients connect.
type Offer struct {
	Mode, Policy string
	Logins       []string
}

func (o Offer) String() string {
	if o.Mode == ModeNone {
		return "no security"
	}
	if o.Mode == ModeSign {
		return "signed with " + o.Policy
	}
	return "encrypted with " + o.Policy
}

func offerOf(e *ua.EndpointDescription) Offer {
	o := Offer{Mode: modeName(e.SecurityMode), Policy: policyName(e.SecurityPolicyURI)}
	for _, t := range e.UserIdentityTokens {
		for name, kind := range logins {
			if t.TokenType == kind && !slices.Contains(o.Logins, name) {
				o.Logins = append(o.Logins, name)
			}
		}
	}
	slices.Sort(o.Logins)
	return o
}

// usable are the endpoints this client could use.
func usable(endpoints []*ua.EndpointDescription) []*ua.EndpointDescription {
	return slices.DeleteFunc(slices.Clone(endpoints), func(e *ua.EndpointDescription) bool {
		return e == nil || e.TransportProfileURI != "" && e.TransportProfileURI != binaryTransport
	})
}

// choose picks the endpoint to connect to.
func choose(endpoints []*ua.EndpointDescription, mode, policy, login string) (*ua.EndpointDescription, error) {
	rank := func(e *ua.EndpointDescription) int {
		name := policyName(e.SecurityPolicyURI)
		switch {
		case modeName(e.SecurityMode) != mode:
			return -1
		case mode == ModeNone:
			return 0
		case policy == PolicyBest:
			return slices.Index(Policies, name)
		case policy == name:
			return 0
		}
		return -1
	}
	endpoints = usable(endpoints)
	var fits []*ua.EndpointDescription
	var offers []string
	for _, e := range endpoints {
		if rank(e) >= 0 {
			fits = append(fits, e)
		}
		if text := offerOf(e).String(); !slices.Contains(offers, text) {
			offers = append(offers, text)
		}
	}
	if len(fits) == 0 {
		if len(offers) == 0 {
			return nil, setupError{errors.New("the server offers no connection that Go-RED can use")}
		}
		return nil, setupError{fmt.Errorf("the server does not offer the security that is set; it offers: %s", strings.Join(offers, ", "))}
	}
	slices.SortStableFunc(fits, func(a, b *ua.EndpointDescription) int { return cmp.Compare(rank(a), rank(b)) })
	var accepted []string
	for _, e := range fits {
		o := offerOf(e)
		// An empty list says nothing about what the server takes.
		if len(e.UserIdentityTokens) == 0 || slices.Contains(o.Logins, login) {
			return withSafeLogin(e, login), nil
		}
		accepted = append(accepted, o.Logins...)
	}
	slices.Sort(accepted)
	return nil, setupError{fmt.Errorf("the server does not accept this kind of login; it accepts: %s", strings.Join(slices.Compact(accepted), ", "))}
}

// withSafeLogin puts the ways to log in that encrypt the password first. On a
// connection without security the library takes the first one it finds.
func withSafeLogin(e *ua.EndpointDescription, login string) *ua.EndpointDescription {
	c := *e
	c.UserIdentityTokens = slices.Clone(e.UserIdentityTokens)
	slices.SortStableFunc(c.UserIdentityTokens, func(a, b *ua.UserTokenPolicy) int {
		return cmp.Compare(inClear(a, e), inClear(b, e))
	})
	return &c
}

func inClear(t *ua.UserTokenPolicy, e *ua.EndpointDescription) int {
	policy := cmp.Or(t.SecurityPolicyURI, e.SecurityPolicyURI)
	if policy == ua.SecurityPolicyURINone && t.TokenType == ua.UserTokenTypeUserName {
		return 1
	}
	return 0
}

// Trust decides whether a certificate is that of the server.
type Trust struct {
	// Any accepts every certificate: for tests.
	Any bool
	// Fingerprints are the SHA-256 of accepted certificates.
	Fingerprints []string
	// Roots are certificate authorities, nil for none.
	Roots func() (*x509.CertPool, error)
}

// UntrustedError is a server whose certificate nobody accepted.
type UntrustedError struct{ Fingerprint string }

func (e *UntrustedError) Error() string {
	return "the certificate of the server is not accepted yet; its SHA-256 is " + e.Fingerprint
}

// hostOf is the name or address that a certificate has to be for.
func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// check decides about the certificate of the server at host.
func (t Trust) check(chain []byte, host string) error {
	if t.Any {
		return nil
	}
	certs, err := x509.ParseCertificates(chain)
	if err != nil || len(certs) == 0 {
		return setupError{errors.New("the server has no usable certificate")}
	}
	fingerprint := appcert.Fingerprint(certs[0].Raw)
	// Whoever accepted exactly this one does not depend on its dates, which
	// are long over in many machines.
	if slices.Contains(t.Fingerprints, fingerprint) {
		return nil
	}
	if t.Roots == nil {
		return setupError{&UntrustedError{fingerprint}}
	}
	roots, err := t.Roots()
	if err != nil {
		return setupError{err}
	}
	between := x509.NewCertPool()
	for _, c := range certs[1:] {
		between.AddCert(c)
	}
	if _, err := certs[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: between, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return setupError{fmt.Errorf("%w (%v)", &UntrustedError{fingerprint}, err)}
	}
	// The authority signs for others, too: each of them could pretend to be
	// this server.
	if err := certs[0].VerifyHostname(host); err != nil {
		return setupError{fmt.Errorf("%w (it is from the authority, but not for %s)", &UntrustedError{fingerprint}, host)}
	}
	return nil
}

var notHex = regexp.MustCompile(`[\s:-]`)

// ParseFingerprint returns text the way appcert.Fingerprint writes it.
func ParseFingerprint(text string) (string, error) {
	plain := strings.ToUpper(notHex.ReplaceAllString(text, ""))
	if !regexp.MustCompile(`^[0-9A-F]{64}$`).MatchString(plain) {
		return "", fmt.Errorf("%.100q is no SHA-256 fingerprint of a certificate", text)
	}
	var pairs []string
	for i := 0; i < len(plain); i += 2 {
		pairs = append(pairs, plain[i:i+2])
	}
	return strings.Join(pairs, ":"), nil
}

// Certificate is what people compare before they accept a server.
type Certificate struct {
	Subject, Issuer     string
	NotBefore, NotAfter time.Time
	URI                 string // of the application
	SHA256, SHA1        string
}

// Describe reads a certificate (DER), or the first one of a chain.
func Describe(chain []byte) (Certificate, error) {
	cert, err := uapolicy.ParseCertificate(chain)
	if err != nil {
		return Certificate{}, errors.New("this is no usable certificate")
	}
	short := sha1.Sum(cert.Raw) //nolint:gosec // see the import
	out := Certificate{Subject: cert.Subject.String(), Issuer: cert.Issuer.String(), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter,
		SHA256: appcert.Fingerprint(cert.Raw), SHA1: appcert.Pairs(short[:])}
	if len(cert.URIs) > 0 {
		out.URI = cert.URIs[0].String()
	}
	return out, nil
}
