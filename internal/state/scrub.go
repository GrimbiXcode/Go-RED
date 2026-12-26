package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// scrubbedMarker is the file in the data directory that records that
// ScrubSecrets has run to the end, and for which scrubVersion.
const scrubbedMarker = ".secrets-scrubbed"

// scrubVersion counts the times a property became secret after files could
// already hold it in the clear. Raise it with such a change: ScrubSecrets
// then runs once more over data directories scrubbed by an older build.
//
//	1  the first run (passwords of mqtt-broker, http proxy, ...)
//	2  the inline private key of tls-config (keyPem, schema version 6)
const scrubVersion = 2

// scrubbedVersion reads the version a marker records. The first marker
// held a sentence instead of a number; it counts as version 1.
func scrubbedVersion(marker string) int {
	data, err := os.ReadFile(marker)
	if err != nil {
		return 0
	}
	if v, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
		return v
	}
	return 1
}

// ScrubSecrets removes secrets kept in the clear from the flow and subflow
// files under backups/ and quarantine/, which predate the credential store
// or were set aside before it existed: CredentialFlowStore cleans the live
// files on load, but never touches these. A secret found there moves into
// creds when the store holds none for that node and property yet (under the
// flow ID, or "subflow:<id>" for a subflow), and the file is rewritten
// without it, atomically and under its old name.
//
// Each file is migrated to the current schema version first, so a property
// that a migration turned into a secret (a tls-config PEM key moving to
// keyPem) is found too; a rewritten file is therefore at the current
// version, which a restore loads unchanged.
//
// It runs once per data directory and scrubVersion: after a run without
// errors it writes a marker file and later calls return at once. A file
// that is not a JSON object (a quarantined file can be anything) or that a
// migration rejects (written by a newer build) is left alone and logged; it
// does not stop the marker. The result is the number of files rewritten.
func ScrubSecrets(data DataDir, creds *CredentialStore, secrets SecretFields) (int, error) {
	marker := filepath.Join(data.Base(), scrubbedMarker)
	if scrubbedVersion(marker) >= scrubVersion {
		return 0, nil
	}
	type dir struct {
		path    string
		subflow bool
	}
	var (
		cleaned int
		errs    []error
	)
	for _, d := range []dir{
		{data.Backups(), false},
		{data.Quarantine(), false},
		{data.SubflowBackups(), true},
		{data.SubflowQuarantine(), true},
	} {
		entries, err := os.ReadDir(d.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !e.Type().IsRegular() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
				continue
			}
			id, _, _ := strings.Cut(name, ".")
			key := id
			if d.subflow {
				key = subflowCredsKey(id)
			}
			changed, err := scrubFile(filepath.Join(d.path, name), key, creds, secrets)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if changed {
				cleaned++
			}
		}
	}
	if len(errs) > 0 {
		return cleaned, errors.Join(errs...)
	}
	if err := WriteFileAtomic(marker, []byte(strconv.Itoa(scrubVersion)+"\n"), 0o600); err != nil {
		return cleaned, err
	}
	return cleaned, nil
}

// scrubFile cleans one file; changed reports a rewrite.
func scrubFile(path, key string, creds *CredentialStore, secrets SecretFields) (changed bool, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		slog.Warn("cannot look for secrets in a file that is not a JSON object; check it by hand", "file", path)
		return false, nil
	}
	if _, err := migrate(doc); err != nil {
		slog.Warn("cannot look for secrets in a file this build cannot migrate; check it by hand", "file", path, "err", err)
		return false, nil
	}
	nodes, _ := doc["nodes"].(map[string]any)
	stored := creds.Flow(key)
	adopted := false
	for id, v := range nodes {
		node, _ := v.(map[string]any)
		typ, _ := node["type"].(string)
		config, _ := node["config"].(map[string]any)
		if config == nil {
			continue
		}
		for _, field := range secrets(typ) {
			value, ok := config[field]
			if !ok {
				continue
			}
			if _, ref := registry.SecretRef(value); ref {
				continue
			}
			delete(config, field)
			changed = true
			if value == nil || value == "" || value == registry.SecretPlaceholder {
				continue
			}
			if _, has := stored[id][field]; has {
				continue
			}
			if stored == nil {
				stored = map[string]map[string]any{}
			}
			if stored[id] == nil {
				stored[id] = map[string]any{}
			}
			stored[id][field] = value
			adopted = true
		}
	}
	if !changed {
		return false, nil
	}
	if adopted {
		if err := creds.SetFlow(key, stored); err != nil {
			return false, fmt.Errorf("store secrets from %s: %w", filepath.Base(path), err)
		}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := WriteFileAtomic(path, out, perm); err != nil {
		return false, err
	}
	return true, nil
}
