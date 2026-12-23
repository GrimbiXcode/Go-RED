// Package filein provides the "File in" node implementation (Node-RED type
// ID "file in" - reads a file into the message).
//
// Format controls how the file becomes message(s):
//   - "" (default): the whole file as raw bytes (msg.payload is []byte -
//     Node-RED's "buffer" output).
//   - "utf8": the whole file decoded as a UTF-8 string.
//   - "lines": the file split on "\n" into one message per line, each
//     carrying msg.parts grouping metadata (see internal/nodes/split for
//     the same convention). One input message becomes N output messages,
//     each sent on port 0 in order, like Split.
//
// Node-RED's "stream" format (chunked reads honoring the OS read
// buffer's high-water mark, for very large files) is not implemented -
// this reads the whole file into memory - see docs/NODE_PALETTE_PLAN.md
// for the documented scope cut. Node-RED's optional per-run "send an
// error-shaped message on read failure" (sendError) is also not
// implemented: a read failure is reported as a Go error the same way
// every other node in this codebase reports one.
package filein

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
	"github.com/google/uuid"
)

// Node holds a File-in node's configuration.
type Node struct {
	// Filename resolves to the path to read.
	Filename typedvalue.Value
	// Format is "" (raw bytes), "utf8" (string), or "lines" (one message
	// per line, with msg.parts).
	Format string
	// AllProps, in "lines" mode, clones the whole input message onto each
	// line's message instead of only topic/filename.
	AllProps bool
}

// Receive resolves Filename, reads it, and sends the file's content per
// Format on port 0 - a single message, or (in "lines" mode) one message per
// line.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	valueResolver, _ := base.Resolvers(ctx, input)
	raw, err := n.Filename.Resolve(valueResolver)
	if err != nil {
		return fmt.Errorf("filein: %w", err)
	}
	filename := toFilename(raw)
	if filename == "" {
		return nil
	}

	path, err := hostguard.File(filename)
	if err != nil {
		return fmt.Errorf("filein: read %s: %w", filename, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("filein: read %s: %w", filename, err)
	}

	switch n.Format {
	case "lines":
		n.sendLines(input, filename, data, out)
	case "utf8":
		input["filename"] = filename
		input["payload"] = string(data)
		out.Send(0, input)
	default:
		input["filename"] = filename
		input["payload"] = data
		out.Send(0, input)
	}
	return nil
}

// sendLines sends one message per line of data. With AllProps every line
// carries a copy of input (the last line gets input itself).
func (n *Node) sendLines(input registry.Msg, filename string, data []byte, out registry.Output) {
	lines := strings.Split(string(data), "\n")
	groupID := uuid.New().String()

	for i, line := range lines {
		var m registry.Msg
		if n.AllProps {
			if i == len(lines)-1 {
				m = input
			} else {
				m = registry.CloneMsg(input)
			}
		} else {
			m = registry.Msg{}
			if topic, ok := input["topic"]; ok {
				m["topic"] = topic
			}
		}
		m["filename"] = filename
		m["payload"] = line
		m["parts"] = map[string]interface{}{
			"id": groupID, "index": float64(i), "count": float64(len(lines)), "type": "string", "ch": "\n",
		}
		out.Send(0, m)
	}
}

// Start implements registry.Starter: a fixed file name that flows may not
// use shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	base.WarnFile(ctx, n.Filename)
	return nil
}

func toFilename(v interface{}) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Format {
	case "", "utf8", "lines":
		return nil
	default:
		return fmt.Errorf("filein: unsupported format %q", n.Format)
	}
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Filename = base.ParseValue(config["filename"])
	if f, ok := config["format"].(string); ok {
		n.Format = f
	}
	if ap, ok := config["allProps"].(bool); ok {
		n.AllProps = ap
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("file in", func() registry.Node {
		return &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: ""}}
	}, registry.NodeMetadata{
		ID:          "file in",
		Type:        "file in",
		Name:        "File in",
		Description: "Reads a file into msg.payload, as raw bytes, a UTF-8 string, or one message per line",
		Category:    "storage",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message that triggers the read", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "File content (single message, or one per line in lines mode)", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"filename": {
					Type:       "object",
					Default:    map[string]interface{}{"type": "str", "value": ""},
					Label:      "File name",
					Order:      1,
					Widget:     "typedInput",
					TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"},
				},
				"format": {
					Type:    "string",
					Default: "",
					Label:   "Output",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{{Value: "", Label: "Buffer (base64)"}, {Value: "utf8", Label: "Text (UTF-8)"}, {Value: "lines", Label: "One message per line"}},
				},
				"allProps": {
					Type:        "boolean",
					Default:     false,
					Label:       "Copy the whole message onto each line",
					Order:       3,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "format", Values: []string{"lines"}},
				},
			},
			Required: []string{"filename"},
		},
		Help: "**Reads a file** into `msg.payload`: as raw bytes, as text, or as one message per line.\n\n*One message per line* keeps `msg.topic` and the file name; the option adds the other properties too.\n\n" + base.FilesHelp,
		Icon: "file-input",
		Tags: []string{"storage", "file", "read"},
	})
	if err != nil {
		panic(err)
	}
}
