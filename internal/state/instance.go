package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/google/uuid"
)

// InstanceID returns the ID of the server that a data directory belongs to,
// and makes one the first time. A copy of the directory has the same ID until
// instance.json is deleted from it.
func InstanceID(data DataDir) (string, error) {
	var file struct {
		ID string `json:"id"`
	}
	raw, err := os.ReadFile(data.Instance())
	if err == nil {
		if json.Unmarshal(raw, &file) == nil {
			if id, err := uuid.Parse(file.ID); err == nil {
				return id.String(), nil
			}
		}
		to, err := data.QuarantineFile(data.Instance(), "instance")
		if err != nil {
			return "", err
		}
		slog.Error("the file with the ID of this instance cannot be read, moved to quarantine; it gets a new one", "file", to)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("instance: %w", err)
	}
	file.ID = uuid.NewString()
	if raw, err = json.Marshal(file); err != nil {
		return "", err
	}
	return file.ID, WriteFileAtomic(data.Instance(), raw, 0o644)
}
