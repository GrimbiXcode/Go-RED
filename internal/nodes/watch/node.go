// Package watch provides the Watch node implementation - a source node
// (registry.Starter, no input port) that sends a message whenever one of
// its configured files or directories changes.
//
// Built on fsnotify (inotify/kqueue/ReadDirectoryChangesW under the hood)
// rather than Node-RED's node-watch, so event names differ: this node
// reports fsnotify's own Op string ("create"/"write"/"remove"/"rename"/
// "chmod", lowercased) instead of node-watch's coarser "update"/"remove".
//
// Recursive watching is a one-time directory walk at Start: every
// subdirectory that exists when the node starts is watched, but a
// subdirectory created later is not automatically picked up (fsnotify has
// no native recursive mode, unlike node-watch - adding one would mean
// watching fsnotify's own Create events for new directories and calling
// Add on them, which is deferred as a documented scope cut; see
// docs/NODE_PALETTE_PLAN.md). Device/socket/FIFO file-type detection
// (Node-RED reports "blockdevice"/"characterdevice"/"socket"/"fifo") is
// also not implemented, since os.FileInfo exposes no portable way to tell
// them apart from a regular file; this node only distinguishes "file" and
// "directory".
package watch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/fsnotify/fsnotify"
)

// Node holds a Watch node's configuration.
type Node struct {
	// Files is the list of file/directory paths to watch.
	Files []string
	// Recursive watches every subdirectory found under a directory in
	// Files at Start time (see package doc for the scope cut on
	// directories created afterward).
	Recursive bool
}

// Start watches Files (and, if Recursive, their subdirectories as they
// exist at call time) until ctx is cancelled, sending one message per
// filesystem event on port 0. Watcher errors are reported through the
// runtime (node.error) without stopping the node.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("watch: %w", err)
	}
	defer watcher.Close()

	topic := n.topic()
	for _, f := range n.Files {
		if f == "" {
			continue
		}
		path, err := hostguard.File(f)
		if err != nil {
			return fmt.Errorf("watch: %s: %w", f, err)
		}
		if err := addWatch(watcher, path, n.Recursive); err != nil {
			return fmt.Errorf("watch: %w", err)
		}
	}

	rt, _ := base.Runtime(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			_ = registry.SendWait(ctx, out, 0, eventMessage(event, topic))
		case err, ok := <-watcher.Errors:
			if !ok {
				return nil
			}
			rt.Error(fmt.Errorf("watch: %w", err), nil)
		}
	}
}

func addWatch(watcher *fsnotify.Watcher, path string, recursive bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || !recursive {
		return watcher.Add(path)
	}
	return filepath.Walk(path, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return watcher.Add(p)
		}
		return nil
	})
}

func eventMessage(event fsnotify.Event, topic string) registry.Msg {
	msg := registry.Msg{
		"payload":  event.Name,
		"topic":    topic,
		"file":     filepath.Base(event.Name),
		"filename": event.Name,
		"event":    strings.ToLower(event.Op.String()),
	}
	if stat, err := os.Stat(event.Name); err == nil {
		if stat.IsDir() {
			msg["type"] = "directory"
		} else {
			msg["type"] = "file"
			msg["size"] = float64(stat.Size())
		}
	} else {
		msg["type"] = "n/a"
	}
	return msg
}

func (n *Node) topic() string {
	if len(n.Files) == 1 {
		return n.Files[0]
	}
	return strings.Join(n.Files, ",")
}

// Validate checks the configuration.
func (n *Node) Validate() error {
	if len(n.Files) == 0 {
		return fmt.Errorf("watch: at least one file or directory is required")
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	n.Files = nil
	if f, ok := config["files"].(string); ok {
		for _, part := range strings.Split(f, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				n.Files = append(n.Files, part)
			}
		}
	}
	if r, ok := config["recursive"].(bool); ok {
		n.Recursive = r
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("watch", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "watch",
		Type:        "watch",
		Name:        "Watch",
		Description: "Emits a message whenever a watched file or directory changes",
		Category:    "storage",
		Inputs:      []registry.Port{},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "One message per filesystem change event", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"files": {
					Type:        "string",
					Default:     "",
					Label:       "Files or directories",
					Placeholder: "/var/log/app, /etc/app.conf",
					Order:       1,
					Widget:      "text",
				},
				"recursive": {
					Type:        "boolean",
					Default:     false,
					Label:       "Include subdirectories",
					Order:       2,
					Widget:      "boolean",
					Description: "Folders created later are not watched",
				},
			},
			Required: []string{"files"},
		},
		Help: "**Watches files or directories** and emits a message for every change, with `msg.payload` set to the changed path and `msg.event` to the kind of change.\n\nA new file is reported twice: with the event `create`, when it is still empty, and with `write`. To read it, wait for `write`; a large file can come in several of them.\n\nSeveral paths are separated by commas. Subfolders that are created later are not watched.\n\n" + base.FilesHelp,
		Icon: "eye",
		Tags: []string{"storage", "watch", "file", "inotify"},
	})
	if err != nil {
		panic(err)
	}
}
