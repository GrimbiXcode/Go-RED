package validate

import "github.com/GrimbiXcode/Go-RED/internal/registry"

const help = "**Lets only messages through that look as they should.** The value is checked against a [JSON schema](https://json-schema.org/learn/getting-started-step-by-step). What fits goes to the first output unchanged, everything else to the second one.\n\n" +
	"A machine that must send its name and a temperature up to 150:\n\n" +
	"```json\n{\n  \"type\": \"object\",\n  \"required\": [\"machine\", \"temperature\"],\n  \"properties\": {\n    \"machine\": { \"type\": \"string\", \"minLength\": 1 },\n    \"temperature\": { \"type\": \"number\", \"maximum\": 150 }\n  }\n}\n```\n\n" +
	"Properties the schema does not name are allowed, unless it says `\"additionalProperties\": false`. Those that must be there belong in `required`.\n\n" +
	"**What is wrong** is in `msg.validation` at the second output: `error` as one text, and `problems` with `path` and `message`, ten at most. If nothing is connected there, the node reports an error instead: a `catch` node gets it, or the flow keeps the message under *Failed messages*.\n\n" +
	"**Text.** Turn on *Read text as JSON* if the value is JSON that nobody has parsed yet. It is an object at the first output then. Text that is no JSON goes to the second one.\n\n" +
	"Times count as texts in the form of `date-time`. A buffer is never valid; take it apart with `buffer parser` first. `$ref` can only refer to the schema itself."

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("validate", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "validate",
		Type:        "validate",
		Name:        "Validate",
		Description: "Checks messages against a JSON schema",
		Category:    "function",
		Icon:        "shield-check",
		Tags:        []string{"function", "json", "schema", "check"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message", Required: true}},
		Outputs: []registry.Port{
			{ID: "output", Name: "Valid", Description: "The message, if its value fits", Required: true},
			{ID: "invalid", Name: "Invalid", Description: "Other messages; msg.validation says what is wrong"},
		},
		ConfigSchema: registry.Schema{
			Required: []string{"schema"},
			Properties: map[string]registry.Property{
				"property": {Type: "object", Default: map[string]any{"type": "msg", "path": "payload"}, Label: "Value", Order: 1, Widget: registry.WidgetTypedInput,
					TypedInput: &registry.TypedInputOptions{Types: registry.PropertyRefTypes, Default: "msg"}},
				"schema": {Type: "string", Default: "", Label: "JSON schema", Order: 2, Widget: registry.WidgetCode, Language: "json",
					Description: "What the value must look like, example in Help"},
				"parseText": {Type: "boolean", Default: false, Label: "Read text as JSON", Order: 3, Widget: registry.WidgetBoolean,
					Description: "For a value that is still JSON text"},
			},
		},
		Help: help,
	})
	if err != nil {
		panic(err)
	}
}
