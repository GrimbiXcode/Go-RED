package base

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Fingerprint is a short text that is the same for equal values, whatever
// their size: 1 and "1" differ, the order of the properties does not matter.
func Fingerprint(values ...any) (string, error) {
	data, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("a value that cannot be compared: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16]), nil
}

// SentAgain reports whether a queue or retry node before sent msg not for the
// first time.
func SentAgain(msg registry.Msg) bool {
	for key, count := range map[string]string{"queue": "attempts", "retry": "attempt"} {
		if info, ok := msg[key].(map[string]any); ok {
			if n, _ := ToFloat(info[count]); n > 1 {
				return true
			}
		}
	}
	return false
}
