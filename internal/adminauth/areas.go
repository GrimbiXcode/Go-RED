package adminauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const areasSchema = 1

var areaName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidArea reports whether s can name an area.
func ValidArea(s string) bool { return areaName.MatchString(s) }

// Areas says which area a flow is in, so that rights can be for some flows
// only. It belongs to the access of this server and not to the flow: a flow
// keeps its area when a version or a branch replaces it, and whoever may
// change a flow cannot move it to where they may do more.
type Areas struct {
	mu     sync.RWMutex
	path   string
	byFlow map[string]string
}

type storedAreas struct {
	SchemaVersion int               `json:"schemaVersion"`
	Flows         map[string]string `json:"flows"`
}

// OpenAreas loads the areas at path; empty keeps them in memory. A file that
// cannot be used is an error, because rights depend on it.
func OpenAreas(path string) (*Areas, error) {
	a := &Areas{path: path, byFlow: map[string]string{}}
	if path == "" {
		return a, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read areas: %w", err)
	}
	var stored storedAreas
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("areas file %s: %w", path, err)
	}
	if stored.SchemaVersion != areasSchema {
		return nil, fmt.Errorf("areas file %s: not in a format this version knows", path)
	}
	for flow, area := range stored.Flows {
		if !ValidArea(area) {
			return nil, fmt.Errorf("areas file %s: flow %s: %q cannot be an area", path, flow, area)
		}
		a.byFlow[flow] = area
	}
	return a, nil
}

// Of returns the area of a flow, empty if it is in none.
func (a *Areas) Of(flowID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.byFlow[flowID]
}

// All returns the areas by flow.
func (a *Areas) All() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return maps.Clone(a.byFlow)
}

// Set puts a flow into an area, or with "" into none.
func (a *Areas) Set(flowID, area string) error {
	if area != "" && !ValidArea(area) {
		return fmt.Errorf("%q cannot be an area", area)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byFlow[flowID] == area {
		return nil
	}
	next := maps.Clone(a.byFlow)
	if next[flowID] = area; area == "" {
		delete(next, flowID)
	}
	if a.path != "" {
		data, err := json.MarshalIndent(storedAreas{SchemaVersion: areasSchema, Flows: next}, "", "  ")
		if err != nil {
			return err
		}
		if err := state.WriteFileAtomic(a.path, data, 0o600); err != nil {
			return err
		}
	}
	a.byFlow = next
	return nil
}
