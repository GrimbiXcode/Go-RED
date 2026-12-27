// Package unit provides the node that converts measured values into other
// units and keeps the unit in the message.
package unit

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

type target struct {
	name string
	measure
}

// Node is a unit node.
type Node struct {
	value typedvalue.PropertyRef
	// from is the unit of messages that do not name one.
	from    string
	targets []target
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	if err := n.convert(ctx, msg); err != nil {
		return fmt.Errorf("unit: %w", err)
	}
	out.Send(0, msg)
	return nil
}

func (n *Node) convert(ctx context.Context, msg registry.Msg) error {
	_, resolver := base.Resolvers(ctx, msg)
	value, ok := n.value.Get(resolver)
	if !ok {
		return fmt.Errorf("%s.%s does not exist", n.value.Type, n.value.Path)
	}
	if values, several := value.(map[string]any); several {
		return n.convertAll(msg, values)
	}
	from, _ := msg["unit"].(string)
	if strings.TrimSpace(from) == "" {
		from = n.from
	}
	if from == "" {
		return errors.New("the message has no msg.unit, and no unit is set for that case")
	}
	number, ok := base.ToReading(value)
	if !ok {
		return fmt.Errorf("the value is not a number: %s", base.Quoted(value))
	}
	m, err := parse(from)
	if err != nil {
		return err
	}
	to := n.targetFor(m)
	if to == nil {
		return fmt.Errorf("%s cannot be converted into %s", from, n.wanted())
	}
	if err := n.value.Set(resolver, convert(number, m, to.measure)); err != nil {
		return err
	}
	msg["unit"] = to.name
	return nil
}

// convertAll converts the values of an object that have a unit in msg.units
// for which there is a target. The others stay as they are.
func (n *Node) convertAll(msg registry.Msg, values map[string]any) error {
	names, ok := msg["units"].(map[string]any)
	if !ok {
		return errors.New("several values need their units in msg.units")
	}
	for name, raw := range names {
		from, _ := raw.(string)
		value, ok := values[name]
		if !ok || value == nil || strings.TrimSpace(from) == "" {
			continue
		}
		m, err := parse(from)
		if err != nil {
			continue // "pcs" and the like
		}
		to := n.targetFor(m)
		if to == nil {
			continue
		}
		number, ok := base.ToReading(value)
		if !ok {
			return fmt.Errorf("%s is not a number: %s", name, base.Quoted(value))
		}
		values[name], names[name] = convert(number, m, to.measure), to.name
	}
	return nil
}

func (n *Node) targetFor(m measure) *target {
	for i := range n.targets {
		if n.targets[i].dim == m.dim {
			return &n.targets[i]
		}
	}
	return nil
}

func (n *Node) wanted() string {
	all := make([]string, len(n.targets))
	for i, t := range n.targets {
		all[i] = t.name
	}
	return strings.Join(all, " or ")
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.value = base.ParsePropertyRef(config["value"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	n.from, n.targets = strings.TrimSpace(c.String("from", "")), nil
	if n.from != "" {
		if _, err := parse(n.from); err != nil {
			return fmt.Errorf("unit: %w", err)
		}
	}
	for _, name := range base.TrimmedList(c.StringSlice("to")) {
		m, err := parse(name)
		if err != nil {
			return fmt.Errorf("unit: %w", err)
		}
		if other := n.targetFor(m); other != nil {
			return fmt.Errorf("unit: %s and %s measure the same", other.name, name)
		}
		n.targets = append(n.targets, target{name, m})
	}
	if len(n.targets) == 0 {
		return errors.New("unit: a unit to convert into is required")
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("unit", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "unit",
		Type:        "unit",
		Name:        "Unit",
		Description: "Converts values into other units",
		Category:    "function",
		Icon:        "ruler",
		Tags:        []string{"function", "unit", "convert", "scale", "measure"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "A value with msg.unit, or an object with msg.units", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The message in the new unit", Required: true}},
		ConfigSchema: registry.Schema{Required: []string{"to"}, Properties: map[string]registry.Property{
			"value": {Type: "object", Default: map[string]any{"type": "msg", "path": "payload"}, Label: "Value", Order: 1, Widget: registry.WidgetTypedInput,
				TypedInput: &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"}},
			"to": {Type: "array", Default: []any{}, Label: "Convert into", Order: 2, Widget: registry.WidgetStringList, Placeholder: "bar, °C, m³/h",
				Description: "One unit for each quantity, such as bar and °C"},
			"from": {Type: "string", Default: "", Label: "Unit of values without one", Placeholder: "psi", Order: 3, Widget: registry.WidgetText,
				Description: "msg.unit counts if it is there"},
		}},
		Help: "**Converts measured values**, for example psi into bar. The unit is in `msg.unit`, as `modbus read`, `s7 read` and `opcua read` set it, and has the new one afterwards.\n\n" +
			"**Several values** in an object have their units in `msg.units`, by the same names. Name one target for each quantity: with `bar` and `°C`, all pressures become bar and all temperatures °C. What fits no target stays as it is. A single value that cannot be converted is an error.\n\n" +
			"**Units.** The usual ones with their SI prefixes: `m`, `l`, `g`, `t`, `s`, `min`, `h`, `Pa`, `bar`, `psi`, `J`, `Wh`, `W`, `PS`, `hp`, `V`, `A`, `Ω`, `Hz`, `rpm`, `K`, `°C`, `°F`, `%`, `ppm`, also combined: `m³/h`, `l/min`, `kWh/m²`, `kg/h`, `Nm`. `m3` is `m³`, and `gal` is the American gallon. `Nm³` is a volume of gas at standard conditions and is not converted into `m³`. Upper and lower case count.\n\n" +
			"Temperatures are converted as readings: a difference of 10 K would not become 10 °C.",
	})
	if err != nil {
		panic(err)
	}
}
