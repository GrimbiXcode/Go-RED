package engine

import (
	"cmp"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Parameters of the server (internal/parameters) are environment variables
// that every flow sees, and win over the variables of the flow itself: those
// are the defaults that travel with it. A setting ${NAME} gets the value when
// its node starts (nodeConfig).
//
// A flow keeps the parameters it was started with until it starts again. One
// that refers to a parameter with another value by now is outdated:
// RestartOutdated runs it again as it was deployed, and so does any deploy.

// envValue is the value of a variable. A secret one is for credential
// properties only.
type envValue struct {
	text   string
	secret bool
}

// envFunc looks up an environment variable.
type envFunc func(name string) (envValue, bool)

// public is env as nodes may ask for it: without secrets.
func (env envFunc) public(name string) (string, bool) {
	v, ok := env(name)
	if !ok || v.secret {
		return "", false
	}
	return v.text, true
}

// rootEnv is what every scope of a flow falls back to: the parameters, the
// variables of the flow, and the released ones of the process.
func rootEnv(params *parameters.Set, flowEnv map[string]string) envFunc {
	return func(name string) (envValue, bool) {
		if p, ok := params.Get(name); ok {
			return envValue{text: p.Text(), secret: p.Kind == parameters.Secret}, true
		}
		if v, ok := flowEnv[name]; ok {
			return envValue{text: v}, true
		}
		v, ok := hostguard.LookupEnv(name)
		return envValue{text: v}, ok
	}
}

// resolve is the registry.EnvLookup of a node with this environment.
func (env envFunc) resolve(name string, credential bool) (string, error) {
	v, ok := env(name)
	switch {
	case !ok:
		return "", fmt.Errorf("this server has no parameter %s, and it is no variable of the flow or released one of the server", name)
	case !credential && v.secret:
		return "", fmt.Errorf("the parameter %s is a secret; only fields for secrets can use it", name)
	case !credential:
		return v.text, nil
	}
	if file, ok := registry.SecretRef(v.text); ok {
		return hostguard.Secret(file)
	}
	return v.text, nil
}

// nodeConfig returns the configuration a node of this type runs with: config
// with the values it refers to, variables (registry.EnvRef) and secrets of the
// server (registry.SecretRef). config itself does not change.
func (e *FlowEngine) nodeConfig(nodeType string, config map[string]any, env envFunc) (map[string]any, error) {
	meta, err := e.registry.GetMetadata(nodeType)
	if err != nil {
		return nil, err
	}
	config, err = meta.ResolveEnv(config, env.resolve)
	if err != nil {
		return nil, err
	}
	return e.withSecrets(nodeType, config)
}

// SetParameters replaces the parameters of the server. Nothing that runs
// changes.
func (e *FlowEngine) SetParameters(set *parameters.Set) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.params = set
}

// refersToAny reports whether a node, or a variable of a group or subflow,
// refers to one of names.
func refersToAny(names map[string]bool, nodes map[string]*Node, groups map[string]*Group, vars []EnvVar) bool {
	if len(names) == 0 {
		return false
	}
	found := false
	note := func(name string, _ bool) { found = found || names[name] }
	for _, n := range nodes {
		if !n.Disabled {
			registry.EnvNamesIn(n.Config, note)
		}
	}
	eachEnvVar(groups, vars, func(v EnvVar) {
		if name, ok := v.refersTo(); ok {
			note(name, true)
		}
	})
	return found
}

// refersTo returns the variable of the enclosing scope that v takes its value
// from: by its type, or as ${NAME}.
func (v EnvVar) refersTo() (string, bool) {
	if v.Type == registry.TypedEnv {
		return v.Value, true
	}
	return registry.EnvRef(v.Value)
}

// eachEnvVar calls fn with the variables of the groups and with vars.
func eachEnvVar(groups map[string]*Group, vars []EnvVar, fn func(EnvVar)) {
	for _, g := range groups {
		for _, v := range g.Env {
			fn(v)
		}
	}
	for _, v := range vars {
		fn(v)
	}
}

// outdatedLocked reports whether a flow refers to a parameter that has another
// value than when fr started: the flow as it runs or, unless nil, as in def.
func (e *FlowEngine) outdatedLocked(fr *flowRuntime, def *Flow) bool {
	names := fr.params.Diff(e.params)
	if len(names) == 0 {
		return false
	}
	flowRefers := func(f *Flow, subflows map[string]*Subflow) bool {
		if refersToAny(names, f.Nodes, f.Groups, nil) {
			return true
		}
		for _, sf := range subflows {
			if refersToAny(names, sf.Nodes, sf.Groups, sf.Env) {
				return true
			}
		}
		return false
	}
	return flowRefers(fr.def, fr.subflows) || def != nil && flowRefers(def, e.collectSubflowsLocked(def.Nodes))
}

// outdatedSharedLocked returns the running shared nodes that refer to a
// parameter with another value than when they started. They do not start all
// at once, so each has its own parameters.
func (e *FlowEngine) outdatedSharedLocked() map[string]bool {
	out := map[string]bool{}
	fr := e.active[SharedFlowID]
	for id, inst := range fr.nodes() {
		if refersToAny(inst.params.Diff(e.params), map[string]*Node{id: {Config: inst.config}}, nil, nil) {
			out[id] = true
		}
	}
	return out
}

// OutdatedFlows returns the running flows, and SharedFlowID for the shared
// config nodes, that still run with other values of parameters than there are
// now, in tab order.
func (e *FlowEngine) OutdatedFlows() []Container {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.outdatedFlowsLocked()
}

func (e *FlowEngine) outdatedFlowsLocked() []Container {
	var out []*Flow
	for id, fr := range e.active {
		def := e.flows[id]
		if def != nil && id != SharedFlowID && e.outdatedLocked(fr, nil) {
			out = append(out, def)
		}
	}
	slices.SortFunc(out, func(a, b *Flow) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	var containers []Container
	if len(e.outdatedSharedLocked()) > 0 {
		containers = append(containers, Container{ID: SharedFlowID})
	}
	for _, f := range out {
		containers = append(containers, Container{ID: f.ID, Name: f.Name})
	}
	return containers
}

// RestartOutdated starts the OutdatedFlows again as they were deployed, with
// the parameters of now. Drafts are not deployed. A flow that cannot start
// with them goes on with the old ones.
func (e *FlowEngine) RestartOutdated() []DeployResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	var results []DeployResult
	for _, c := range e.outdatedFlowsLocked() {
		restart := e.restartLocked
		if c.Shared() {
			restart = func(string) error { return e.renewSharedLocked() }
		}
		err := restart(c.ID)
		if err != nil {
			slog.Warn("the flow goes on with the parameters it was started with", "flow", c.ID, "err", err)
		}
		results = append(results, DeployResult{FlowID: c.ID, Err: err})
	}
	return results
}

// renewSharedLocked restarts the outdated shared nodes as they were deployed.
func (e *FlowEngine) renewSharedLocked() error {
	sd, err := e.prepareSharedLocked(e.active[SharedFlowID].def.Clone(), e.outdatedSharedLocked(), "", deployCause{})
	if err != nil {
		return err
	}
	sd.apply()
	return nil
}

// restartLocked starts a running flow again as it was deployed.
func (e *FlowEngine) restartLocked(flowID string) error {
	was, def := e.active[flowID], e.flows[flowID]
	fr, node, err := e.newFlowRuntime(was.def.Clone(), was.subflows)
	if err != nil {
		return fmt.Errorf("%w %s: %v", ErrNodeInit, node, err)
	}
	e.stopRuntimeLocked(was)
	e.runLocked(fr)
	e.publishFlowStatus(def, "")
	return nil
}

// ParameterUse says what refers to a name: how many nodes of which flows and
// subflows, as they are in the drafts.
type ParameterUse struct {
	Name string
	In   []ContainerUse
	// Missing means that at least one of them needs a value and there is none.
	Missing bool
}

// ParameterUses returns the uses of all parameters and of every other name
// that is missing, by name.
func (e *FlowEngine) ParameterUses() []ParameterUse {
	e.mu.RLock()
	defer e.mu.RUnlock()

	// What a subflow finds depends on where it is placed. A name that any flow
	// or instance sets does not count as missing there.
	anywhere := map[string]bool{}
	own := map[Container]map[string]bool{}
	defines := func(c Container, env map[string]string, nodes map[string]*Node, groups map[string]*Group, vars []EnvVar) {
		names := map[string]bool{}
		for name := range env {
			names[name] = true
		}
		set := func(v EnvVar) { names[v.Name] = true }
		eachEnvVar(groups, vars, set)
		for name := range names {
			anywhere[name] = true
		}
		own[c] = names
		for _, n := range nodes {
			if _, ok := SubflowID(n.Type); ok {
				for _, v := range instanceEnv(n.Config) {
					anywhere[v.Name] = true
				}
			}
		}
	}
	for _, f := range e.flows {
		defines(Container{ID: f.ID, Name: f.Name}, f.Config.Environment, f.Nodes, f.Groups, nil)
	}
	for _, sf := range e.subflows {
		defines(Container{Subflow: true, ID: sf.ID, Name: sf.Name}, nil, sf.Nodes, sf.Groups, sf.Env)
	}

	uses := map[string]*ParameterUse{}
	note := func(c Container, name string) *ParameterUse {
		use := uses[name]
		if use == nil {
			use = &ParameterUse{Name: name}
			uses[name] = use
		}
		if n := len(use.In); n == 0 || use.In[n-1].Container != c {
			use.In = append(use.In, ContainerUse{Container: c})
		}
		return use
	}
	e.eachContainerLocked(func(c Container, nodes []*Node) bool {
		missing := func(name string) bool {
			if _, ok := e.params.Get(name); ok || own[c][name] || c.Subflow && anywhere[name] {
				return false
			}
			if _, ok := instance.Current().Env(name); ok || strings.HasPrefix(name, "NR_") {
				return false
			}
			_, ok := hostguard.LookupEnv(name)
			return !ok
		}
		found := func(name string, needed bool) {
			if use := note(c, name); needed && missing(name) {
				use.Missing = true
			}
		}
		for _, n := range nodes {
			if n.Disabled {
				continue
			}
			names := map[string]bool{}
			registry.EnvNamesIn(n.Config, func(name string, needed bool) { names[name] = names[name] || needed })
			for name, needed := range names {
				found(name, needed)
				uses[name].In[len(uses[name].In)-1].Nodes++
			}
		}
		var groups map[string]*Group
		var vars []EnvVar
		if c.Subflow {
			groups, vars = e.subflows[c.ID].Groups, e.subflows[c.ID].Env
		} else {
			groups = e.flows[c.ID].Groups
		}
		eachEnvVar(groups, vars, func(v EnvVar) {
			if name, ok := v.refersTo(); ok {
				found(name, true)
			}
		})
		return true
	})
	out := make([]ParameterUse, 0, len(uses))
	for _, name := range slices.Sorted(maps.Keys(uses)) {
		if _, ok := e.params.Get(name); ok || uses[name].Missing {
			out = append(out, *uses[name])
		}
	}
	return out
}
