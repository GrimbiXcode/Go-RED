// Package instance says which server this is: an ID that stays the same for
// its data directory, and the name and labels its operator gave it.
package instance

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

const (
	maxLabels = 20
	maxText   = 100
	// EnvID and the others are environment variables that every node sees.
	EnvID          = "GR_INSTANCE_ID"
	EnvName        = "GR_INSTANCE_NAME"
	EnvLabelPrefix = "GR_LABEL_"
	envPrefix      = "GR_"
)

// Identity is who the server is.
type Identity struct {
	ID     string            `json:"id"`
	Name   string            `json:"name,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// labelKey is what a label of Prometheus and an environment variable may be
// called.
var labelKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,62}$`)

// reserved are the labels that gored_instance_info has anyway.
var reserved = []string{"id", "name", "instance", "job"}

// Check says what is wrong with a name and labels.
func Check(name string, labels map[string]string) error {
	if err := text("the name", name); err != nil {
		return err
	}
	if len(labels) > maxLabels {
		return fmt.Errorf("instance: at most %d labels", maxLabels)
	}
	seen := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		if !labelKey.MatchString(key) {
			return fmt.Errorf("instance: label %q must start with a letter and have only A-Z a-z 0-9 _", key)
		}
		upper := strings.ToUpper(key)
		if slices.Contains(reserved, strings.ToLower(key)) {
			return fmt.Errorf("instance: a label cannot be called %q", key)
		}
		if other, ok := seen[upper]; ok {
			return fmt.Errorf("instance: labels %q and %q differ only in case", other, key)
		}
		seen[upper] = key
		if err := text("label "+key, labels[key]); err != nil {
			return err
		}
	}
	return nil
}

func text(what, s string) error {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxText || strings.ContainsFunc(s, unicode.IsControl) {
		return fmt.Errorf("instance: %s must be a single line of at most %d characters", what, maxText)
	}
	return nil
}

var current atomic.Pointer[Identity]

// Current is the identity of this server; before Set an empty one. Do not
// change its labels.
func Current() Identity {
	if id := current.Load(); id != nil {
		return *id
	}
	return Identity{}
}

// Set makes id the identity of this server.
func Set(id Identity) { current.Store(&id) }

// Env is an environment variable about this server: GR_INSTANCE_ID,
// GR_INSTANCE_NAME and GR_LABEL_<KEY> with the key in capitals.
func (i Identity) Env(name string) (string, bool) {
	if !strings.HasPrefix(name, envPrefix) {
		return "", false
	}
	switch name {
	case EnvID:
		return i.ID, i.ID != ""
	case EnvName:
		return i.Name, i.Name != ""
	}
	if key, ok := strings.CutPrefix(name, EnvLabelPrefix); ok {
		for k, v := range i.Labels {
			if strings.ToUpper(k) == key {
				return v, true
			}
		}
	}
	return "", false
}
