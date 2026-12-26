package state

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// A deployed state (internal/deploys) is stored like flow files: the same
// shape, without secrets, with the schema version it was written under, so
// that it goes through the same migrations.

type deployFile struct {
	Flow     json.RawMessage   `json:"flow"`
	Subflows []json.RawMessage `json:"subflows,omitempty"`
	Shared   json.RawMessage   `json:"shared,omitempty"`
}

// DeploySecrets are the secrets of a deployed state by node. A key names the
// subflow, if any, and the node: "<subflow>/<node>".
type DeploySecrets map[string]map[string]any

func deployCredsKey(flowID string) string { return "deployed:" + flowID }

// sharedPart stands for the shared config nodes in the keys of DeploySecrets.
// No subflow can have this ID.
const sharedPart = engine.SharedFlowID

// eachPart calls fn with the nodes of the flow, of every subflow and with the
// shared ones, and the prefix of their keys in DeploySecrets.
func eachPart(state engine.DeployState, fn func(prefix string, nodes map[string]*engine.Node)) {
	fn("/", state.Flow.Nodes)
	for _, sf := range state.Subflows {
		fn(sf.ID+"/", sf.Nodes)
	}
	shared := map[string]*engine.Node{}
	for _, n := range state.Shared {
		shared[n.ID] = n
	}
	fn(sharedPart+"/", shared)
}

// EncodeDeploy takes the secrets out of state, which must be a copy, and
// returns the rest as JSON and the secrets. What changes without an edit, the
// times and the place of the tab, is not part of it.
func EncodeDeploy(state engine.DeployState, secretFields SecretFields) ([]byte, DeploySecrets, error) {
	secrets := DeploySecrets{}
	eachPart(state, func(prefix string, nodes map[string]*engine.Node) {
		for id, fields := range takeSecrets(nodes, nil, secretFields) {
			fields[parkedType] = nodes[id].Type
			secrets[prefix+id] = fields
		}
	})
	file := deployFile{}
	flow := *state.Flow
	flow.Status, flow.Order = "", 0
	flow.CreatedAt, flow.UpdatedAt, flow.DeployedAt = time.Time{}, time.Time{}, time.Time{}
	var err error
	if file.Flow, err = json.Marshal(&flow); err != nil {
		return nil, nil, err
	}
	for _, sf := range state.Subflows {
		c := *sf
		c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}
		data, err := json.Marshal(&c)
		if err != nil {
			return nil, nil, err
		}
		file.Subflows = append(file.Subflows, data)
	}
	if len(state.Shared) > 0 {
		shared := engine.Flow{ID: engine.SharedFlowID, Nodes: map[string]*engine.Node{}}
		for _, n := range state.Shared {
			shared.Nodes[n.ID] = n
		}
		if file.Shared, err = json.Marshal(&shared); err != nil {
			return nil, nil, err
		}
	}
	data, err := json.Marshal(file)
	return data, secrets, err
}

// DecodeDeploy reads what EncodeDeploy wrote under a schema version.
func DecodeDeploy(data []byte, version int) (engine.DeployState, error) {
	var file deployFile
	state := engine.DeployState{}
	if err := json.Unmarshal(data, &file); err != nil {
		return state, fmt.Errorf("%w: %w", ErrCorruptFlowFile, err)
	}
	var err error
	if state.Flow, err = decodeAt[engine.Flow](file.Flow, version); err != nil {
		return state, err
	}
	fillFlow(state.Flow, "")
	for _, raw := range file.Subflows {
		sf, err := decodeAt[engine.Subflow](raw, version)
		if err != nil {
			return state, err
		}
		fillSubflow(sf, "")
		state.Subflows = append(state.Subflows, sf)
	}
	if file.Shared != nil {
		shared, err := decodeAt[engine.Flow](file.Shared, version)
		if err != nil {
			return state, err
		}
		for _, n := range shared.Nodes {
			state.Shared = append(state.Shared, n)
		}
		slices.SortFunc(state.Shared, func(a, b *engine.Node) int {
			if a.ID < b.ID {
				return -1
			}
			return 1
		})
	}
	return state, nil
}

func decodeAt[T any](data []byte, version int) (*T, error) {
	raw, err := decodeRawObject(data)
	if err != nil {
		return nil, err
	}
	raw[schemaVersionKey] = version
	if _, err := migrate(raw); err != nil {
		return nil, err
	}
	migrated, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	doc := new(T)
	return doc, json.Unmarshal(migrated, doc)
}

// DeployedSecrets returns the last known secrets of the nodes in the kept
// states of a flow.
func (s *CredentialStore) DeployedSecrets(flowID string) DeploySecrets {
	return s.Flow(deployCredsKey(flowID))
}

// SetDeployedSecrets replaces them; nil removes them.
func (s *CredentialStore) SetDeployedSecrets(flowID string, secrets DeploySecrets) error {
	return s.SetFlow(deployCredsKey(flowID), secrets)
}

// Fill puts the secrets back into the nodes of state that are of the same type
// as then. learn, if set, is told which properties of a type are secret.
func (d DeploySecrets) Fill(state engine.DeployState, learn func(nodeType string, properties ...string)) {
	eachPart(state, func(prefix string, nodes map[string]*engine.Node) {
		found := map[string]map[string]any{}
		for id, n := range nodes {
			fields := d[prefix+id]
			if fields == nil || fields[parkedType] != n.Type {
				continue
			}
			rest := map[string]any{}
			for field, v := range fields {
				if field != parkedType {
					rest[field] = v
				}
			}
			found[id] = rest
		}
		learnSecrets(nodes, found, learn)
		fillSecrets(nodes, found)
	})
}

// SecretNames are the secret properties that nodes have, by the keys of
// DeploySecrets.
type SecretNames map[string][]string

// Names says which properties d has, without their values.
func (d DeploySecrets) Names() SecretNames {
	names := SecretNames{}
	for key, fields := range d {
		for field := range fields {
			if field != parkedType {
				names[key] = append(names[key], field)
			}
		}
		slices.Sort(names[key])
	}
	return names
}

// Only returns the part of d that names lists.
func (d DeploySecrets) Only(names SecretNames) DeploySecrets {
	out := DeploySecrets{}
	for key, fields := range names {
		for _, field := range fields {
			v, ok := d[key][field]
			if !ok {
				continue
			}
			if out[key] == nil {
				out[key] = map[string]any{parkedType: d[key][parkedType]}
			}
			out[key][field] = v
		}
	}
	return out
}

// Add lays the secrets of other over d. Those of a node that is of another
// type now replace the old ones.
func (d DeploySecrets) Add(other DeploySecrets) {
	for key, fields := range other {
		if d[key][parkedType] != fields[parkedType] {
			d[key] = map[string]any{}
		}
		for field, v := range fields {
			d[key][field] = v
		}
	}
}
