package base

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Runtime returns the registry.NodeRuntime the engine attached to the
// context of Receive or Start, with ok == false outside the engine (a unit
// test calling the node directly). The runtime is also the Output both
// methods receive.
func Runtime(ctx context.Context) (*registry.NodeRuntime, bool) {
	if ctx == nil {
		return nil, false
	}
	return registry.RuntimeFromContext(ctx)
}

// Resolvers builds the typedvalue resolvers for msg: both read the message
// directly and, when ctx carries a NodeRuntime, the flow and global context
// and the node's environment. Without a runtime the flow/global fields stay
// nil (resolving a "flow"/"global" value reports that the context is
// unavailable) and "env" reads the process environment.
func Resolvers(ctx context.Context, msg map[string]any) (typedvalue.Resolver, typedvalue.PropertyResolver) {
	valueResolver := typedvalue.Resolver{Message: msg}
	propResolver := typedvalue.PropertyResolver{Message: msg}

	rt, ok := Runtime(ctx)
	if !ok {
		return valueResolver, propResolver
	}
	valueResolver.Env = rt.Env
	// Assign only non-nil stores: a nil store in the interface field would
	// be non-nil and get dereferenced.
	if rt.FlowContext != nil {
		valueResolver.FlowContext = rt.FlowContext
		propResolver.FlowContext = rt.FlowContext
	}
	if rt.GlobalContext != nil {
		valueResolver.GlobalContext = rt.GlobalContext
		propResolver.GlobalContext = rt.GlobalContext
	}
	return valueResolver, propResolver
}

// Resolver is Resolvers for a node that only reads typed values and never
// writes a PropertyRef.
func Resolver(ctx context.Context, msg map[string]any) typedvalue.Resolver {
	r, _ := Resolvers(ctx, msg)
	return r
}
