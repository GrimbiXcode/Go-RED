package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DataDir is the layout of the server's data directory (-data-dir). Every
// store in this package keeps its files in its own part of it:
//
//	flows/<flowID>.json                  FlowStore: the live flows
//	flows/_shared.json                   FlowStore: the config nodes shared by all flows
//	backups/<flowID>.<UTC stamp>.json    FlowStore: earlier versions
//	quarantine/<flowID>.<UTC stamp>.json FlowStore: files that did not parse
//	subflows/<subflowID>.json            SubflowStore: subflow definitions
//	backups/subflows/, quarantine/subflows/  SubflowStore's backups and quarantine
//	files/...                            the files of flows, unless flows.files names other directories
//	context/<store>/...                  FileContextStorage: persistent context
//	points.json                          points.Manager: definitions of the data points
//	history.db                           timeline.Store: history of the data points, command log
//	queues.db                            queue.Store: the messages of queue nodes (0600)
//	audit.db                             audit.Log: who did what (0600)
//	deploys.db                           deploys.Store: what each deploy made run (0600)
//	instance.json                        instance: the ID of this server
//	certificate/                         appcert: the certificate this server shows to machines, and its key (0600)
//	dashboards/<id>.json                 dashboard.Store: the dashboards
//	.sessions.json, .devices.json        adminauth: logins and paired devices, hashed tokens (0600)
//	credentials.json                     CredentialStore: encrypted secrets (0600)
//	.credential-secret                   CredentialStore: generated key without credentialSecret (0600)
//	.secrets-scrubbed                    ScrubSecrets: backups and quarantine are clean
//
// A new store gets its own entry here rather than a path of its own
// choosing.
type DataDir struct {
	base string
}

// OpenDataDir creates the directory if needed. A missing directory is not
// an error, a path blocked by a file is.
func OpenDataDir(base string) (DataDir, error) {
	if err := os.MkdirAll(base, 0o755); err != nil {
		return DataDir{}, fmt.Errorf("data directory: %w", err)
	}
	return DataDir{base: base}, nil
}

// Base is the data directory itself.
func (d DataDir) Base() string { return d.base }

// Flows is the directory of the live flow files.
func (d DataDir) Flows() string { return filepath.Join(d.base, "flows") }

// Backups is the directory of flow backups.
func (d DataDir) Backups() string { return filepath.Join(d.base, "backups") }

// Quarantine is the directory unparseable flow files are moved to.
func (d DataDir) Quarantine() string { return filepath.Join(d.base, "quarantine") }

// Subflows is the directory of the subflow definition files.
func (d DataDir) Subflows() string { return filepath.Join(d.base, "subflows") }

// SubflowBackups is the directory of subflow backups.
func (d DataDir) SubflowBackups() string { return filepath.Join(d.Backups(), "subflows") }

// SubflowQuarantine is the directory unparseable subflow files are moved to.
func (d DataDir) SubflowQuarantine() string { return filepath.Join(d.Quarantine(), "subflows") }

// Library holds the library entries, one folder per kind.
func (d DataDir) Library() string { return filepath.Join(d.base, "library") }

// Project is the Git repository with the versions of the flows.
func (d DataDir) Project() string { return filepath.Join(d.base, "project") }

// Points is the file with the definitions of the data points.
func (d DataDir) Points() string { return filepath.Join(d.base, "points.json") }

// History is the database with the history of the data points.
func (d DataDir) History() string { return filepath.Join(d.base, "history.db") }

// Queues is the database with the messages of queue nodes.
func (d DataDir) Queues() string { return filepath.Join(d.base, "queues.db") }

// Audit is the database with the log of who did what.
func (d DataDir) Audit() string { return filepath.Join(d.base, "audit.db") }

// Deploys is the database with what each deploy made run.
func (d DataDir) Deploys() string { return filepath.Join(d.base, "deploys.db") }

// Instance is the file with the ID of this server.
func (d DataDir) Instance() string { return filepath.Join(d.base, "instance.json") }

// Certificate is the directory with the certificate this server shows to
// machines.
func (d DataDir) Certificate() string { return filepath.Join(d.base, "certificate") }

// Parameters is the file with the parameters of this server, without the
// secret values.
func (d DataDir) Parameters() string { return filepath.Join(d.base, "parameters.json") }

// QuarantineDatabase moves a damaged SQLite file and what belongs to it to
// the quarantine and returns its new name.
func (d DataDir) QuarantineDatabase(file string) (string, error) {
	ext := filepath.Ext(file)
	to := filepath.Join(d.Quarantine(), strings.TrimSuffix(filepath.Base(file), ext)+"."+time.Now().UTC().Format("20060102T150405.000")+ext)
	if err := os.MkdirAll(d.Quarantine(), 0o755); err != nil {
		return "", fmt.Errorf("quarantine: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm", ""} {
		if err := os.Rename(file+suffix, to+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("quarantine: %w", err)
		}
	}
	return to, nil
}

// Dashboards is the directory of the dashboard files.
func (d DataDir) Dashboards() string { return filepath.Join(d.base, "dashboards") }

// QuarantineFile moves a file that cannot be read to the quarantine as
// <name>.<UTC stamp>.json and returns its new path.
func (d DataDir) QuarantineFile(path, name string) (string, error) {
	if err := os.MkdirAll(d.Quarantine(), 0o755); err != nil {
		return "", fmt.Errorf("quarantine: %w", err)
	}
	to := filepath.Join(d.Quarantine(), name+"."+time.Now().UTC().Format("20060102T150405.000Z")+".json")
	if err := os.Rename(path, to); err != nil {
		return "", fmt.Errorf("quarantine: %w", err)
	}
	return to, nil
}

// Context is the directory of the localfilesystem context stores.
func (d DataDir) Context() string { return filepath.Join(d.base, "context") }

// WriteFileAtomic writes data to path through a temporary file next to it
// that is fsynced, given perm and renamed over the target, so readers see
// either the old file or the complete new one and a crash never leaves a
// truncated file. Every store writes through it.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	fail := func(step string, err error) error {
		_ = os.Remove(tmpName)
		return fmt.Errorf("%s %s: %w", step, filepath.Base(path), err)
	}

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fail("write", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fail("sync", err)
	}
	if err := tmp.Close(); err != nil {
		return fail("close", err)
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return fail("chmod", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fail("replace", err)
	}
	return nil
}
