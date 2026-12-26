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
//   - "stream" (Node-RED's name): the same with pieces of ChunkSize bytes.
//
// The last two do not load the file: they read on when the flow has room for
// the next message (pieces.go). The message that triggered it is handled when
// the last piece was sent. Node-RED's optional per-run "send an error-shaped
// message on read failure" (sendError) is not implemented: a read failure is
// reported as a Go error the same way every other node in this codebase
// reports one.
package filein

import (
	"context"
	"fmt"
	"os"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Format values that send several messages.
const (
	FormatLines  = "lines"
	FormatStream = "stream"
)

const (
	defaultChunk = 64 << 10
	maxChunk     = 16 << 20
)

// Node holds a File-in node's configuration.
type Node struct {
	// Filename resolves to the path to read.
	Filename typedvalue.Value
	// Format is "" (raw bytes), "utf8" (string), FormatLines or
	// FormatStream (one message per line or piece, with msg.parts).
	Format string
	// ChunkSize is the size of the pieces in bytes with FormatStream.
	ChunkSize int
	// AllProps, with several messages, clones the whole input message onto
	// each instead of only topic/filename.
	AllProps bool

	jobs jobs
}

// Receive resolves Filename, reads it, and sends the file's content per
// Format on port 0 - a single message, or one message per line or piece, which
// Start sends if it runs.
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
	if n.Format == FormatLines || n.Format == FormatStream {
		j := job{input: input, filename: filename, path: path}
		if taken, err := n.jobs.put(ctx, j); err != nil {
			return fmt.Errorf("filein: read %s: %w", filename, err)
		} else if taken {
			return nil
		}
		// Start does not run yet, or any more: nobody may wait here.
		return n.sendPieces(ctx, j, func(msg registry.Msg) { out.Send(0, msg) })
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("filein: read %s: %w", filename, err)
	}

	input["filename"] = filename
	input["payload"] = data
	if n.Format == "utf8" {
		input["payload"] = string(data)
	}
	out.Send(0, input)
	return nil
}

// Start implements registry.Starter: a fixed file name that flows may not
// use shows on the node at once. Then it sends files in pieces.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	base.WarnFile(ctx, n.Filename)
	n.work(ctx, out)
	return nil
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	switch n.Format {
	case "", "utf8", FormatLines:
		return nil
	case FormatStream:
		if n.ChunkSize < 1 || n.ChunkSize > maxChunk {
			return fmt.Errorf("filein: a piece must have between 1 and %d bytes", maxChunk)
		}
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
	n.ChunkSize = base.Config(config).Int("chunkSize", defaultChunk)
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
		Description: "Reads a file into msg.payload, as raw bytes, a UTF-8 string, or one message per line or piece",
		Category:    "storage",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message that triggers the read", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "File content (a single message, or one per line or piece)", Required: true},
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
					Options: []registry.Option{{Value: "", Label: "Buffer"}, {Value: "utf8", Label: "Text (UTF-8)"}, {Value: FormatLines, Label: "One message per line"}, {Value: FormatStream, Label: "One message per piece"}},
				},
				"chunkSize": {
					Type:        "number",
					Default:     float64(defaultChunk),
					Min:         base.FloatPtr(1),
					Max:         base.FloatPtr(maxChunk),
					Label:       "Bytes per piece",
					Order:       3,
					Widget:      registry.WidgetNumber,
					VisibleWhen: &registry.Condition{Property: "format", Values: []string{FormatStream}},
				},
				"allProps": {
					Type:        "boolean",
					Default:     false,
					Label:       "Copy the whole message onto each",
					Order:       4,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "format", Values: []string{FormatLines, FormatStream}},
				},
			},
			Required: []string{"filename"},
		},
		Help: "**Reads a file** into `msg.payload`: as raw bytes, as text, or as one message per line or piece of a fixed size.\n\nThe last two suit large files: the node reads on only as fast as the flow handles the messages, and never has the whole file in memory. A `join` node puts them together again (`msg.parts`). What is appended while it reads does not count. Files that are asked for meanwhile come one after the other.\n\nSuch a message keeps `msg.topic` and the file name; the option adds the other properties too.\n\n" + base.FilesHelp,
		Icon: "file-input",
		Tags: []string{"storage", "file", "read"},
	})
	if err != nil {
		panic(err)
	}
}
