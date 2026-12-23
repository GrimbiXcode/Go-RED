package state

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
)

// ErrCredentialSecret means credentials.json cannot be decrypted with the
// configured credentialSecret (nor with a previously generated key).
var ErrCredentialSecret = errors.New("credentials cannot be decrypted with the configured credentialSecret")

// Credentials maps flow ID -> node ID -> property -> secret value.
type Credentials map[string]map[string]map[string]any

// credentialFile is the on-disk shape of credentials.json. Data is the
// base64 of nonce || AES-256-GCM ciphertext of the JSON Credentials; the key
// is SHA-256 of the secret.
type credentialFile struct {
	Version int    `json:"version"`
	Cipher  string `json:"cipher"`
	Data    string `json:"data"`
}

const (
	credentialFileVersion = 1
	credentialCipher      = "aes-256-gcm"
	credentialFileName    = "credentials.json"
	generatedSecretName   = ".credential-secret"
)

// SecretFiles are the files of the credential store in a data directory.
func SecretFiles(dataDir string) []string {
	return []string{filepath.Join(dataDir, credentialFileName), filepath.Join(dataDir, generatedSecretName)}
}

// CredentialStore keeps node secrets encrypted in credentials.json (mode
// 0600) in the data directory, Node-RED's flows_cred.json. The key comes
// from credentialSecret; without one a random key is generated once and
// kept in .credential-secret (0600) next to it, as Node-RED keeps its
// generated _credentialSecret. Every change is written at once (secrets
// change rarely).
type CredentialStore struct {
	path string
	key  []byte

	mu    sync.RWMutex
	creds Credentials
}

// CredentialOptions configures OpenCredentialStore.
type CredentialOptions struct {
	// Secret is credentialSecret; empty means a generated key.
	Secret string
}

// OpenCredentialStore loads (or creates) the credential store of data. It
// reports whether a generated key is in use, so the caller can warn that
// the secret lives next to the data. With a Secret that cannot decrypt an
// existing file it tries the generated key and, when that works,
// re-encrypts with the Secret and removes the generated key (switching from
// the default to an explicit secret, as Node-RED does). Otherwise it fails
// with ErrCredentialSecret and leaves the file alone.
func OpenCredentialStore(data DataDir, opts CredentialOptions) (*CredentialStore, bool, error) {
	s := &CredentialStore{path: filepath.Join(data.Base(), credentialFileName), creds: Credentials{}}
	generatedPath := filepath.Join(data.Base(), generatedSecretName)

	if opts.Secret == "" {
		secret, err := loadOrCreateSecret(generatedPath)
		if err != nil {
			return nil, true, err
		}
		s.key = deriveKey(secret)
		if err := s.load(); err != nil {
			return nil, true, err
		}
		return s, true, nil
	}

	s.key = deriveKey(opts.Secret)
	err := s.load()
	if err == nil || !errors.Is(err, ErrCredentialSecret) {
		return s, false, err
	}
	generated, readErr := os.ReadFile(generatedPath)
	if readErr != nil {
		return nil, false, err
	}
	old := &CredentialStore{path: s.path, key: deriveKey(strings.TrimSpace(string(generated))), creds: Credentials{}}
	if old.load() != nil {
		return nil, false, err
	}
	s.creds = old.creds
	if err := s.save(); err != nil {
		return nil, false, err
	}
	_ = os.Remove(generatedPath)
	return s, false, nil
}

func deriveKey(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// loadOrCreateSecret reads the generated key or creates a new random one.
func loadOrCreateSecret(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		if secret := strings.TrimSpace(string(raw)); secret != "" {
			return secret, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read credential key: %w", err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate credential key: %w", err)
	}
	secret := hex.EncodeToString(buf)
	if err := WriteFileAtomic(path, []byte(secret+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write credential key: %w", err)
	}
	return secret, nil
}

// load reads and decrypts the file; a missing file is an empty store.
func (s *CredentialStore) load() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read credentials: %w", err)
	}
	var file credentialFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("credentials file is not valid JSON: %w", err)
	}
	if file.Version != credentialFileVersion || file.Cipher != credentialCipher {
		return fmt.Errorf("credentials file has unknown version %d / cipher %q", file.Version, file.Cipher)
	}
	sealed, err := base64.StdEncoding.DecodeString(file.Data)
	if err != nil {
		return fmt.Errorf("credentials file data: %w", err)
	}
	gcm, err := s.gcm()
	if err != nil {
		return err
	}
	if len(sealed) < gcm.NonceSize() {
		return ErrCredentialSecret
	}
	plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	if err != nil {
		return ErrCredentialSecret
	}
	creds := Credentials{}
	if err := json.Unmarshal(plain, &creds); err != nil {
		return fmt.Errorf("decrypted credentials are not valid JSON: %w", err)
	}
	s.creds = creds
	return nil
}

func (s *CredentialStore) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// save encrypts and writes the store. Callers hold s.mu (or own s).
func (s *CredentialStore) save() error {
	if len(s.creds) == 0 {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove credentials: %w", err)
		}
		return nil
	}
	plain, err := json.Marshal(s.creds)
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	gcm, err := s.gcm()
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("credential nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	data, err := json.MarshalIndent(credentialFile{
		Version: credentialFileVersion,
		Cipher:  credentialCipher,
		Data:    base64.StdEncoding.EncodeToString(sealed),
	}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.path, data, 0o600)
}

// Flow returns a copy of the secrets of one flow (node ID -> property ->
// value); nil when there are none.
func (s *CredentialStore) Flow(flowID string) map[string]map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return copyFlowCreds(s.creds[flowID])
}

// SetFlow replaces the secrets of one flow and writes the file if anything
// changed. An empty map removes the flow.
func (s *CredentialStore) SetFlow(flowID string, nodes map[string]map[string]any) error {
	nodes = copyFlowCreds(nodes)
	s.mu.Lock()
	defer s.mu.Unlock()
	if reflect.DeepEqual(s.creds[flowID], nodes) {
		return nil
	}
	previous, had := s.creds[flowID]
	if len(nodes) == 0 {
		delete(s.creds, flowID)
	} else {
		s.creds[flowID] = nodes
	}
	if err := s.save(); err != nil {
		if had {
			s.creds[flowID] = previous
		} else {
			delete(s.creds, flowID)
		}
		return err
	}
	return nil
}

// DeleteFlow removes the secrets of one flow.
func (s *CredentialStore) DeleteFlow(flowID string) error {
	return s.SetFlow(flowID, nil)
}

func copyFlowCreds(nodes map[string]map[string]any) map[string]map[string]any {
	if len(nodes) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(nodes))
	for id, fields := range nodes {
		if len(fields) == 0 {
			continue
		}
		c := make(map[string]any, len(fields))
		for k, v := range fields {
			c[k] = v
		}
		out[id] = c
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
