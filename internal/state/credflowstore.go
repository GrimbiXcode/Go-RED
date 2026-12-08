package state

import (
	"fmt"
	"log/slog"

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
// that keep their secrets; see docs/PROTOCOL.md.
type CredentialFlowStore struct {
	flows   *FlowStore
	creds   *CredentialStore
	secrets SecretFields
}

// NewCredentialFlowStore combines flows and creds; secrets says which
// properties are secret.
func NewCredentialFlowStore(flows *FlowStore, creds *CredentialStore, secrets SecretFields) *CredentialFlowStore {
	return &CredentialFlowStore{flows: flows, creds: creds, secrets: secrets}
}

// split returns a copy of flow without secrets and the secrets per node.
// A placeholder (a masked value that reached the store) keeps what the
// credential store already holds; empty values are dropped.
func (s *CredentialFlowStore) split(flow *engine.Flow, stored map[string]map[string]any) (*engine.Flow, map[string]map[string]any) {
	stripped := flow.Clone()
	secrets := map[string]map[string]any{}
	for id, n := range stripped.Nodes {
		for _, field := range s.secrets(n.Type) {
			v, ok := n.Config[field]
			if !ok {
				continue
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
	return stripped, secrets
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
	stripped, inFile := s.split(flow, stored)
	if len(inFile) > 0 {
		merged := stored
		if merged == nil {
			merged = map[string]map[string]any{}
		}
		for id, fields := range inFile {
			if merged[id] == nil {
				merged[id] = map[string]any{}
			}
			for k, v := range fields {
				merged[id][k] = v
			}
		}
		if err := s.creds.SetFlow(flow.ID, merged); err != nil {
			slog.Error("failed to move secrets out of a flow file; it keeps them for now", "flow", flow.ID, "err", err)
		} else if err := s.flows.saveFlow(stripped, false); err != nil {
			slog.Error("failed to rewrite a flow file without its secrets", "flow", flow.ID, "err", err)
		} else {
			slog.Info("moved secrets from a flow file into the credential store", "flow", flow.ID)
		}
		stored = merged
	}
	for id, fields := range stored {
		n, ok := flow.Nodes[id]
		if !ok {
			continue
		}
		if n.Config == nil {
			n.Config = map[string]any{}
		}
		for k, v := range fields {
			n.Config[k] = v
		}
	}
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
