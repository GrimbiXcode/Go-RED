package state

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// SecretFields returns the secret config properties of a node type
// (registry.NodeRegistry.SecretFields).
type SecretFields func(nodeType string) []string

// CredentialFlowStore is the engine's flow store when credentials are kept
// apart: it implements engine.FlowStore on top of a FlowStore and a
// CredentialStore. Saving moves every secret property out of the flow into
// the credential store, so flow files, their backups and anything copied
// from them hold no secrets; loading puts them back.
//
// Flow files written before credentials were separated may hold secrets in
// the clear. Loading such a file moves them into the credential store and
// rewrites the file without them (and without a backup of the old content),
// so no flow file migration (schemaVersion) is needed. Backups made before
// that are cleaned once by ScrubSecrets; see docs/PROTOCOL.md.
type CredentialFlowStore struct {
	flows   *FlowStore
	creds   *CredentialStore
	secrets SecretFields
	// Learn is told, when flows are loaded, which properties of a node type
	// are in the credential store (registry.NodeRegistry.LearnSecrets). A type
	// that is not available at the moment cannot say so itself, and its
	// secrets would be shown and written into the flow file.
	Learn func(nodeType string, properties ...string)
}

// learnSecrets tells learn what stored says about the types of nodes.
func learnSecrets(nodes map[string]*engine.Node, stored map[string]map[string]any, learn func(string, ...string)) {
	if learn == nil {
		return
	}
	for id, fields := range stored {
		if n := nodes[id]; n != nil {
			learn(n.Type, slices.Collect(maps.Keys(fields))...)
		}
	}
}

// NewCredentialFlowStore combines flows and creds; secrets says which
// properties are secret.
func NewCredentialFlowStore(flows *FlowStore, creds *CredentialStore, secrets SecretFields) *CredentialFlowStore {
	return &CredentialFlowStore{flows: flows, creds: creds, secrets: secrets}
}

// Credentials returns the credential store, for other secrets than those of
// flows and for ParkSecrets.
func (s *CredentialFlowStore) Credentials() *CredentialStore { return s.creds }

// split returns a copy of flow without secrets and the secrets per node.
func (s *CredentialFlowStore) split(flow *engine.Flow, stored map[string]map[string]any) (*engine.Flow, map[string]map[string]any) {
	stripped := flow.Clone()
	return stripped, takeSecrets(stripped.Nodes, stored, s.secrets)
}

// takeSecrets removes the secret properties from nodes (copies) and
// returns them per node. A placeholder (a masked value that reached the
// store) keeps what the credential store already holds (stored); empty
// values are dropped. References to secrets of the server stay in nodes.
func takeSecrets(nodes map[string]*engine.Node, stored map[string]map[string]any, secretFields SecretFields) map[string]map[string]any {
	secrets := map[string]map[string]any{}
	for id, n := range nodes {
		for _, field := range secretFields(n.Type) {
			v, ok := n.Config[field]
			if !ok {
				continue
			}
			if _, ref := registry.SecretRef(v); ref {
				continue // not a secret, only where one is
			}
			delete(n.Config, field)
			if v == registry.SecretPlaceholder {
				v, ok = stored[id][field]
				if !ok {
					continue
				}
			}
			if v == nil || v == "" {
				continue
			}
			if secrets[id] == nil {
				secrets[id] = map[string]any{}
			}
			secrets[id][field] = v
		}
	}
	return secrets
}

// mergeSecrets returns stored with found laid over it.
func mergeSecrets(stored, found map[string]map[string]any) map[string]map[string]any {
	merged := stored
	if merged == nil {
		merged = map[string]map[string]any{}
	}
	for id, fields := range found {
		if merged[id] == nil {
			merged[id] = map[string]any{}
		}
		for k, v := range fields {
			merged[id][k] = v
		}
	}
	return merged
}

// fillSecrets puts stored secrets back into nodes.
func fillSecrets(nodes map[string]*engine.Node, stored map[string]map[string]any) {
	for id, fields := range stored {
		n, ok := nodes[id]
		if !ok {
			continue
		}
		if n.Config == nil {
			n.Config = map[string]any{}
		}
		for k, v := range fields {
			// A file edited by hand may refer to a secret of the server where
			// the store still has the value from before.
			if _, ref := registry.SecretRef(n.Config[k]); !ref {
				n.Config[k] = v
			}
		}
	}
}

// SaveFlow implements engine.FlowStore: secrets first (so a crash between
// the two writes never loses one), then the flow without them.
func (s *CredentialFlowStore) SaveFlow(flow *engine.Flow) error {
	stripped, secrets := s.split(flow, s.creds.Flow(flow.ID))
	if err := s.creds.SetFlow(flow.ID, secrets); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	return s.flows.SaveFlow(stripped)
}

// LoadFlow implements engine.FlowStore.
func (s *CredentialFlowStore) LoadFlow(flowID string) (*engine.Flow, error) {
	flow, err := s.flows.LoadFlow(flowID)
	if err != nil {
		return nil, err
	}
	return s.adopt(flow), nil
}

// LoadAllFlows implements engine.FlowStore.
func (s *CredentialFlowStore) LoadAllFlows() ([]*engine.Flow, error) {
	flows, err := s.flows.LoadAllFlows()
	if err != nil {
		return nil, err
	}
	for i, flow := range flows {
		flows[i] = s.adopt(flow)
	}
	return flows, nil
}

// adopt moves secrets found in a loaded flow file into the credential store
// (rewriting the file without them) and fills the flow's secrets in from
// the store.
func (s *CredentialFlowStore) adopt(flow *engine.Flow) *engine.Flow {
	stored := s.creds.Flow(flow.ID)
	learnSecrets(flow.Nodes, stored, s.Learn)
	stripped, inFile := s.split(flow, stored)
	if len(inFile) > 0 {
		merged := mergeSecrets(stored, inFile)
		if err := s.creds.SetFlow(flow.ID, merged); err != nil {
			slog.Error("failed to move secrets out of a flow file; it keeps them for now", "flow", flow.ID, "err", err)
		} else if err := s.flows.saveFlow(stripped, false); err != nil {
			slog.Error("failed to rewrite a flow file without its secrets", "flow", flow.ID, "err", err)
		} else {
			slog.Info("moved secrets from a flow file into the credential store", "flow", flow.ID)
		}
		stored = merged
	}
	fillSecrets(flow.Nodes, stored)
	return flow
}

// DeleteFlow implements engine.FlowStore; the flow's secrets go too.
func (s *CredentialFlowStore) DeleteFlow(flowID string) error {
	if err := s.flows.DeleteFlow(flowID); err != nil {
		return err
	}
	if err := s.creds.DeleteFlow(flowID); err != nil {
		return fmt.Errorf("delete credentials: %w", err)
	}
	return nil
}

var _ engine.FlowStore = (*CredentialFlowStore)(nil)

// subflowCredsKey is a subflow's key in the credential store. ':' never
// occurs in a flow ID, so subflow and flow keys cannot collide.
func subflowCredsKey(id string) string { return "subflow:" + id }

// CredentialSubflowStore is CredentialFlowStore for subflow definitions:
// it implements engine.SubflowStore on top of a SubflowStore, keeping the
// secrets of the nodes inside a subflow in the credential store under
// "subflow:<id>".
type CredentialSubflowStore struct {
	subflows *SubflowStore
	creds    *CredentialStore
	secrets  SecretFields
	// Learn is as in CredentialFlowStore.
	Learn func(nodeType string, properties ...string)
}

// NewCredentialSubflowStore combines subflows and creds; secrets says which
// properties are secret.
func NewCredentialSubflowStore(subflows *SubflowStore, creds *CredentialStore, secrets SecretFields) *CredentialSubflowStore {
	return &CredentialSubflowStore{subflows: subflows, creds: creds, secrets: secrets}
}

// SaveSubflow implements engine.SubflowStore: secrets first, then the
// definition without them.
func (s *CredentialSubflowStore) SaveSubflow(sf *engine.Subflow) error {
	key := subflowCredsKey(sf.ID)
	stripped := sf.Clone()
	secrets := takeSecrets(stripped.Nodes, s.creds.Flow(key), s.secrets)
	if err := s.creds.SetFlow(key, secrets); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	return s.subflows.SaveSubflow(stripped)
}

// LoadAllSubflows implements engine.SubflowStore; secrets found in a file
// move into the credential store, as for flows.
func (s *CredentialSubflowStore) LoadAllSubflows() ([]*engine.Subflow, error) {
	subflows, err := s.subflows.LoadAllSubflows()
	if err != nil {
		return nil, err
	}
	for _, sf := range subflows {
		key := subflowCredsKey(sf.ID)
		stored := s.creds.Flow(key)
		learnSecrets(sf.Nodes, stored, s.Learn)
		stripped := sf.Clone()
		if inFile := takeSecrets(stripped.Nodes, stored, s.secrets); len(inFile) > 0 {
			merged := mergeSecrets(stored, inFile)
			if err := s.creds.SetFlow(key, merged); err != nil {
				slog.Error("failed to move secrets out of a subflow file; it keeps them for now", "subflow", sf.ID, "err", err)
			} else if err := s.subflows.write(stripped, false); err != nil {
				slog.Error("failed to rewrite a subflow file without its secrets", "subflow", sf.ID, "err", err)
			}
			stored = merged
		}
		fillSecrets(sf.Nodes, stored)
	}
	return subflows, nil
}

// DeleteSubflow implements engine.SubflowStore; the subflow's secrets go too.
func (s *CredentialSubflowStore) DeleteSubflow(id string) error {
	if err := s.subflows.DeleteSubflow(id); err != nil {
		return err
	}
	if err := s.creds.DeleteFlow(subflowCredsKey(id)); err != nil {
		return fmt.Errorf("delete credentials: %w", err)
	}
	return nil
}

var _ engine.SubflowStore = (*CredentialSubflowStore)(nil)
