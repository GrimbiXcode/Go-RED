// Package registry manages all available node types and their factories.
package registry

import (
	"cmp"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Port defines an input or output port for a node.
type Port struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// Property defines a configuration property for a node.
type Property struct {
	Type        string      `json:"type"` // string, number, boolean, object, array
	Description string      `json:"description"`
	Default     interface{} `json:"default"`
	Enum        []string    `json:"enum"` // Possible values for dropdowns
	Min         *float64    `json:"min"`
	Max         *float64    `json:"max"`
	Pattern     string      `json:"pattern"` // Regex pattern for strings

	// Editor hints ("schema v2", see docs/PROTOCOL.md). None of them
	// changes what a value looks like on the wire; a property without a
	// Widget is rendered by Type: Enum → select, boolean → checkbox,
	// number → number, object/array → JSON, string → text.

	// Label is the field caption; Description is the help text under it.
	Label       string `json:"label,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	// Group puts the field under a section heading; Order sorts fields.
	Group string `json:"group,omitempty"`
	Order int    `json:"order,omitempty"`
	// Widget picks the editor control (one of the Widget* constants).
	Widget string `json:"widget,omitempty"`
	// Language is the syntax of a WidgetCode field (javascript, json, mustache, text).
	Language string `json:"language,omitempty"`
	// Unit is the unit a WidgetDuration value is stored in (ms or s).
	Unit string `json:"unit,omitempty"`
	// Options are labelled choices for WidgetSelect; Enum is the unlabelled form.
	Options []Option `json:"options,omitempty"`
	// TypedInput configures WidgetTypedInput.
	TypedInput *TypedInputOptions `json:"typedInput,omitempty"`
	// Items is the schema of one element of a WidgetList array.
	Items *Schema `json:"items,omitempty"`
	// NodeTypes restricts WidgetNodeSelect to these node types (empty: any node).
	NodeTypes []string `json:"nodeTypes,omitempty"`
	// Multiple lets WidgetNodeSelect pick several nodes; the value is then an array.
	Multiple bool `json:"multiple,omitempty"`
	// CrossFlow lets WidgetNodeSelect also offer top-level Link In nodes of
	// other flows, stored as "flowID:nodeID" (links across flows).
	CrossFlow bool `json:"crossFlow,omitempty"`
	// VisibleWhen hides the field unless another property has one of the given values.
	VisibleWhen *Condition `json:"visibleWhen,omitempty"`
	// Multiline makes a WidgetCredential field span several lines (a PEM key).
	Multiline bool `json:"multiline,omitempty"`
	// Explore offers a dialog with what the other side has.
	Explore *ExploreHint `json:"explore,omitempty"`
}

// Schema defines the configuration schema for a node.
type Schema struct {
	Properties map[string]Property `json:"properties"`
	Required   []string            `json:"required"`
}

// NodeMetadata contains metadata about a node type.
// This is used by the UI to display node information.
type NodeMetadata struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Category     string   `json:"category"`     // input, output, function, flow-control, storage
	Inputs       []Port   `json:"inputs"`       // Input ports
	Outputs      []Port   `json:"outputs"`      // Output ports
	ConfigSchema Schema   `json:"configSchema"` // Configuration schema
	Icon         string   `json:"icon"`         // Lucide icon name ("timer"); inline <svg> markup is still accepted
	Tags         []string `json:"tags"`         // Search tags

	// OutputsFrom makes the number of output ports depend on the length
	// of an array-typed config property (a Switch node has one output per
	// rule). Outputs then only names the ports shown while that array is
	// empty. Port IDs are the element indexes ("0", "1", ...).
	OutputsFrom *OutputsFrom `json:"outputsFrom,omitempty"`
	// Color overrides the category color on the canvas (CSS color).
	Color string `json:"color,omitempty"`
	// Help is the node's documentation in Markdown, shown in the editor.
	Help string `json:"help,omitempty"`
	// DefaultName is the canvas label of a node that has no name; Name is
	// used when it is empty.
	DefaultName string `json:"defaultName,omitempty"`
	// Buffer is set if nodes of the type can have a buffer, a queue on disk in
	// front of them. It returns the configuration of the queue node for a node
	// with this configuration, nil for a node without a buffer. Such a node
	// fails for as long as the other side cannot take a message, and marks
	// errors that are the message's fault with Permanent. See nodes/base.
	Buffer func(config map[string]any) map[string]any `json:"-"`
	// Blocked says that this server does not run the type (Block). Nodes of
	// it stay in their flows and do nothing.
	Blocked bool `json:"blocked,omitempty"`
}

// NodeType is a registered node type: its metadata and factory.
type NodeType struct {
	Type     string
	Metadata NodeMetadata
	Factory  NodeFactory
}

// NodeRegistry is the catalogue of node types. All methods are safe for
// concurrent use.
type NodeRegistry struct {
	mu    sync.RWMutex
	types map[string]*NodeType
	// absent are the types this build leaves out.
	absent map[string]AbsentType
	// secrets are the secret properties of types that are not registered, as
	// far as they are known (LearnSecrets).
	secrets map[string][]string
}

// AbsentType is a node type that is not in this build.
type AbsentType struct {
	Pack    string   // the pack it belongs to (internal/packs)
	Secrets []string // its secret properties
}

var globalRegistry *NodeRegistry
var once sync.Once

// GetGlobalRegistry returns the process-wide registry every built-in node
// registers into from init().
func GetGlobalRegistry() *NodeRegistry {
	once.Do(func() {
		globalRegistry = NewNodeRegistry()
	})
	return globalRegistry
}

// NewNodeRegistry returns an empty registry (tests use their own).
func NewNodeRegistry() *NodeRegistry {
	return &NodeRegistry{types: make(map[string]*NodeType)}
}

// RegisterFactory registers a node type. It fails for an empty type, a nil
// factory and a type that is already registered.
func (r *NodeRegistry) RegisterFactory(nodeType string, factory NodeFactory, metadata NodeMetadata) error {
	if nodeType == "" {
		return errors.New("node type cannot be empty")
	}
	if factory == nil {
		return errors.New("node type " + nodeType + " has no factory")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.types[nodeType]; exists {
		return errors.New("node type already registered: " + nodeType)
	}
	r.types[nodeType] = &NodeType{Type: nodeType, Metadata: metadata, Factory: factory}
	slog.Debug("node type registered", "type", nodeType)
	return nil
}

// Lookup returns the registered type.
func (r *NodeRegistry) Lookup(nodeType string) (*NodeType, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.types[nodeType]
	return t, ok
}

// SetAbsent names the node types this build leaves out.
func (r *NodeRegistry) SetAbsent(types map[string]AbsentType) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.absent = types
}

// AbsentPack returns the pack that would bring nodeType, or "" if the type is
// registered or unknown.
func (r *NodeRegistry) AbsentPack(nodeType string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.types[nodeType]; ok {
		return ""
	}
	return r.absent[nodeType].Pack
}

// LearnSecrets notes which properties of nodeType hold secrets. It counts for
// as long as the type is not registered, such as one of an extension that did
// not start: its nodes stay in their flows, and their secrets must be hidden
// all the same.
func (r *NodeRegistry) LearnSecrets(nodeType string, properties ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.secrets == nil {
		r.secrets = map[string][]string{}
	}
	known := append(slices.Clone(r.secrets[nodeType]), properties...)
	slices.Sort(known)
	r.secrets[nodeType] = slices.Compact(known)
}

// SecretFields returns the secret config properties of a node type. For one
// that is not registered they are those of SetAbsent and LearnSecrets.
func (r *NodeRegistry) SecretFields(nodeType string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if t, ok := r.types[nodeType]; ok {
		return t.Metadata.SecretFields()
	}
	fields := slices.Concat(r.absent[nodeType].Secrets, r.secrets[nodeType])
	slices.Sort(fields)
	return slices.Compact(fields)
}

// Block marks node types that must not run on this server. An entry is a
// type, or the start of some followed by *. An entry that matches no type is
// an error, so that a mistyped one does not go unnoticed; one of a type that
// this build leaves out is fine.
func (r *NodeRegistry) Block(entries ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range entries {
		prefix, any := strings.CutSuffix(entry, "*")
		found := false
		for name, t := range r.types {
			if name == entry || any && strings.HasPrefix(name, prefix) {
				// A copy: readers may hold the old one.
				blocked := *t
				blocked.Metadata.Blocked = true
				r.types[name] = &blocked
				found = true
			}
		}
		for name := range r.absent {
			found = found || name == entry || any && strings.HasPrefix(name, prefix)
		}
		if !found {
			return errors.New("no node type is called " + strconv.Quote(entry))
		}
	}
	return nil
}

// GetMetadata returns the metadata of a registered type.
func (r *NodeRegistry) GetMetadata(nodeType string) (NodeMetadata, error) {
	t, ok := r.Lookup(nodeType)
	if !ok {
		return NodeMetadata{}, errors.New("node type not found: " + nodeType)
	}
	return t.Metadata, nil
}

// GetAllNodes returns the metadata of every registered type (GET /api/nodes),
// sorted by name so that the palette keeps its order.
func (r *NodeRegistry) GetAllNodes() []NodeMetadata {
	r.mu.RLock()
	defer r.mu.RUnlock()
	nodes := make([]NodeMetadata, 0, len(r.types))
	for _, t := range r.types {
		nodes = append(nodes, t.Metadata)
	}
	slices.SortFunc(nodes, func(a, b NodeMetadata) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Type, b.Type))
	})
	return nodes
}

// InitializeNode creates an instance of nodeType and configures it.
func (r *NodeRegistry) InitializeNode(nodeType string, config map[string]any) (Node, error) {
	t, ok := r.Lookup(nodeType)
	if !ok {
		return nil, errors.New("node type not found: " + nodeType)
	}
	if t.Metadata.Blocked {
		return nil, errors.New("node type is blocked on this server: " + nodeType)
	}
	node := t.Factory()
	if err := node.SetConfig(config); err != nil {
		return nil, err
	}
	return node, nil
}

// IsRegistered reports whether nodeType is registered.
func (r *NodeRegistry) IsRegistered(nodeType string) bool {
	_, ok := r.Lookup(nodeType)
	return ok
}
