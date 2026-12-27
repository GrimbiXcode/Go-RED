package state

import (
	"encoding/json"
	"fmt"
	"math"
)

// schemaVersionKey is the top-level key SaveFlow adds to every flow file. It
// sits next to the flow's own fields, so the file stays a flat JSON object
// that decodes straight into engine.Flow (which ignores the extra key).
const schemaVersionKey = "schemaVersion"

// currentSchemaVersion is the schema version SaveFlow stamps into every flow
// file. Bump it whenever the on-disk shape changes and add the matching
// entry to migrations. It is a variable rather than a constant only so tests
// can raise it to exercise the migration chain.
//
// History:
//
//	1  the format up to Phase 5 (files without the key count as 1)
//	2  config.maxConcurrency 0 means "engine default"; the former default
//	   of 100 was never enforced and now becomes 0 (see migrateV1)
//	3  the never-read fields version, config.timeout and config.retryPolicy
//	   are gone (see migrateV2)
//	4  Function nodes have numbered output ports ("0", "1", ...) and default
//	   to Node-RED semantics (see migrateV3)
//	5  flows may hold groups and subflow instances, and subflow files exist
//	   (subflows/<id>.json, same versioning); the step is empty, the bump
//	   keeps older builds from loading and rewriting such files without them
//	6  a tls-config node with certType "pem" keeps its private key in the
//	   secret property keyPem instead of key (see migrateV5)
//	7  nodes may set processing and flows config.overflow; the step is empty,
//	   the bump keeps older builds from dropping these settings
//	8  websocket out chooses who gets a message; before, everybody did (see
//	   migrateV7)
//	9  flows may set config.keepFailed; the step is empty, for the same reason
//	   as 7
//	10 tcp in chooses how to split what it receives; splitLines became
//	   split "line" (see migrateV9)
//	11 flows may set config.runOnReserve; the step is empty, for the same
//	   reason as 7
var currentSchemaVersion = 11

// migrations maps a schema version v to the function that upgrades a raw
// flow object (the decoded JSON, mutated in place) from v to v+1. Loading a
// file runs the chain from the file's version up to currentSchemaVersion, so
// a v1 file read by a v3 binary passes through migrations[1] then
// migrations[2].
var migrations = map[int]func(map[string]any) error{
	1:  migrateV1,
	2:  migrateV2,
	3:  migrateV3,
	4:  migrateV4,
	5:  migrateV5,
	6:  migrateV6,
	7:  migrateV7,
	8:  migrateV8,
	9:  migrateV9,
	10: migrateV10,
}

// migrateV1 upgrades a version 1 flow to version 2. Version 1 files carry
// config.maxConcurrency = 100, the placeholder engine.NewFlow used to write
// while nothing enforced it. Since version 2 the engine honors the value
// (docs/PROTOCOL.md), and 0 selects the engine-wide default, so the
// placeholder becomes 0; a value a user set through the API stays.
func migrateV1(raw map[string]any) error {
	config, ok := raw["config"].(map[string]any)
	if !ok {
		return nil
	}
	if value, ok := config["maxConcurrency"]; ok && numberEquals(value, 100) {
		config["maxConcurrency"] = 0
	}
	return nil
}

// migrateV2 upgrades a version 2 flow to version 3 by dropping the fields
// nothing ever read: the top-level "version" placeholder ("1.0") and the
// per-flow "timeout" and "retryPolicy" in config. The engine has no retry
// logic and bounds executions with its own per-node timeout.
func migrateV2(raw map[string]any) error {
	delete(raw, "version")
	if config, ok := raw["config"].(map[string]any); ok {
		delete(config, "timeout")
		delete(config, "retryPolicy")
	}
	return nil
}

// migrateV3 upgrades a version 3 flow to version 4 for the rebuilt Function
// node. Its outputs now follow config.outputs with port IDs "0", "1", ...,
// so wires from its former single port "output" move to "0". A missing
// useMsg used to mean the legacy mode (input instead of msg) and now means
// Node-RED semantics, so it is written out as false to keep such nodes
// behaving as before.
func migrateV3(raw map[string]any) error {
	nodes, _ := raw["nodes"].(map[string]any)
	functions := map[string]bool{}
	for id, value := range nodes {
		node, ok := value.(map[string]any)
		if !ok || node["type"] != "function" {
			continue
		}
		functions[id] = true
		config, ok := node["config"].(map[string]any)
		if !ok {
			config = map[string]any{}
			node["config"] = config
		}
		if _, ok := config["useMsg"]; !ok {
			config["useMsg"] = false
		}
	}
	connections, _ := raw["connections"].([]any)
	for _, value := range connections {
		conn, ok := value.(map[string]any)
		if !ok {
			continue
		}
		source, _ := conn["sourceNode"].(string)
		if port, _ := conn["sourcePort"].(string); functions[source] && (port == "output" || port == "") {
			conn["sourcePort"] = "0"
		}
	}
	return nil
}

// migrateV4 upgrades a version 4 flow to version 5. Version 5 only adds
// what version 4 files cannot contain (groups, subflow instances, subflow
// files), so there is nothing to convert.
func migrateV4(map[string]any) error { return nil }

// migrateV6 upgrades a version 6 file to version 7: files without the new
// settings are valid as they are and mean the defaults.
func migrateV6(map[string]any) error { return nil }

// migrateV8 upgrades a version 8 file to version 9, which only adds a setting.
func migrateV8(map[string]any) error { return nil }

// migrateV10 upgrades a version 10 file to version 11, which only adds a
// setting.
func migrateV10(map[string]any) error { return nil }

// migrateV9 upgrades a version 9 flow or subflow to version 10: the tcp in
// setting splitLines is one of several values of split now.
func migrateV9(raw map[string]any) error {
	nodes, _ := raw["nodes"].(map[string]any)
	for _, value := range nodes {
		node, ok := value.(map[string]any)
		if !ok || node["type"] != "tcp in" {
			continue
		}
		config, _ := node["config"].(map[string]any)
		if config["splitLines"] == true && config["split"] == nil {
			config["split"] = "line"
		}
		delete(config, "splitLines")
	}
	return nil
}

// migrateV7 upgrades a version 7 flow or subflow to version 8. websocket out
// used to send to every client and now answers the sender by default, so the
// nodes there are keep sending to all.
func migrateV7(raw map[string]any) error {
	nodes, _ := raw["nodes"].(map[string]any)
	for _, value := range nodes {
		node, ok := value.(map[string]any)
		if !ok || node["type"] != "websocket out" {
			continue
		}
		config, ok := node["config"].(map[string]any)
		if !ok {
			config = map[string]any{}
			node["config"] = config
		}
		if _, ok := config["to"]; !ok {
			config["to"] = "all"
		}
	}
	return nil
}

// migrateV5 upgrades a version 5 flow or subflow to version 6. A tls-config
// node with certType "pem" held its private key as PEM text in the plain
// property key; it moves to keyPem, a secret property, so the credential
// store takes it over (CredentialFlowStore moves it out of the file on load,
// ScrubSecrets out of backups). In the other modes key stays a path or an
// env var name.
func migrateV5(raw map[string]any) error {
	nodes, _ := raw["nodes"].(map[string]any)
	for _, value := range nodes {
		node, ok := value.(map[string]any)
		if !ok || node["type"] != "tls-config" {
			continue
		}
		config, _ := node["config"].(map[string]any)
		if config == nil || config["certType"] != "pem" {
			continue
		}
		if key, ok := config["key"]; ok {
			if _, has := config["keyPem"]; !has && key != "" {
				config["keyPem"] = key
			}
			delete(config, "key")
		}
	}
	return nil
}

// CurrentSchemaVersion is the schema version this build writes into flow
// files and Go-RED exports.
func CurrentSchemaVersion() int { return currentSchemaVersion }

// Migrate upgrades a decoded flow object in place to the current schema
// version, the same chain LoadFlow runs. It also serves Go-RED exports
// (GET /api/flows/{id}/export), which share the flow file's keys for
// everything a migration touches (nodes with type and config, connections,
// config); migrations must keep it that way. A missing schemaVersion counts
// as 1. A newer version yields ErrSchemaVersionTooNew.
func Migrate(raw map[string]any) error {
	_, err := migrate(raw)
	return err
}

// numberEquals reports whether a decoded JSON number equals n.
func numberEquals(value any, n float64) bool {
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		return err == nil && f == n
	case float64:
		return v == n
	case int:
		return float64(v) == n
	case int64:
		return float64(v) == n
	}
	return false
}

// schemaVersionOf returns the schema version recorded in raw. Files written
// before the key existed carry no version and count as version 1, as does an
// explicit 0.
func schemaVersionOf(raw map[string]any) (int, error) {
	value, ok := raw[schemaVersionKey]
	if !ok || value == nil {
		return 1, nil
	}

	var version int64
	switch v := value.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("invalid %s %q: %w", schemaVersionKey, v.String(), err)
		}
		version = n
	case float64:
		if v != math.Trunc(v) {
			return 0, fmt.Errorf("invalid %s %v: not an integer", schemaVersionKey, v)
		}
		version = int64(v)
	case int:
		version = int64(v)
	default:
		return 0, fmt.Errorf("invalid %s: expected a number, got %T", schemaVersionKey, value)
	}

	if version < 0 || version > math.MaxInt32 {
		return 0, fmt.Errorf("invalid %s %d: out of range", schemaVersionKey, version)
	}
	if version == 0 {
		return 1, nil
	}
	return int(version), nil
}

// migrate upgrades raw in place from the version it records to
// currentSchemaVersion and returns the version it found. A file newer than
// this binary understands yields ErrSchemaVersionTooNew and is left alone;
// the caller must not treat it as corrupt.
func migrate(raw map[string]any) (int, error) {
	found, err := schemaVersionOf(raw)
	if err != nil {
		return 0, err
	}
	if found > currentSchemaVersion {
		return found, fmt.Errorf("%w: file has version %d, this build supports up to %d",
			ErrSchemaVersionTooNew, found, currentSchemaVersion)
	}

	for v := found; v < currentSchemaVersion; v++ {
		step, ok := migrations[v]
		if !ok {
			return found, fmt.Errorf("no migration from schema version %d to %d", v, v+1)
		}
		if err := step(raw); err != nil {
			return found, fmt.Errorf("migration from schema version %d to %d failed: %w", v, v+1, err)
		}
	}
	raw[schemaVersionKey] = currentSchemaVersion
	return found, nil
}
