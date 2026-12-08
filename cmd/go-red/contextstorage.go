package main

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// Context store modules, as Node-RED names them.
const (
	contextModuleMemory = "memory"
	contextModuleFile   = "localfilesystem"
)

// contextStoreName is the alphabet of a store name (it becomes a directory
// under the data directory).
var contextStoreName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ContextStoreConfig is one entry of contextStorage, Node-RED's setting of
// the same name:
//
//	contextStorage:
//	  default: { module: memory }
//	  file:    { module: localfilesystem, flushInterval: 10s }
//
// The entry "default" may instead name another store ("default: file"),
// which makes that store the default.
type ContextStoreConfig struct {
	// Module is memory or localfilesystem.
	Module string `yaml:"module"`
	// FlushInterval is how often a localfilesystem store writes changes;
	// 0 means contextFlushInterval.
	FlushInterval time.Duration `yaml:"flushInterval"`
	// Alias names another store (only for "default").
	Alias string `yaml:"-"`
}

// UnmarshalYAML accepts an object or, for an alias, a plain string.
func (c *ContextStoreConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		c.Alias = node.Value
		return nil
	}
	type plain ContextStoreConfig
	return node.Decode((*plain)(c))
}

// parseContextStorage reads the flag/env form "default=memory,file=
// localfilesystem"; a value that is not a module name is an alias
// ("default=file").
func parseContextStorage(s string) (map[string]ContextStoreConfig, error) {
	out := map[string]ContextStoreConfig{}
	for _, item := range splitList(s) {
		name, value, ok := strings.Cut(item, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("context storage %q must be name=module", item)
		}
		if value == contextModuleMemory || value == contextModuleFile {
			out[name] = ContextStoreConfig{Module: value}
		} else {
			out[name] = ContextStoreConfig{Alias: value}
		}
	}
	return out, nil
}

// formatContextStorage is the inverse of parseContextStorage (flag default).
func formatContextStorage(stores map[string]ContextStoreConfig) string {
	names := make([]string, 0, len(stores))
	for n := range stores {
		names = append(names, n)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, n := range names {
		v := stores[n].Module
		if stores[n].Alias != "" {
			v = stores[n].Alias
		}
		parts = append(parts, n+"="+v)
	}
	return strings.Join(parts, ",")
}

// validateContextStorage checks names, modules and aliases.
func validateContextStorage(stores map[string]ContextStoreConfig) error {
	if len(stores) == 0 {
		return nil
	}
	for name, c := range stores {
		if !contextStoreName.MatchString(name) {
			return fmt.Errorf("context store name %q may only contain letters, digits, - and _", name)
		}
		if c.Alias != "" {
			if name != "default" {
				return fmt.Errorf("context store %q: only default may name another store", name)
			}
			target, ok := stores[c.Alias]
			if !ok || target.Alias != "" {
				return fmt.Errorf("context store default names %q, which is not a configured store", c.Alias)
			}
			continue
		}
		if c.Module != contextModuleMemory && c.Module != contextModuleFile {
			return fmt.Errorf("context store %q: module must be memory or localfilesystem, got %q", name, c.Module)
		}
		if c.FlushInterval < 0 {
			return fmt.Errorf("context store %q: flushInterval must not be negative", name)
		}
	}
	if _, ok := stores["default"]; !ok && len(stores) > 1 {
		return errors.New("context storage with several stores needs one named default")
	}
	return nil
}

// openContextStores builds the engine's context stores from the config: the
// storages by name (an alias maps to the same storage) and the default
// name. No configuration means a single memory store.
func openContextStores(cfg Config) (map[string]registry.ContextStorage, string, error) {
	if len(cfg.ContextStorage) == 0 {
		return nil, "", nil
	}
	data, err := state.OpenDataDir(cfg.DataDir)
	if err != nil {
		return nil, "", err
	}
	out := make(map[string]registry.ContextStorage, len(cfg.ContextStorage))
	closeAll := func() {
		for _, s := range out {
			_ = s.Close()
		}
	}
	defaultName := ""
	for name, c := range cfg.ContextStorage {
		switch c.Module {
		case "":
			continue // alias, below
		case contextModuleMemory:
			out[name] = registry.NewMemoryStorage()
		case contextModuleFile:
			interval := c.FlushInterval
			if interval == 0 {
				interval = cfg.ContextFlushInterval
			}
			s, err := state.NewFileContextStorage(data, name, interval)
			if err != nil {
				closeAll()
				return nil, "", err
			}
			out[name] = s
		}
		if defaultName == "" {
			defaultName = name // the only store, if there is one
		}
	}
	if def, ok := cfg.ContextStorage["default"]; ok {
		defaultName = "default"
		if def.Alias != "" {
			out["default"] = out[def.Alias]
		}
	}
	return out, defaultName, nil
}
