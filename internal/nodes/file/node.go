// Package file provides the File node implementation (Node-RED's "file"
// node - writes, appends to, or deletes a file).
//
// Filename is a typedvalue.Value, matching Node-RED's typed-input widget
// for this field: a fixed string (the common case), or resolved per
// message from msg/flow/global/env. It is never taken from msg.payload
// itself, only from the configured value/path - so a flow author who
// wants a message-driven filename must say so explicitly at deploy time,
// the same opt-in Node-RED itself requires.
//
// Appending can rotate the file by its size or every day, see rotate.go.
//
// The engine may call Receive concurrently for one node instance, and several
// nodes may write to one file, so writes are serialized with a lock per path to
// avoid interleaving two messages' bytes. Unlike Node-RED, which keeps a single fs.WriteStream open
// across messages for "append" mode with a static filename (an
// optimization), this implementation reopens the file for every message;
// simpler, and the actual bytes on disk end up identical.
package file

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Node holds a File node's configuration.
type Node struct {
	// Filename resolves to the path to write/delete. Default: a fixed
	// empty string, which is a configuration error (see Validate).
	Filename typedvalue.Value
	// Action is "append" (default), "overwrite", or "delete".
	Action string
	// AppendNewline appends "\n" after the written payload (append/overwrite
	// only, and only when the payload isn't already raw bytes).
	AppendNewline bool
	// CreateDir creates the file's parent directory (and any missing
	// ancestors) before writing, if it doesn't already exist.
	CreateDir bool
	// Encoding is "utf8" (default: payload is written as its natural byte
	// representation) or "base64" (payload must be a base64 string,
	// decoded before writing - for binary content that arrived as text).
	Encoding string
	// RotateBytes starts a new file before one that is appended to becomes
	// larger; 0 means no limit. RotateDaily does with the first message of a
	// day (local time). Keep is how many old files stay.
	RotateBytes int64
	RotateDaily bool
	Keep        int
}

// Receive resolves Filename, then appends to, overwrites, or deletes that
// file per Action. It sends on port 0 only after a successful operation; a
// missing filename or (for append/overwrite) a missing msg.payload sends
// nothing rather than failing the node.
func (n *Node) Receive(ctx context.Context, input registry.Msg, out registry.Output) error {
	valueResolver, _ := base.Resolvers(ctx, input)
	raw, err := n.Filename.Resolve(valueResolver)
	if err != nil {
		return fmt.Errorf("file: %w", err)
	}
	filename := toFilename(raw)
	if filename == "" {
		return nil
	}

	path, err := hostguard.File(filename)
	if err != nil {
		return fmt.Errorf("file: %s: %w", filename, err)
	}

	lock := lockOf(path)
	lock.Lock()
	defer lock.Unlock()

	if n.Action == "delete" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("file: delete %s: %w", filename, err)
		}
		input["filename"] = filename
		out.Send(0, input)
		return nil
	}

	payload, hasPayload := input["payload"]
	if !hasPayload {
		return nil
	}

	data, err := n.payloadToBytes(payload)
	if err != nil {
		return fmt.Errorf("file: %w", err)
	}
	if n.AppendNewline {
		data = append(data, '\n')
	}

	if n.CreateDir {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("file: create directory for %s: %w", filename, err)
		}
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if n.Action == "overwrite" {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	} else if err := n.rotate(filename, path, len(data), time.Now()); err != nil {
		return fmt.Errorf("file: rotate %s: %w", filename, err)
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return fmt.Errorf("file: open %s: %w", filename, err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("file: write %s: %w", filename, writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("file: close %s: %w", filename, closeErr)
	}

	input["filename"] = filename
	out.Send(0, input)
	return nil
}

// Start implements registry.Starter: a fixed file name that flows may not
// use shows on the node at once.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	base.WarnFile(ctx, n.Filename)
	return nil
}

// payloadToBytes converts msg.payload into the bytes to write. Objects and
// arrays are JSON-encoded, numbers/bools are stringified, matching
// Node-RED; a string is decoded from base64 first if Encoding is set to
// "base64".
func (n *Node) payloadToBytes(payload interface{}) ([]byte, error) {
	switch v := payload.(type) {
	case []byte:
		return v, nil
	case string:
		if n.Encoding == "base64" {
			decoded, err := base64.StdEncoding.DecodeString(v)
			if err != nil {
				return nil, fmt.Errorf("payload is not valid base64: %w", err)
			}
			return decoded, nil
		}
		return []byte(v), nil
	case bool, float64, int, int64:
		return []byte(fmt.Sprint(v)), nil
	case nil:
		return nil, fmt.Errorf("payload is nil")
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("payload cannot be encoded: %w", err)
		}
		return encoded, nil
	}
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
	switch n.Action {
	case "append", "overwrite", "delete":
	default:
		return fmt.Errorf("file: unsupported action %q", n.Action)
	}
	switch n.Encoding {
	case "", "utf8", "base64":
	default:
		return fmt.Errorf("file: unsupported encoding %q", n.Encoding)
	}
	if n.RotateBytes < 0 {
		return fmt.Errorf("file: the largest size must not be negative")
	}
	if (n.RotateBytes > 0 || n.RotateDaily) && (n.Keep < 1 || n.Keep > maxKeep) {
		return fmt.Errorf("file: between 1 and %d old files can be kept", maxKeep)
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Filename = base.ParseValue(config["filename"])
	n.Action = "append"
	if a, ok := config["action"].(string); ok && a != "" {
		n.Action = a
	}
	if an, ok := config["appendNewline"].(bool); ok {
		n.AppendNewline = an
	}
	if cd, ok := config["createDir"].(bool); ok {
		n.CreateDir = cd
	}
	n.Encoding = "utf8"
	if e, ok := config["encoding"].(string); ok && e != "" {
		n.Encoding = e
	}
	c := base.Config(config)
	n.RotateBytes = int64(c.Float("rotateMB", 0) * 1e6)
	n.RotateDaily = c.Bool("rotateDaily", false)
	n.Keep = c.Int("keep", defaultKeep)
	return n.Validate()
}

var appending = &registry.Condition{Property: "action", Values: []string{"append"}}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("file", func() registry.Node {
		return &Node{Filename: typedvalue.Value{Type: typedvalue.TypeString, Value: ""}, Action: "append", Encoding: "utf8"}
	}, registry.NodeMetadata{
		ID:          "file",
		Type:        "file",
		Name:        "File",
		Description: "Writes, appends to, or deletes a file using msg.payload as the content",
		Category:    "storage",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message with the content to write", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after a successful write/delete, filename set", Required: true},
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
				"action": {
					Type:    "string",
					Default: "append",
					Label:   "Action",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{{Value: "append", Label: "Append to file"}, {Value: "overwrite", Label: "Overwrite file"}, {Value: "delete", Label: "Delete file"}},
				},
				"appendNewline": {
					Type:        "boolean",
					Default:     false,
					Label:       "Append newline",
					Order:       3,
					Widget:      "boolean",
					VisibleWhen: appending,
				},
				"createDir": {
					Type:        "boolean",
					Default:     false,
					Label:       "Create directory if missing",
					Order:       4,
					Widget:      "boolean",
					VisibleWhen: &registry.Condition{Property: "action", Values: []string{"append", "overwrite"}},
				},
				"encoding": {
					Type:        "string",
					Default:     "utf8",
					Label:       "Encoding",
					Order:       5,
					Widget:      "select",
					Options:     []registry.Option{{Value: "utf8", Label: "UTF-8 text"}, {Value: "base64", Label: "Base64"}},
					VisibleWhen: &registry.Condition{Property: "action", Values: []string{"append", "overwrite"}},
				},
				"rotateMB": {
					Type:        "number",
					Default:     0.0,
					Min:         base.FloatPtr(0),
					Label:       "Largest size in MB",
					Group:       "Rotation",
					Order:       6,
					Widget:      registry.WidgetNumber,
					VisibleWhen: appending,
					Description: "Then a new file begins. 0 means no limit",
				},
				"rotateDaily": {
					Type:        "boolean",
					Default:     false,
					Label:       "A new file every day",
					Group:       "Rotation",
					Order:       7,
					Widget:      registry.WidgetBoolean,
					VisibleWhen: appending,
				},
				"keep": {
					Type:        "number",
					Default:     float64(defaultKeep),
					Min:         base.FloatPtr(1),
					Max:         base.FloatPtr(maxKeep),
					Label:       "Old files to keep",
					Group:       "Rotation",
					Order:       8,
					Widget:      registry.WidgetNumber,
					VisibleWhen: appending,
				},
			},
			Required: []string{"filename", "action"},
		},
		Help: "**Writes `msg.payload` to a file**, appending or overwriting, or deletes the file. The file name can come from the message.\n\n*Base64* decodes the payload, a Base64 string, before writing.\n\n**Rotation** keeps a file that is appended to from growing for ever: before it exceeds the largest size, or with the first message of a day, `log.txt` becomes `log.txt.1`, the former `log.txt.1` becomes `log.txt.2`, and so on. The oldest is deleted once there are more than you keep. A message is never split. If only single files are released to flows, the numbered ones have to be, too.\n\n" + base.FilesHelp,
		Icon: "save",
		Tags: []string{"storage", "file", "write"},
	})
	if err != nil {
		panic(err)
	}
}
