package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A deployed flow is one flat set of node instances, but its nodes live in
// scopes: the flow itself is the root scope, and every subflow instance
// opens a scope of its own below the scope it is placed in. A scope gives
// its nodes their own event bus (Catch, Status and Complete nodes see only
// their scope), their own flow context and their environment. Node IDs
// inside a scope are local; the runtime keys instances by their full ID,
// the local ID prefixed with the path of instance IDs ("inst/inner",
// "outer/inner/node").

// envFunc looks up an environment variable.
type envFunc func(name string) (string, bool)

// scope is one level of nesting in a deployed flow.
type scope struct {
	parent *scope
	// prefix turns a local node ID into a full one: "" at the root,
	// "<instance full ID>/" below.
	prefix string

	// instance is the subflow instance node this scope runs for and
	// subflow its definition; both nil at the root.
	instance *nodeSpec
	subflow  *Subflow

	groups  map[string]*Group
	groupOf map[string]string // member ID (node or group) -> group ID

	events      *registry.EventBus
	flowContext registry.ContextStore
	// flowContextID is the flow context's scope id in every store: the
	// flow ID at the root, "<flow ID>/<instance full ID>" below.
	flowContextID string
	env           envFunc
	groupEnv      map[string]envFunc
}

func newScope(parent *scope, instance *nodeSpec, sf *Subflow, groups map[string]*Group) *scope {
	sc := &scope{parent: parent, instance: instance, subflow: sf, groups: groups, groupOf: map[string]string{}}
	if instance != nil {
		sc.prefix = instance.id + "/"
	}
	for id, g := range groups {
		for _, m := range g.Nodes {
			sc.groupOf[m] = id
		}
	}
	return sc
}

// init creates the scope's runtime services. Parents are initialised
// before their children (plan appends scopes in that order).
func (sc *scope) init(e *FlowEngine, fr *flowRuntime) {
	sc.events = registry.NewEventBus()
	if sc.parent == nil {
		sc.flowContextID = fr.id
		flowEnv := fr.def.Config.Environment
		sc.env = func(name string) (string, bool) {
			if v, ok := flowEnv[name]; ok {
				return v, true
			}
			return hostguard.LookupEnv(name)
		}
	} else {
		sc.flowContextID = fr.id + "/" + sc.instance.id
		vars := mergeEnv(sc.subflow.Env, instanceEnv(sc.instance.config))
		sc.env = layerEnv(vars, sc.parent.nodeEnv(sc.instance.local))
	}
	sc.flowContext = e.defaultContext.Open(ContextScopeFlow, sc.flowContextID)
	sc.groupEnv = make(map[string]envFunc, len(sc.groups))
	for id := range sc.groups {
		sc.groupEnvFor(id, 0)
	}

	// Statuses become editor events under the node's full ID.
	prefix := sc.prefix
	sc.events.OnStatus(func(evt registry.NodeStatusEvent) {
		evt.NodeID = prefix + evt.NodeID
		fr.onStatus(evt)
	})
}

func (sc *scope) groupEnvFor(id string, depth int) envFunc {
	if env, ok := sc.groupEnv[id]; ok {
		return env
	}
	outer := sc.env
	if parent, ok := sc.groupOf[id]; ok && depth <= len(sc.groups) {
		outer = sc.groupEnvFor(parent, depth+1)
	}
	env := layerEnv(sc.groups[id].Env, outer)
	sc.groupEnv[id] = env
	return env
}

// nodeEnv is the environment a node of this scope sees, apart from the
// NR_* built-ins: its groups' variables, innermost first, then the scope's.
func (sc *scope) nodeEnv(localID string) envFunc {
	if g, ok := sc.groupOf[localID]; ok {
		if env, ok := sc.groupEnv[g]; ok {
			return env
		}
	}
	return sc.env
}

// wantsErrors reports whether an error published in this scope reaches a
// handler, here or in a scope it escalates to.
func (sc *scope) wantsErrors() bool {
	for s := sc; s != nil; s = s.parent {
		if s.events.HasErrorHandlers() {
			return true
		}
	}
	return false
}

// publishError hands evt to the scope's Catch nodes. If none of a subflow takes
// it, it goes on to the parent scope as an error of the subflow instance node,
// as Node-RED does.
func (sc *scope) publishError(evt registry.NodeErrorEvent) registry.Handling {
	for {
		handling := sc.events.PublishError(evt)
		if handling != registry.Unhandled || sc.parent == nil {
			return handling
		}
		evt.NodeID = sc.instance.local
		evt.NodeType = sc.instance.typ
		sc = sc.parent
	}
}

// layerEnv returns a lookup that answers from vars and falls through to
// outer. A variable of type "env" names another variable, looked up in
// outer.
func layerEnv(vars []EnvVar, outer envFunc) envFunc {
	if len(vars) == 0 {
		return outer
	}
	byName := make(map[string]EnvVar, len(vars))
	for _, v := range vars {
		byName[v.Name] = v
	}
	return func(name string) (string, bool) {
		v, ok := byName[name]
		if !ok {
			return outer(name)
		}
		if v.Type == "env" {
			return outer(v.Value)
		}
		return v.Value, true
	}
}

// mergeEnv returns defaults with overrides applied by name.
func mergeEnv(defaults, overrides []EnvVar) []EnvVar {
	out := append([]EnvVar(nil), defaults...)
	for _, o := range overrides {
		i := slices.IndexFunc(out, func(v EnvVar) bool { return v.Name == o.Name })
		if i >= 0 {
			out[i] = o
		} else {
			out = append(out, o)
		}
	}
	return out
}

// instanceEnv reads the property overrides of a subflow instance, its
// config key "env" (a list of EnvVar).
func instanceEnv(config map[string]any) []EnvVar {
	raw, ok := config["env"]
	if !ok || raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var vars []EnvVar
	if err := json.Unmarshal(data, &vars); err != nil {
		slog.Warn("subflow instance env ignored", "err", err)
		return nil
	}
	return vars
}

// builtinEnv returns the NR_* variables of a node, Node-RED's built-in
// environment: the node's, its innermost group's, the flow's and the
// nearest subflow instance's ID, name and path. Empty values are left out.
func builtinEnv(def *Flow, sc *scope, spec *nodeSpec) map[string]string {
	vars := map[string]string{
		"NR_NODE_ID":   spec.local,
		"NR_NODE_NAME": spec.name,
		"NR_NODE_PATH": def.ID + "/" + spec.id,
		"NR_FLOW_ID":   def.ID,
		"NR_FLOW_NAME": def.Name,
	}
	if g, ok := sc.groupOf[spec.local]; ok {
		vars["NR_GROUP_ID"] = g
		vars["NR_GROUP_NAME"] = sc.groups[g].Name
	}
	if sc.instance != nil {
		name := sc.instance.name
		if name == "" {
			name = sc.subflow.Name
		}
		vars["NR_SUBFLOW_ID"] = sc.instance.local
		vars["NR_SUBFLOW_NAME"] = name
		vars["NR_SUBFLOW_PATH"] = def.ID + "/" + sc.instance.id
	}
	for k, v := range vars {
		if v == "" {
			delete(vars, k)
		}
	}
	return vars
}

// withBuiltins puts the NR_* variables, and those about this server
// (instance.Identity.Env), in front of env.
func withBuiltins(builtins map[string]string, env envFunc) envFunc {
	return func(name string) (string, bool) {
		if v, ok := instance.Current().Env(name); ok {
			return v, true
		}
		if strings.HasPrefix(name, "NR_") {
			if v, ok := builtins[name]; ok {
				return v, true
			}
		}
		return env(name)
	}
}

// planError names the node (full ID) a plan failed at.
type planError struct {
	node string
	err  error
}

func (e *planError) Error() string { return e.err.Error() }
func (e *planError) Unwrap() error { return e.err }

// planned is the flat graph a runtime is built from.
type planned struct {
	scopes []*scope // root first, parents before children
	nodes  []nodeSpec
	wires  []wireSpec
}

// planner expands subflow instances. Every instance becomes virtual nodes
// that only forward: its input (the instance's full ID) and one per output
// ("<full ID>#<k>"). Wires are first collected with virtual nodes as
// sources and targets and then collapsed, so at runtime a message goes
// straight from one real node to the next.
type planner struct {
	subflows map[string]*Subflow
	out      planned
	real     map[string]bool
	virtual  map[string][]string
}

// plan turns a flow snapshot and the subflows it uses into the flat graph
// to instantiate. Disabled nodes (and disabled instances with everything
// in them) and wires touching them are left out.
func plan(def *Flow, subflows map[string]*Subflow) (planned, error) {
	p := &planner{subflows: subflows, real: map[string]bool{}, virtual: map[string][]string{}}
	root := newScope(nil, nil, nil, def.Groups)
	p.out.scopes = append(p.out.scopes, root)
	if err := p.expand(root, def.Nodes, def.Connections, nil); err != nil {
		return planned{}, err
	}

	wires := make([]wireSpec, 0, len(p.out.wires))
	for _, w := range p.out.wires {
		for _, target := range p.resolve(w.target, map[string]bool{}, nil) {
			wires = append(wires, wireSpec{source: w.source, sourcePort: w.sourcePort, target: target})
		}
	}
	p.out.wires = wires
	return p.out, nil
}

func (p *planner) expand(sc *scope, nodes map[string]*Node, conns []NodeConnection, stack []string) error {
	for id, n := range nodes {
		if n.Disabled {
			continue
		}
		spec := nodeSpec{id: sc.prefix + id, local: id, typ: n.Type, name: n.Name, config: n.Config, processing: n.Processing, sc: sc}
		sfID, isInstance := SubflowID(n.Type)
		if !isInstance {
			p.out.nodes = append(p.out.nodes, spec)
			p.real[spec.id] = true
			continue
		}
		sf := p.subflows[sfID]
		switch {
		case sf == nil:
			return &planError{spec.id, fmt.Errorf("%w: %s", ErrSubflowNotFound, sfID)}
		case slices.Contains(stack, sfID):
			return &planError{spec.id, fmt.Errorf("%w: %s contains itself", ErrInvalidSubflow, sfID)}
		case len(stack) >= maxSubflowDepth:
			return &planError{spec.id, fmt.Errorf("%w: subflows nest deeper than %d", ErrInvalidSubflow, maxSubflowDepth)}
		}
		child := newScope(sc, &spec, sf, sf.Groups)
		p.out.scopes = append(p.out.scopes, child)
		p.virtual[spec.id] = nil
		for k := range sf.Outputs {
			p.virtual[spec.id+"#"+strconv.Itoa(k)] = nil
		}
		if err := p.expand(child, sf.Nodes, sf.Connections, append(stack, sfID)); err != nil {
			return err
		}
	}

	for _, c := range conns {
		source, port, ok := p.endpoint(sc, nodes, c.SourceNode, c.SourcePort, true)
		if !ok {
			continue
		}
		target, _, ok := p.endpoint(sc, nodes, c.TargetNode, c.TargetPort, false)
		if !ok {
			continue
		}
		if _, virtual := p.virtual[source]; virtual {
			p.virtual[source] = append(p.virtual[source], target)
			continue
		}
		p.out.wires = append(p.out.wires, wireSpec{source: source, sourcePort: port, target: target})
	}
	return nil
}

// endpoint maps one end of a connection in scope sc to a full ID: a real
// node, or the virtual node of a subflow instance's port or of the scope's
// own input or output. ok is false for ends that are not part of the
// runtime (disabled or unknown nodes, unknown ports).
func (p *planner) endpoint(sc *scope, nodes map[string]*Node, nodeID, port string, source bool) (string, string, bool) {
	var id string
	switch {
	case nodeID == SubflowInputNode && source && sc.instance != nil:
		id = sc.instance.id
	case nodeID == SubflowOutputNode && !source && sc.instance != nil:
		id = sc.instance.id + "#" + port
	default:
		n, ok := nodes[nodeID]
		if !ok || n.Disabled {
			return "", "", false
		}
		id = sc.prefix + nodeID
		if _, isInstance := SubflowID(n.Type); isInstance && source {
			if port == "" {
				port = "0"
			}
			id += "#" + port
		}
	}
	if _, virtual := p.virtual[id]; !virtual && !p.real[id] {
		slog.Warn("wire to or from an unknown subflow port ignored", "node", id)
		return "", "", false
	}
	return id, port, true
}

// resolve returns the real nodes a wire to id ends at, following virtual
// nodes; visited breaks loops of virtual nodes.
func (p *planner) resolve(id string, visited map[string]bool, out []string) []string {
	if p.real[id] {
		return append(out, id)
	}
	if visited[id] {
		return out
	}
	visited[id] = true
	for _, next := range p.virtual[id] {
		out = p.resolve(next, visited, out)
	}
	return out
}

// collectSubflowsLocked returns copies of every subflow the nodes use,
// directly or through other subflows. Unknown IDs are left out; plan
// reports them. Must be called with e.mu held.
func (e *FlowEngine) collectSubflowsLocked(nodes map[string]*Node) map[string]*Subflow {
	out := map[string]*Subflow{}
	queue := usedSubflows(nodes)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, done := out[id]; done {
			continue
		}
		sf, ok := e.subflows[id]
		if !ok {
			continue
		}
		out[id] = sf.Clone()
		queue = append(queue, usedSubflows(sf.Nodes)...)
	}
	return out
}

// errPlan unwraps a plan failure into the failing node and its error.
func errPlan(err error) (string, error) {
	var pe *planError
	if errors.As(err, &pe) {
		return pe.node, pe.err
	}
	return "", err
}

// contextIDs returns the scope ids of the node contexts and the subflow
// instance flow contexts a deployed definition uses, so a redeploy or a
// delete can remove the contexts of what is gone. A definition that does
// not plan falls back to its top-level nodes.
func (e *FlowEngine) contextIDs(def *Flow, subflows map[string]*Subflow) (nodes, flows map[string]bool) {
	nodes, flows = map[string]bool{}, map[string]bool{}
	g, err := e.plan(def, subflows)
	if err != nil {
		for id := range def.Nodes {
			nodes[nodeContextID(def.ID, id)] = true
		}
		return nodes, flows
	}
	for _, spec := range g.nodes {
		nodes[nodeContextID(def.ID, spec.id)] = true
	}
	for _, sc := range g.scopes {
		if sc.instance != nil {
			flows[def.ID+"/"+sc.instance.id] = true
		}
	}
	return nodes, flows
}
