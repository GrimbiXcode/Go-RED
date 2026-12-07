// Package rangenode provides the Range node implementation (Node-RED type
// ID "range" - named rangenode here since "range" is a Go keyword and
// can't be a package name).
//
// Range linearly rescales a numeric property from an input range to an
// output range, optionally clamping or wrapping ("rolling") the result into
// the output range, and optionally rounding to an integer.
package rangenode

import (
	"context"
	"fmt"
	"math"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Node holds a Range node's configuration.
type Node struct {
	Property                     typedvalue.PropertyRef
	MinIn, MaxIn, MinOut, MaxOut float64
	// Action is "scale" (plain linear rescale, the default - values outside
	// [MinIn,MaxIn] produce values outside [MinOut,MaxOut] too), "clamp"
	// (scale then clamp into [MinOut,MaxOut]), or "roll" (scale then wrap
	// into [MinOut,MaxOut]).
	Action string
	Round  bool
}

// Receive implements registry.InputNode: it scales Property in msg and
// sends msg on port 0 (unchanged when the property is missing).
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if msg == nil {
		msg = registry.Msg{}
	}
	_, propResolver := base.Resolvers(ctx, msg)

	val, exists := n.Property.Get(propResolver)
	if !exists {
		out.Send(0, msg)
		return nil
	}

	num, ok := base.ToFloat(val)
	if !ok {
		return fmt.Errorf("range: property value %v is not numeric", val)
	}

	result := scale(num, n.MinIn, n.MaxIn, n.MinOut, n.MaxOut)
	switch n.Action {
	case "clamp":
		result = clamp(result, n.MinOut, n.MaxOut)
	case "roll":
		result = roll(result, n.MinOut, n.MaxOut)
	}
	if n.Round {
		result = math.Round(result)
	}

	if err := n.Property.Set(propResolver, result); err != nil {
		return fmt.Errorf("range: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func scale(v, minIn, maxIn, minOut, maxOut float64) float64 {
	if maxIn == minIn {
		return minOut
	}
	return (v-minIn)/(maxIn-minIn)*(maxOut-minOut) + minOut
}

func clamp(v, a, b float64) float64 {
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	switch {
	case v < lo:
		return lo
	case v > hi:
		return hi
	default:
		return v
	}
}

// roll wraps v into [minOut, maxOut) using true modulo (not a loop), so it
// stays well-defined and fast for any input magnitude.
func roll(v, minOut, maxOut float64) float64 {
	span := maxOut - minOut
	if span == 0 {
		return minOut
	}
	m := math.Mod(v-minOut, span)
	if m < 0 {
		m += span
	}
	return minOut + m
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Action {
	case "", "scale", "clamp", "roll":
		return nil
	default:
		return fmt.Errorf("range: unsupported action %q", n.Action)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	c := base.Config(config)
	n.MinIn = c.Float("minin", 0)
	n.MaxIn = c.Float("maxin", 100)
	n.MinOut = c.Float("minout", 0)
	n.MaxOut = c.Float("maxout", 100)

	n.Action = "scale"
	if a, ok := config["action"].(string); ok && a != "" {
		n.Action = a
	}
	if r, ok := config["round"].(bool); ok {
		n.Round = r
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("range", func() registry.Node {
		return &Node{
			Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"},
			MinIn:    0, MaxIn: 100, MinOut: 0, MaxOut: 100,
			Action: "scale",
		}
	}, registry.NodeMetadata{
		ID:          "range",
		Type:        "range",
		Name:        "Range",
		Description: "Scales a numeric property from one range to another, with optional clamp/roll and rounding",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message with a numeric property", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message with the scaled property", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:        "object",
					Description: `Property to scale, e.g. {"type":"msg","path":"payload"}`,
					Default:     map[string]interface{}{"type": "msg", "path": "payload"},
					Label:       "Property",
					Order:       1,
					Widget:      "typedInput",
					TypedInput:  &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"},
				},
				"action": {
					Type:        "string",
					Description: "scale, clamp, or roll",
					Default:     "scale",
					Label:       "Action",
					Order:       2,
					Widget:      "select",
					Options:     []registry.Option{{Value: "scale", Label: "Scale"}, {Value: "clamp", Label: "Scale and limit"}, {Value: "roll", Label: "Scale and wrap"}},
				},
				"minin": {
					Type:        "number",
					Description: "Input range minimum",
					Default:     float64(0),
					Label:       "From",
					Group:       "Input range",
					Order:       3,
					Widget:      "number",
				},
				"maxin": {
					Type:        "number",
					Description: "Input range maximum",
					Default:     float64(100),
					Label:       "To",
					Group:       "Input range",
					Order:       4,
					Widget:      "number",
				},
				"minout": {
					Type:        "number",
					Description: "Output range minimum",
					Default:     float64(0),
					Label:       "From",
					Group:       "Output range",
					Order:       5,
					Widget:      "number",
				},
				"maxout": {
					Type:        "number",
					Description: "Output range maximum",
					Default:     float64(100),
					Label:       "To",
					Group:       "Output range",
					Order:       6,
					Widget:      "number",
				},
				"round": {
					Type:        "boolean",
					Description: "Round the result to the nearest integer",
					Default:     false,
					Label:       "Round to integer",
					Order:       7,
					Widget:      "boolean",
				},
			},
		},
		Help: "**Maps a number from one range to another.** *Scale* maps linearly, *Scale and limit* also clamps to the output range, *Scale and wrap* rolls over.",
		Icon: "sliders-horizontal",
		Tags: []string{"function", "range", "scale"},
	})
	if err != nil {
		panic(err)
	}
}
