package dto

import (
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Parameter is a named value of this server that flows refer to as ${NAME}.
// Kind is "text", "number", "boolean" or "secret". The value of a secret is
// SecretPlaceholder, unless it only refers to a secret of the server
// (${secret:name}); sent back, it keeps the value.
type Parameter struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Value       any    `json:"value"`
	Description string `json:"description,omitempty"`
}

// ParameterUse says which drafts refer to a name, and with how many nodes.
type ParameterUse struct {
	Name   string          `json:"name"`
	UsedIn []ConfigNodeUse `json:"usedIn"`
}

// ParametersResponse answers GET and PUT /api/parameters.
type ParametersResponse struct {
	// Revision goes into the next ParametersRequest.
	Revision   int64       `json:"revision"`
	Parameters []Parameter `json:"parameters"`
	// Uses are the uses of the parameters; those without one are not there.
	Uses []ParameterUse `json:"uses"`
	// Missing are names that flows need and nothing on this server sets.
	Missing []ParameterUse `json:"missing"`
	// Outdated are the flows that still run with other values. A shared
	// config node counts for all of them.
	Outdated []NodeContainer `json:"outdated"`
}

// ParametersRequest is the body of PUT /api/parameters. It replaces all of
// them, if Revision is still the current one.
type ParametersRequest struct {
	Revision   int64       `json:"revision"`
	Parameters []Parameter `json:"parameters"`
}

// ParametersToWire converts the parameters, without secrets; no list is nil.
func ParametersToWire(set *parameters.Set, revision int64, uses []engine.ParameterUse, outdated []engine.Container) ParametersResponse {
	out := ParametersResponse{Revision: revision, Parameters: []Parameter{}, Uses: []ParameterUse{}, Missing: []ParameterUse{}, Outdated: []NodeContainer{}}
	for _, p := range set.All() {
		value := p.Value
		if _, ref := registry.SecretRef(value); p.Kind == parameters.Secret && !ref {
			value = registry.SecretPlaceholder
		}
		out.Parameters = append(out.Parameters, Parameter{Name: p.Name, Kind: string(p.Kind), Value: value, Description: p.Description})
	}
	for _, u := range uses {
		use := ParameterUse{Name: u.Name, UsedIn: []ConfigNodeUse{}}
		for _, in := range u.In {
			use.UsedIn = append(use.UsedIn, ConfigNodeUse{Container: ContainerToWire(in.Container), Nodes: in.Nodes})
		}
		if u.Missing {
			out.Missing = append(out.Missing, use)
		} else {
			out.Uses = append(out.Uses, use)
		}
	}
	for _, c := range outdated {
		out.Outdated = append(out.Outdated, ContainerToWire(c))
	}
	return out
}
