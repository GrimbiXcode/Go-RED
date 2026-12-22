package state

// Secrets of nodes that disappear because the project goes to another
// version or branch are parked: they are in no version, so nothing else
// could bring them back with the node.

const parkedType = "_type"

func parkedKey(key string) string { return "parked:" + key }

// FlowSecrets and SubflowSecrets are the keys of a flow's and a subflow's
// secrets in the credential store.
func FlowSecrets(id string) string    { return id }
func SubflowSecrets(id string) string { return subflowCredsKey(id) }

// Park keeps the secrets of the nodes in gone (ID -> node type) when their
// flow is saved without them.
func (s *CredentialStore) Park(key string, gone map[string]string) error {
	stored, parked := s.Flow(key), s.Flow(parkedKey(key))
	for id, nodeType := range gone {
		fields := stored[id]
		if len(fields) == 0 {
			continue
		}
		if parked == nil {
			parked = map[string]map[string]any{}
		}
		fields[parkedType] = nodeType
		parked[id] = fields
	}
	return s.SetFlow(parkedKey(key), parked)
}

// Parked returns the parked secrets of the nodes in back (ID -> node type).
func (s *CredentialStore) Parked(key string, back map[string]string) map[string]map[string]any {
	parked := s.Flow(parkedKey(key))
	for id, fields := range parked {
		if nodeType, ok := back[id]; !ok || fields[parkedType] != nodeType {
			delete(parked, id)
			continue
		}
		delete(fields, parkedType)
	}
	return parked
}

// Unpark forgets the parked secrets of nodes that have them again.
func (s *CredentialStore) Unpark(key string, nodes map[string]map[string]any) error {
	parked := s.Flow(parkedKey(key))
	for id := range nodes {
		delete(parked, id)
	}
	return s.SetFlow(parkedKey(key), parked)
}
