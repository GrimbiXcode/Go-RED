package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// While somebody configures nodes, a config node can look around at the other
// side (registry.Explorer). It does so with an instance of its own, made from
// what the form has right now, so nothing needs to be saved or deployed, and
// nothing that runs notices. The instance stays for a moment, because the
// next question follows soon and logging in takes a while.

// ErrExplore goes with what the other side, or the way there, answered.
var ErrExplore = errors.New("cannot look at the other side")

const (
	exploreIdle    = time.Minute
	exploreTimeout = 30 * time.Second
	maxExplorers   = 8
)

// explorer is an instance that answers questions.
type explorer struct {
	node  registry.Explorer
	close func()
	timer *time.Timer
	ready chan struct{} // closed once node or err are set
	err   error
	used  time.Time
	users int
	gone  bool // close it when the last user leaves
}

type explorers struct {
	mu      sync.Mutex
	stopped bool
	open    map[[sha256.Size]byte]*explorer
}

// Explore asks the other side of a config node of a flow, a subflow or the
// shared nodes. A flow finds the shared ones as well. config is the
// configuration to use, nil for that of the draft; placeholders stand for the
// secrets of the draft. fresh reports whether this made a new connection.
func (e *FlowEngine) Explore(ctx context.Context, containerID, nodeID string, config map[string]any, query registry.ExploreQuery) (result *registry.ExploreResult, fresh bool, err error) {
	key, create, err := e.prepareExplorer(containerID, nodeID, config)
	if err != nil {
		return nil, false, err
	}
	x, fresh, err := e.exploring.take(key, create)
	if err != nil {
		return nil, fresh, err
	}
	defer e.exploring.leave(key, x)
	ctx, cancel := context.WithTimeout(ctx, exploreTimeout)
	defer cancel()
	result, err = x.node.Explore(ctx, query)
	if err != nil {
		// A new attempt begins anew: the machine may be there by then.
		e.exploring.drop(key, x)
		return nil, fresh, fmt.Errorf("%w: %w", ErrExplore, err)
	}
	return result, fresh, nil
}

// prepareExplorer returns a function that makes the instance, and a key that
// is the same as long as it would make the same one.
func (e *FlowEngine) prepareExplorer(containerID, nodeID string, config map[string]any) (key [sha256.Size]byte, create makeExplorer, err error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	shared := e.flows[SharedFlowID]
	var own map[string]*Node
	var changed time.Time
	env := rootEnv(e.params, nil)
	if def, ok := e.flows[containerID]; ok {
		own, changed, env = def.Nodes, def.UpdatedAt, rootEnv(e.params, def.Config.Environment)
	} else if sf, ok := e.subflows[containerID]; ok {
		own, changed, env = sf.Nodes, sf.UpdatedAt, layerEnv(sf.Env, env)
	} else {
		return key, nil, fmt.Errorf("%w: %s", ErrFlowNotFound, containerID)
	}
	nodes := map[string]*Node{}
	for _, all := range []map[string]*Node{shared.Nodes, own} {
		for id, n := range all {
			if !n.Disabled {
				c := *n
				c.Config = cloneMap(n.Config)
				nodes[id] = &c
			}
		}
	}
	n, ok := nodes[nodeID]
	if !ok {
		return key, nil, fmt.Errorf("%w: %s", ErrNodeNotFound, nodeID)
	}
	if typ, ok := e.registry.Lookup(n.Type); !ok {
		return key, nil, fmt.Errorf("%w: %s is not available on this server", ErrInvalidFlow, n.Type)
	} else if _, ok := typ.Factory().(registry.Explorer); !ok {
		return key, nil, fmt.Errorf("%w: %s has nothing to look at", ErrInvalidFlow, n.Type)
	}
	if config != nil {
		old := map[string]map[string]any{nodeID: n.Config}
		n.Config = cloneMap(config)
		e.restoreNodes(map[string]*Node{nodeID: n}, old)
	}
	what, err := json.Marshal([]any{containerID, nodeID, n.Type, n.Config, changed, shared.UpdatedAt, fmt.Sprintf("%p", e.params)})
	if err != nil {
		return key, nil, fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	return sha256.Sum256(what), func() (registry.Explorer, func(), error) { return e.newExplorer(containerID, nodeID, nodes, env) }, nil
}

// makeExplorer makes an instance and returns what closes it.
type makeExplorer func() (node registry.Explorer, end func(), err error)

// newExplorer makes the instance of a node, and those of the config nodes it
// refers to when it asks for them.
func (e *FlowEngine) newExplorer(containerID, nodeID string, nodes map[string]*Node, env envFunc) (registry.Explorer, func(), error) {
	var mu sync.Mutex
	made := map[string]registry.Node{}
	ended := false
	end := func() {
		mu.Lock()
		defer mu.Unlock()
		ended = true
		for _, node := range made {
			if c, ok := node.(registry.Closeable); ok {
				_ = c.Close()
			}
		}
	}
	var get func(id string) (registry.Node, bool)
	create := func(id string) (registry.Node, error) {
		n := nodes[id]
		node, err := e.newNode(containerID, &nodeSpec{id: id, local: id, typ: n.Type, name: n.Name, config: n.Config}, env)
		if err != nil {
			return nil, err
		}
		// The others only have settings to give; opened they would show up
		// among the nodes that run.
		if opener, ok := node.(registry.Opener); ok && id == nodeID {
			err = opener.Open(registry.NewNodeRuntime(registry.RuntimeOptions{FlowID: containerID, NodeID: id, NodeType: n.Type, NodeName: n.Name, Env: env.public, GetNode: get}))
		}
		return node, err
	}
	get = func(id string) (registry.Node, bool) {
		n, ok := nodes[id]
		if !ok || id == nodeID {
			return nil, false
		}
		if meta, err := e.registry.GetMetadata(n.Type); err != nil || meta.Category != ConfigCategory {
			return nil, false
		}
		mu.Lock()
		defer mu.Unlock()
		if node, ok := made[id]; ok || ended {
			return node, ok
		}
		node, err := create(id)
		if err != nil {
			slog.Warn("a config node cannot be set up", "flow", containerID, "node", id, "err", err)
			return nil, false
		}
		made[id] = node
		return node, true
	}
	node, err := create(nodeID)
	if err != nil {
		end()
		return nil, nil, fmt.Errorf("%w: %v", ErrNodeInit, err)
	}
	x, ok := node.(registry.Explorer)
	if !ok { // missing or blocked
		end()
		return nil, nil, fmt.Errorf("%w: this node type cannot be used on this server", ErrInvalidFlow)
	}
	// The node itself first: it uses the others.
	return x, func() {
		if c, ok := node.(registry.Closeable); ok {
			_ = c.Close()
		}
		end()
	}, nil
}

// take returns the instance for key and makes it if there is none.
func (s *explorers) take(key [sha256.Size]byte, create makeExplorer) (x *explorer, fresh bool, err error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, false, fmt.Errorf("%w: the server is stopping", ErrExplore)
	}
	x = s.open[key]
	if x == nil {
		fresh = true
		x = &explorer{ready: make(chan struct{})}
		if s.open == nil {
			s.open = map[[sha256.Size]byte]*explorer{}
		}
		s.makeRoomLocked()
		s.open[key] = x
	}
	x.users++
	x.used = time.Now()
	if x.timer != nil {
		x.timer.Stop()
	}
	s.mu.Unlock()
	if fresh {
		x.node, x.close, x.err = create()
		close(x.ready)
	}
	<-x.ready
	if x.err != nil {
		s.drop(key, x)
		s.leave(key, x)
		return nil, fresh, x.err
	}
	return x, fresh, nil
}

// makeRoomLocked gives up the instance that nobody has used for longest.
func (s *explorers) makeRoomLocked() {
	if len(s.open) < maxExplorers {
		return
	}
	var oldest [sha256.Size]byte
	var found *explorer
	for key, x := range s.open {
		if found == nil || x.used.Before(found.used) {
			oldest, found = key, x
		}
	}
	s.dropLocked(oldest, found)
}

// endLater closes the instance, if it was made: that may take a while.
func (x *explorer) endLater() {
	if x.close != nil {
		go x.close()
	}
}

// leave ends the use of x.
func (s *explorers) leave(key [sha256.Size]byte, x *explorer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x.users--
	if x.users > 0 {
		return
	}
	if x.gone {
		x.endLater()
		return
	}
	x.timer = time.AfterFunc(exploreIdle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if x.users == 0 {
			s.dropLocked(key, x)
		}
	})
}

// drop makes the next question begin with a new instance.
func (s *explorers) drop(key [sha256.Size]byte, x *explorer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(key, x)
}

func (s *explorers) dropLocked(key [sha256.Size]byte, x *explorer) {
	if x.gone {
		return
	}
	x.gone = true
	if s.open[key] == x {
		delete(s.open, key)
	}
	if x.timer != nil {
		x.timer.Stop()
	}
	if x.users == 0 {
		x.endLater()
	}
}

// stop gives up all instances.
func (s *explorers) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	for key, x := range s.open {
		s.dropLocked(key, x)
	}
}
