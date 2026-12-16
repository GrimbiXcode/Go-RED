// Package switchnode provides the Switch node implementation (Node-RED type
// ID "switch" - named switchnode here since "switch" is a Go keyword and
// can't be a package name).
//
// Switch tests one property of the message against an ordered list of
// rules and sends the message on the output port of each rule that matches
// (rule index N -> port index N, port ID "N"). Comparison
// semantics are a simplified, Go-idiomatic subset of Node-RED's JS-based
// rules: numbers compare numerically if both sides parse as one, otherwise
// as strings. The property may be a JSONata expression or an environment
// variable instead of a location, rule values take every typed-value type,
// and the "jsonata_exp" operator matches when its expression is true.
//
// The number of output ports follows len(Rules) through
// NodeMetadata.OutputsFrom (registry.OutputPortIDs); the two Outputs below
// only describe the ports for the palette.
package switchnode

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Rule is one entry in a Switch node's rule list. Value2 is only used by
// the "btwn" operator.
type Rule struct {
	Operator string
	Value    typedvalue.Value
	Value2   typedvalue.Value
}

// Node holds a Switch node's configuration.
type Node struct {
	// Property is the location under test (msg, flow, global); Expr, when
	// set, replaces it with a jsonata or env value.
	Property typedvalue.PropertyRef
	Expr     *typedvalue.Value
	Rules    []Rule
	// CheckAll, if true (the default, matching Node-RED), evaluates every
	// rule so a message can be routed to multiple outputs; if false,
	// evaluation stops at the first match.
	CheckAll bool
}

// Receive evaluates Rules against Property and sends msg on output port
// <rule index> for every match (only the first with CheckAll false).
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	valueResolver, propResolver := base.Resolvers(ctx, msg)
	var testVal interface{}
	var testExists bool
	if n.Expr != nil {
		v, err := n.Expr.Resolve(valueResolver)
		if err != nil {
			return fmt.Errorf("switch: property: %w", err)
		}
		testVal, testExists = v, v != nil
	} else {
		testVal, testExists = n.Property.Get(propResolver)
	}

	var matched []int
	for i, rule := range n.Rules {
		ok, err := evaluateRule(rule, testVal, testExists, valueResolver)
		if err != nil {
			return fmt.Errorf("switch: rule %d: %w", i, err)
		}
		if !ok {
			continue
		}
		matched = append(matched, i)
		if !n.CheckAll {
			break
		}
	}
	// Every port but the last gets its own copy; the last gets msg itself.
	for k, port := range matched {
		if k == len(matched)-1 {
			out.Send(port, msg)
		} else {
			out.Send(port, registry.CloneMsg(msg))
		}
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Property = base.ParsePropertyRef(config["property"], typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"})
	n.Expr = nil
	if t := n.Property.Type; t == typedvalue.TypeJSONata || t == typedvalue.TypeEnv {
		// Not a location: the editor stores these as {type, value}.
		v := base.ParseValue(config["property"])
		if v.Value == "" {
			v.Value = n.Property.Path
		}
		n.Expr = &v
	}

	n.CheckAll = true
	if checkAll, ok := config["checkAll"].(bool); ok {
		n.CheckAll = checkAll
	}

	n.Rules = nil
	if rawRules, ok := config["rules"].([]interface{}); ok {
		for _, rr := range rawRules {
			rm, ok := rr.(map[string]interface{})
			if !ok {
				continue
			}
			operator, _ := rm["operator"].(string)
			n.Rules = append(n.Rules, Rule{
				Operator: operator,
				Value:    base.ParseValue(rm["value"]),
				Value2:   base.ParseValue(rm["value2"]),
			})
		}
	}
	return n.Validate()
}

// valueOperators compare the property against Value; "btwn" also uses
// Value2.
var valueOperators = map[string]bool{
	"eq": true, "neq": true, "lt": true, "lte": true, "gt": true, "gte": true,
	"btwn": true, "cont": true, "regex": true, "jsonata_exp": true,
}

var plainOperators = map[string]bool{
	"true": true, "false": true, "null": true, "nnull": true, "empty": true, "nempty": true, "else": true,
}

// Validate checks the property and every rule's operator and values.
func (n *Node) Validate() error {
	if n.Expr != nil {
		if err := n.Expr.Validate(); err != nil {
			return fmt.Errorf("switch: property: %w", err)
		}
	} else if n.Property.Type == typedvalue.TypeMsg {
		if _, err := typedvalue.ParsePath(n.Property.Path); err != nil {
			return fmt.Errorf("switch: property: %w", err)
		}
	}
	for i, r := range n.Rules {
		switch {
		case plainOperators[r.Operator]:
		case valueOperators[r.Operator]:
			if r.Operator == "jsonata_exp" && r.Value.Type != typedvalue.TypeJSONata {
				return fmt.Errorf("switch: rule %d: a JSONata rule needs a jsonata value", i)
			}
			if err := r.Value.Validate(); err != nil {
				return fmt.Errorf("switch: rule %d: %w", i, err)
			}
			if r.Operator == "btwn" {
				if err := r.Value2.Validate(); err != nil {
					return fmt.Errorf("switch: rule %d: %w", i, err)
				}
			}
		default:
			return fmt.Errorf("switch: rule %d: unsupported operator %q", i, r.Operator)
		}
	}
	return nil
}

func evaluateRule(rule Rule, testVal interface{}, testExists bool, resolver typedvalue.Resolver) (bool, error) {
	switch rule.Operator {
	case "else":
		return true, nil
	case "true":
		b, ok := testVal.(bool)
		return ok && b, nil
	case "false":
		b, ok := testVal.(bool)
		return ok && !b, nil
	case "null":
		return testExists && testVal == nil, nil
	case "nnull":
		return testExists && testVal != nil, nil
	case "empty":
		return isEmpty(testVal), nil
	case "nempty":
		return !isEmpty(testVal), nil
	case "jsonata_exp":
		// The expression sees the whole message; it matches when it is true.
		v, err := rule.Value.Resolve(resolver)
		if err != nil {
			return false, err
		}
		b, ok := v.(bool)
		return ok && b, nil
	}

	// Every remaining operator compares testVal against rule.Value, which
	// requires the property to actually be present.
	if !testExists {
		return false, nil
	}

	ruleVal, err := rule.Value.Resolve(resolver)
	if err != nil {
		return false, err
	}

	switch rule.Operator {
	case "eq":
		return looseEqual(testVal, ruleVal), nil
	case "neq":
		return !looseEqual(testVal, ruleVal), nil
	case "lt":
		return compare(testVal, ruleVal) < 0, nil
	case "lte":
		return compare(testVal, ruleVal) <= 0, nil
	case "gt":
		return compare(testVal, ruleVal) > 0, nil
	case "gte":
		return compare(testVal, ruleVal) >= 0, nil
	case "btwn":
		val2, err := rule.Value2.Resolve(resolver)
		if err != nil {
			return false, err
		}
		return compare(testVal, ruleVal) >= 0 && compare(testVal, val2) <= 0, nil
	case "cont":
		return strings.Contains(base.ToString(testVal), base.ToString(ruleVal)), nil
	case "regex":
		re, err := regexp.Compile(base.ToString(ruleVal))
		if err != nil {
			return false, fmt.Errorf("invalid regex %q: %w", base.ToString(ruleVal), err)
		}
		return re.MatchString(base.ToString(testVal)), nil
	default:
		return false, fmt.Errorf("unsupported operator %q", rule.Operator)
	}
}

// compare returns -1/0/1. Both sides are compared numerically if they both
// parse as a number, otherwise lexicographically as strings.
func compare(a, b interface{}) int {
	if af, aok := base.ParseFloat(a); aok {
		if bf, bok := base.ParseFloat(b); bok {
			switch {
			case af < bf:
				return -1
			case af > bf:
				return 1
			default:
				return 0
			}
		}
	}
	return strings.Compare(base.ToString(a), base.ToString(b))
}

func looseEqual(a, b interface{}) bool {
	if af, aok := base.ParseFloat(a); aok {
		if bf, bok := base.ParseFloat(b); bok {
			return af == bf
		}
	}
	return base.ToString(a) == base.ToString(b)
}

func isEmpty(v interface{}) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case []interface{}:
		return len(t) == 0
	case map[string]interface{}:
		return len(t) == 0
	default:
		return false
	}
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("switch", func() registry.Node {
		return &Node{
			Property: typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: "payload"},
			CheckAll: true,
		}
	}, registry.NodeMetadata{
		ID:          "switch",
		Type:        "switch",
		Name:        "Switch",
		Description: "Routes a message to one or more outputs based on rules evaluated against a property",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message to test", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "0", Name: "1", Description: "Fires when rule 1 matches"},
			{ID: "1", Name: "2", Description: "Fires when rule 2 matches"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"property": {
					Type:        "object",
					Description: `Property to test, e.g. {"type":"msg","path":"payload"}`,
					Default:     map[string]interface{}{"type": "msg", "path": "payload"},
					Label:       "Property",
					Order:       1,
					Widget:      "typedInput",
					TypedInput:  &registry.TypedInputOptions{Types: []string{registry.TypedMsg, registry.TypedFlow, registry.TypedGlobal, registry.TypedJSONata, registry.TypedEnv}, Default: "msg"},
				},
				"rules": {
					Type:        "array",
					Description: `Ordered [{"operator","value","value2"}] rules; rule index N routes to output port "N"`,
					Default:     []interface{}{},
					Label:       "Rules",
					Order:       2,
					Widget:      "list",
					Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"operator": {
								Type:    "string",
								Default: "eq",
								Label:   "Operator",
								Order:   1,
								Widget:  "select",
								Options: []registry.Option{{Value: "eq", Label: "=="}, {Value: "neq", Label: "!="}, {Value: "lt", Label: "<"}, {Value: "lte", Label: "<="}, {Value: "gt", Label: ">"}, {Value: "gte", Label: ">="}, {Value: "btwn", Label: "is between"}, {Value: "cont", Label: "contains"}, {Value: "regex", Label: "matches regex"}, {Value: "true", Label: "is true"}, {Value: "false", Label: "is false"}, {Value: "null", Label: "is null"}, {Value: "nnull", Label: "is not null"}, {Value: "empty", Label: "is empty"}, {Value: "nempty", Label: "is not empty"}, {Value: "jsonata_exp", Label: "JSONata expression is true"}, {Value: "else", Label: "otherwise"}},
							},
							"value": {
								Type:        "object",
								Default:     map[string]interface{}{"type": "str", "value": ""},
								Label:       "Value",
								Order:       2,
								Widget:      "typedInput",
								TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"},
								VisibleWhen: &registry.Condition{Property: "operator", Values: []string{"eq", "neq", "lt", "lte", "gt", "gte", "btwn", "cont", "regex", "jsonata_exp"}},
							},
							"value2": {
								Type:        "object",
								Default:     map[string]interface{}{"type": "str", "value": ""},
								Label:       "and",
								Order:       3,
								Widget:      "typedInput",
								TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"},
								VisibleWhen: &registry.Condition{Property: "operator", Values: []string{"btwn"}},
							},
						},
						Required: []string{"operator"},
					},
				},
				"checkAll": {
					Type:        "boolean",
					Description: "Evaluate every rule (true) or stop at the first match (false)",
					Default:     true,
					Label:       "Check all rules",
					Order:       3,
					Widget:      "boolean",
				},
			},
		},
		Help:        "**Routes messages by rules.** Each rule owns one output port; a message is sent to the port of every rule that matches (or only the first, with *Check all rules* off). *otherwise* matches when no earlier rule did. The property can also be a JSONata expression over the message, and *JSONata expression is true* matches when the rule's expression yields `true` (e.g. `payload.temp > 20 and topic = \"kitchen\"`).",
		OutputsFrom: &registry.OutputsFrom{Property: "rules", Label: "{{operator}} {{value.value}}"},
		Icon:        "route",
		Tags:        []string{"function", "switch", "route", "condition"},
	})
	if err != nil {
		panic(err)
	}
}
