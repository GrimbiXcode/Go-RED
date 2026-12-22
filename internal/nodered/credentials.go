package nodered

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// Errors of DecryptCredentials.
var (
	// ErrCredentialsEncrypted: the file is encrypted and no secret was given.
	ErrCredentialsEncrypted = errors.New("flows_cred.json is encrypted; give the credentialSecret of the Node-RED installation")
	// ErrCredentialSecret: the secret does not decrypt the file.
	ErrCredentialSecret = errors.New("the credentialSecret does not decrypt flows_cred.json")
)

// Credentials are the contents of Node-RED's flows_cred.json: per node ID
// the node's credentials (user, password, ...).
type Credentials map[string]map[string]interface{}

// DecryptCredentials reads a flows_cred.json. Node-RED writes it either in
// the clear (credentialSecret: false) or as {"$": iv + ciphertext}: the IV
// as 32 hex digits, then the JSON encrypted with AES-256-CTR under the
// SHA-256 of the credentialSecret, in base64. Without credentialSecret in
// its settings Node-RED generates one and keeps it as _credentialSecret in
// .config.runtime.json.
func DecryptCredentials(data []byte, secret string) (Credentials, error) {
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(data, &outer); err != nil {
		return nil, fmt.Errorf("flows_cred.json is not a JSON object: %w", err)
	}
	plain := data
	if raw, encrypted := outer["$"]; encrypted && len(outer) == 1 {
		var sealed string
		if err := json.Unmarshal(raw, &sealed); err != nil || len(sealed) < 32 {
			return nil, errors.New("flows_cred.json: malformed encrypted credentials")
		}
		if secret == "" {
			return nil, ErrCredentialsEncrypted
		}
		iv, err := hex.DecodeString(sealed[:32])
		if err != nil {
			return nil, errors.New("flows_cred.json: malformed encrypted credentials")
		}
		ciphertext, err := base64.StdEncoding.DecodeString(sealed[32:])
		if err != nil {
			return nil, errors.New("flows_cred.json: malformed encrypted credentials")
		}
		key := sha256.Sum256([]byte(secret))
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return nil, err
		}
		plain = make([]byte, len(ciphertext))
		cipher.NewCTR(block, iv).XORKeyStream(plain, ciphertext)
	}
	var creds Credentials
	dec := json.NewDecoder(bytes.NewReader(plain))
	if err := dec.Decode(&creds); err != nil {
		if len(outer) == 1 && outer["$"] != nil {
			return nil, ErrCredentialSecret
		}
		return nil, fmt.Errorf("flows_cred.json: %w", err)
	}
	return creds, nil
}

// Envelope is the import body that brings the credentials along with a
// Node-RED export:
//
//	{"flows": [...flows.json...], "credentials": {...flows_cred.json...}, "credentialSecret": "..."}
//
// credentials and credentialSecret are optional.
type Envelope struct {
	Flows            json.RawMessage `json:"flows"`
	Credentials      json.RawMessage `json:"credentials,omitempty"`
	CredentialSecret string          `json:"credentialSecret,omitempty"`
}

// ParseEnvelope reports whether data is an Envelope: a JSON object whose
// "flows" is a Node-RED export (an array).
func ParseEnvelope(data []byte) (*Envelope, bool) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil || !IsExport(env.Flows) {
		return nil, false
	}
	return &env, true
}

// ImportEnvelope imports env.Flows with the credentials of
// env.Credentials. Credentials that cannot be read (no secret or a wrong
// one) do not stop the import: the flows come without secrets and a
// warning says why.
func ImportEnvelope(env *Envelope) (*ImportResult, error) {
	var creds Credentials
	var problem error
	if len(env.Credentials) > 0 && string(env.Credentials) != "null" {
		creds, problem = DecryptCredentials(env.Credentials, env.CredentialSecret)
	}
	result, err := ImportWithCredentials(env.Flows, creds)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		result.Warnings = append([]string{problem.Error() + "; the flows were imported without their secrets"}, result.Warnings...)
	}
	return result, nil
}
