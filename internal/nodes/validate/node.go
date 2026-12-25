// Package validate provides the validate node: it checks a value of every
// message against a JSON schema and sends the message on its first output if
// it fits, otherwise on the second one.
package validate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/GrimbiXcode/Go-RED/internal/msgschema"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

const (
	portValid = iota
	portInvalid
)

// keyInfo is the message property that says what is wrong.
const keyInfo = "validation"

// Node is the validate node.
type Node struct {
	property  typedvalue.PropertyRef
	schema    *msgschema.Schema
	parseText bool

	invalid atomic.Int64
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	n.parseText = c.Bool("parseText", false)
	text := c.String("schema", "")
	if strings.TrimSpace(text) == "" {
		return errors.New("validate: enter a JSON schema")
	}
	schema, err := msgschema.Compile(text)
	if err != nil {
		return fmt.Errorf("validate: JSON schema: %w", err)
	}
	n.schema = schema
	return nil
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	delete(msg, keyInfo) // of another validate node before
	_, resolver := base.Resolvers(ctx, msg)
	problems, err := n.check(resolver)
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	if len(problems) == 0 {
		out.Send(portValid, msg)
		return nil
	}
	rt, _ := registry.RuntimeFromContext(ctx)
	rt.Status(registry.Status{Fill: "yellow", Shape: "ring", Text: fmt.Sprintf("%d invalid, last: %s", n.invalid.Add(1), problems[0])})
	if !rt.Wired(portInvalid) {
		return registry.Permanent(fmt.Errorf("validate: %s", join(problems)))
	}
	list := make([]any, len(problems))
	for i, p := range problems {
		list[i] = map[string]any{"path": p.Path, "message": p.Message}
	}
	msg[keyInfo] = map[string]any{"error": join(problems), "problems": list}
	out.Send(portInvalid, msg)
	return nil
}

// check returns what is wrong with the value. A text that it reads as JSON
// is replaced by its value, if that is right.
func (n *Node) check(resolver typedvalue.PropertyResolver) ([]msgschema.Problem, error) {
	value, ok := n.property.Get(resolver)
	if !ok {
		return []msgschema.Problem{{Path: "/", Message: string(n.property.Type) + "." + n.property.Path + " does not exist"}}, nil
	}
	text, isText := "", false
	if n.parseText {
		text, isText = base.AsText(value)
	}
	if !isText {
		return n.schema.Check(value)
	}
	parsed, err := base.DecodeData([]byte(text), "json")
	if err != nil {
		return []msgschema.Problem{{Path: "/", Message: "is not valid JSON"}}, nil
	}
	problems, err := n.schema.CheckJSON([]byte(text))
	if err != nil || len(problems) > 0 {
		return problems, err
	}
	return nil, n.property.Set(resolver, parsed)
}

func join(problems []msgschema.Problem) string {
	texts := make([]string, len(problems))
	for i, p := range problems {
		texts[i] = p.String()
	}
	return strings.Join(texts, "; ")
}
