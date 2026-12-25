// Package execnode provides the Exec node implementation (Node-RED type ID
// "exec" - named execnode here to avoid shadowing the imported stdlib
// os/exec package within this file).
//
// # Security
//
// This node runs an external command with the same OS privileges as the
// Go-RED process. Anyone able to deploy a flow that uses it can therefore
// run arbitrary commands on the host - this is inherent to the feature
// (Node-RED's own exec node has the identical property) and cannot be
// fully engineered away, only its sharpest edges blunted:
//
//   - Command is fixed at deploy time via node configuration and is never
//     read from the message; a compromised or malicious upstream node in
//     the same flow cannot redirect execution to a different binary.
//   - Arguments are always passed as a Go argv slice via
//     exec.CommandContext(ctx, Command, args...), never through a shell
//     (no "sh -c", unlike Node-RED's default useSpawn=false mode). Nothing
//     in Args or in msg.payload (if AppendPayload is set) is ever
//     interpreted for shell metacharacters (;, |, $(), backticks, ...),
//     because there is no shell in the path at all.
//   - Every run is bounded by TimeoutMs and by a fixed cap on captured
//     stdout/stderr bytes, so a runaway or wedged command can't hang a
//     node indefinitely or exhaust memory.
//   - Only commands the administrator releases run (hostguard.Policy, the
//     server's flows.commands setting) - none on a fresh Go-RED - and they
//     see only the environment variables released to flows. What a released
//     command can do with the arguments a flow gives it is up to the command.
package execnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// maxOutputBytes caps how much of stdout/stderr is captured per run.
const maxOutputBytes = 1 << 20 // 1 MiB

// waitDelay bounds how long Receive waits for the command's output pipes to
// close after the process itself has been killed (exec.Cmd.WaitDelay).
const waitDelay = 5 * time.Second

// Node holds an Exec node's configuration.
type Node struct {
	// Command is the executable name or path. Fixed at deploy time - never
	// taken from the message. Required.
	Command string
	// Args are fixed extra arguments, in order, before any AppendPayload
	// arguments.
	Args []string
	// AppendPayload, if true, appends msg.payload - which must be a string
	// or an array of strings - as trailing argv entries.
	AppendPayload bool
	// TimeoutMs bounds how long the command may run.
	TimeoutMs int64
}

// Receive implements registry.InputNode: it runs Command with Args (+
// msg.payload if AppendPayload) and sends msg on port 0 with payload set to
// captured stdout, "stderr" set to captured stderr, and "exitCode" set to
// the process's exit code. Cancelling ctx kills the command.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	output, err := n.run(ctx, msg)
	if err != nil {
		return err
	}
	out.Send(0, output)
	return nil
}

// Start implements registry.Starter: it shows on the node when the server
// does not release the command. The flow still starts.
func (n *Node) Start(ctx context.Context, _ registry.Output) error {
	if rt, ok := base.Runtime(ctx); ok {
		if _, err := hostguard.Command(n.Command); err != nil {
			rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "not released on the server"})
		}
	}
	return nil
}

func (n *Node) timeout() time.Duration {
	if n.TimeoutMs <= 0 {
		return 30 * time.Second
	}
	return time.Duration(n.TimeoutMs) * time.Millisecond
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout() + waitDelay + time.Second }

// run executes the command for msg and returns msg with the results.
func (n *Node) run(parent context.Context, msg registry.Msg) (registry.Msg, error) {
	if n.Command == "" {
		return nil, fmt.Errorf("exec: no command configured")
	}
	path, err := hostguard.Command(n.Command)
	if err != nil {
		return nil, fmt.Errorf("exec: %s: %w", n.Command, err)
	}

	args := append([]string(nil), n.Args...)
	if n.AppendPayload {
		extra, err := payloadArgs(msg["payload"])
		if err != nil {
			return nil, fmt.Errorf("exec: %w", err)
		}
		args = append(args, extra...)
	}

	timeout := n.timeout()
	execCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// exec.CommandContext + a separate argv slice is OS-level argument
	// passing, not shell parsing - see the security note in the package
	// doc for why this matters.
	cmd := exec.CommandContext(execCtx, path, args...)
	cmd.Args[0] = n.Command // BusyBox goes by the name it is called with
	cmd.Env = hostguard.CommandEnviron()
	// After the context kills the process, Run still waits for the
	// stdout/stderr pipes to close - which a grandchild that inherited them
	// could hold open forever. WaitDelay bounds that wait.
	cmd.WaitDelay = waitDelay

	var stdout, stderr limitedBuffer
	stdout.max = maxOutputBytes
	stderr.max = maxOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Start()
	if runErr == nil {
		registry.AllowNext(parent) // commands start in order and run side by side
		runErr = cmd.Wait()
	}

	if runErr != nil && execCtx.Err() != nil {
		if perr := parent.Err(); perr != nil {
			// The per-message context ended first (undeploy or the
			// engine's node timeout), not this node's own TimeoutMs.
			return nil, fmt.Errorf("exec: %w", perr)
		}
		return nil, fmt.Errorf("exec: command timed out after %s", timeout)
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, fmt.Errorf("exec: %w", runErr)
		}
	}

	if msg == nil {
		msg = registry.Msg{}
	}
	msg["payload"] = base.TextOrBuffer(stdout.Bytes())
	msg["stderr"] = base.TextOrBuffer(stderr.Bytes())
	msg["exitCode"] = float64(exitCode)
	return msg, nil
}

// payloadArgs converts msg.payload into extra argv entries: a bare string
// becomes one argument, an array of strings becomes one argument each.
// Anything else is rejected rather than silently stringified, since a
// caller opting into AppendPayload should get a clear error if upstream
// data isn't in the expected shape.
func payloadArgs(payload interface{}) ([]string, error) {
	switch v := payload.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{v}, nil
	case []interface{}:
		args := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("payload array must contain only strings to append as arguments, got %T", item)
			}
			args = append(args, s)
		}
		return args, nil
	default:
		return nil, fmt.Errorf("payload must be a string or array of strings to append as arguments, got %T", payload)
	}
}

// limitedBuffer is an io.Writer that stops accumulating past max bytes
// (silently discarding the rest) rather than growing unbounded for a
// runaway command.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	remaining := w.max - w.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		w.buf.Write(p[:remaining])
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

func (w *limitedBuffer) Bytes() []byte { return w.buf.Bytes() }

// Validate checks the configuration.
func (n *Node) Validate() error {
	if n.Command == "" {
		return fmt.Errorf("exec: command is required")
	}
	if n.TimeoutMs < 0 {
		return fmt.Errorf("exec: timeoutMs cannot be negative")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	if c, ok := config["command"].(string); ok {
		n.Command = c
	}
	n.Args = nil
	if raw, ok := config["args"].([]interface{}); ok {
		for _, v := range raw {
			if s, ok := v.(string); ok {
				n.Args = append(n.Args, s)
			}
		}
	}
	if ap, ok := config["appendPayload"].(bool); ok {
		n.AppendPayload = ap
	}
	n.TimeoutMs = 30000
	if tm, ok := config["timeoutMs"].(float64); ok {
		n.TimeoutMs = int64(tm)
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("exec", func() registry.Node {
		return &Node{TimeoutMs: 30000}
	}, registry.NodeMetadata{
		ID:          "exec",
		Type:        "exec",
		Name:        "Exec",
		Description: "Runs a system command that the server releases",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message that triggers the command", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "payload=stdout, stderr=stderr, exitCode=exit code", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"command": {
					Type:        "string",
					Default:     "",
					Label:       "Command",
					Placeholder: "/usr/bin/uptime",
					Order:       1,
					Widget:      "text",
				},
				"args": {
					Type:    "array",
					Default: []interface{}{},
					Label:   "Arguments",
					Order:   2,
					Widget:  "stringList",
				},
				"appendPayload": {
					Type:    "boolean",
					Default: false,
					Label:   "Append msg.payload as extra argument",
					Order:   3,
					Widget:  "boolean",
				},
				"timeoutMs": {
					Type:    "number",
					Default: float64(30000),
					Min:     base.FloatPtr(0),
					Label:   "Timeout",
					Order:   4,
					Widget:  "duration",
					Unit:    "ms",
				},
			},
			Required: []string{"command"},
		},
		Help: "**Runs a system command** and emits its output: `msg.payload` is stdout, `msg.stderr` and `msg.exitCode` carry stderr and the exit code. Output that is no text comes as a buffer.\n\nThe command is never taken from the message and runs without a shell; every argument is passed as it is. *Append msg.payload* takes a string or an array of strings. Only commands that the server releases run (setting `flows.commands`), and they see only the environment variables released to flows.",
		Icon: "terminal",
		Tags: []string{"function", "exec", "command", "shell"},
	})
	if err != nil {
		panic(err)
	}
}
