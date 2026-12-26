package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	parametersVersion = 1
	// parameterCreds keeps the secret values in the credential store. No flow
	// can have this ID.
	parameterCreds = "parameters:"
	parameterValue = "value"
)

// ErrParametersChanged means that somebody else saved in between.
var ErrParametersChanged = errors.New("the parameters were changed in the meantime")

type parameterFile struct {
	Version    int                    `json:"schemaVersion"`
	Revision   int64                  `json:"revision"`
	Parameters []parameters.Parameter `json:"parameters"`
}

// ParameterStore keeps the parameters of the server in parameters.json, and
// the secret values among the credentials.
type ParameterStore struct {
	file  string
	creds *CredentialStore

	mu       sync.Mutex
	set      *parameters.Set
	revision int64
}

// OpenParameters reads the parameters of a data directory. A damaged file is
// moved to the quarantine.
func OpenParameters(data DataDir, creds *CredentialStore) (*ParameterStore, error) {
	s := &ParameterStore{file: data.Parameters(), creds: creds}
	raw, err := os.ReadFile(s.file)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("parameters: %w", err)
	}
	var file parameterFile
	err = json.Unmarshal(raw, &file)
	if err == nil && file.Version > parametersVersion {
		// Not damaged: a newer server wrote it.
		return nil, fmt.Errorf("parameters: %s has version %d, this server knows up to %d", s.file, file.Version, parametersVersion)
	}
	if err == nil {
		s.set, err = parameters.New(s.withSecrets(file.Parameters))
	}
	if err != nil {
		to, qerr := data.QuarantineFile(s.file, "parameters")
		if qerr != nil {
			return nil, qerr
		}
		slog.Error("the parameters are damaged, moved to quarantine; starting without them", "file", to, "err", err)
		return s, nil
	}
	s.revision = file.Revision
	return s, nil
}

// withSecrets fills in the secret values. A parameter without one is left out:
// then a flow that needs it says so.
func (s *ParameterStore) withSecrets(list []parameters.Parameter) []parameters.Parameter {
	stored := s.creds.Flow(parameterCreds)
	var out []parameters.Parameter
	for _, p := range list {
		if p.Kind == parameters.Secret && p.Value == nil {
			v, ok := stored[p.Name][parameterValue]
			if !ok {
				slog.Error("the value of a secret parameter is not among the credentials", "parameter", p.Name)
				continue
			}
			p.Value = v
		}
		out = append(out, p)
	}
	return out
}

// Current returns the parameters and their revision, which every change
// raises. A nil store has none.
func (s *ParameterStore) Current() (*parameters.Set, int64) {
	if s == nil {
		return nil, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set, s.revision
}

// Replace saves list in place of the parameters of this revision. A secret
// with registry.SecretPlaceholder as its value keeps the one it has. apply is
// called with the new parameters before another change can come.
func (s *ParameterStore) Replace(revision int64, list []parameters.Parameter, apply func(before, now *parameters.Set)) error {
	if s == nil {
		return errors.New("this server keeps no parameters")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.revision {
		return ErrParametersChanged
	}
	list = append([]parameters.Parameter(nil), list...)
	for i, p := range list {
		if p.Kind != parameters.Secret || p.Value != registry.SecretPlaceholder {
			continue
		}
		old, ok := s.set.Get(p.Name)
		if !ok || old.Kind != parameters.Secret {
			return fmt.Errorf("%w %.140s: a secret needs a value", parameters.ErrInvalid, p.Name)
		}
		list[i].Value = old.Value
	}
	set, err := parameters.New(list)
	if err != nil {
		return err
	}

	file := parameterFile{Version: parametersVersion, Revision: s.revision + 1, Parameters: set.All()}
	secrets := map[string]map[string]any{}
	for i, p := range file.Parameters {
		if _, ref := registry.SecretRef(p.Value); p.Kind == parameters.Secret && !ref {
			secrets[p.Name] = map[string]any{parameterValue: p.Value}
			file.Parameters[i].Value = nil
		}
	}
	if file.Parameters == nil {
		file.Parameters = []parameters.Parameter{}
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	before := s.creds.Flow(parameterCreds)
	if err := s.creds.SetFlow(parameterCreds, secrets); err != nil {
		return fmt.Errorf("parameters: %w", err)
	}
	if err := WriteFileAtomic(s.file, raw, 0o600); err != nil {
		return errors.Join(fmt.Errorf("parameters: %w", err), s.creds.SetFlow(parameterCreds, before))
	}
	was := s.set
	s.set, s.revision = set, file.Revision
	apply(was, set)
	return nil
}
