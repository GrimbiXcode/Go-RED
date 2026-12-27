// Package watch provides the Watch node implementation - a source node
// (registry.Starter, no input port) that sends a message whenever one of
// its configured files or directories changes.
//
// Built on fsnotify (inotify/kqueue/ReadDirectoryChangesW under the hood)
// rather than Node-RED's node-watch, so event names differ: this node
// reports fsnotify's own Op string ("create"/"write"/"remove"/"rename"/
// "chmod", lowercased) instead of node-watch's coarser "update"/"remove".
//
// fsnotify has no recursive mode: with Recursive the node watches every
// subfolder on its own and adds and drops them as they come and go. What
// is in a new folder already is reported, too, since it was made before
// anybody could watch. Links to folders are not followed.
//
// Device/socket/FIFO file-type detection
// (Node-RED reports "blockdevice"/"characterdevice"/"socket"/"fifo") is
// also not implemented, since os.FileInfo exposes no portable way to tell
// them apart from a regular file; this node only distinguishes "file" and
// "directory".
package watch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	// Files, also those that are made later.
	Recursive bool
}

// Start watches Files (and, if Recursive, their subdirectories) until ctx is cancelled, sending one message per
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
	known := reported{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if known.seen(event) {
				continue
			}
			_ = registry.SendWait(ctx, out, 0, eventMessage(event, topic))
			if !n.Recursive {
				continue
			}
			if event.Has(fsnotify.Rename) || event.Has(fsnotify.Remove) {
				dropWatch(watcher, event.Name)
			}
			if event.Has(fsnotify.Create) {
				found, err := addFolder(watcher, event.Name)
				if err != nil {
					rt.Error(fmt.Errorf("watch: %s: %w", event.Name, err), nil)
				}
				for _, e := range found {
					known.add(e.Name)
					_ = registry.SendWait(ctx, out, 0, eventMessage(e, topic))
				}
			}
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
	return filepath.WalkDir(path, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			err = watcher.Add(p)
		}
		if p != path && errors.Is(err, fs.ErrNotExist) {
			return nil // gone meanwhile
		}
		return err
	})
}

// addFolder watches a new folder and those in it, and returns what is in
// them as if it had just been made. Anything else it leaves alone.
func addFolder(watcher *fsnotify.Watcher, path string) (found []fsnotify.Event, err error) {
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return nil, nil // a file, or gone already
	}
	err = filepath.WalkDir(path, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			err = watcher.Add(p) // before looking into it, so nothing is missed
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if p == path {
			return nil
		}
		found = append(found, fsnotify.Event{Name: p, Op: fsnotify.Create})
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			found = append(found, fsnotify.Event{Name: p, Op: fsnotify.Write})
		}
		return nil
	})
	return found, err
}

// dropWatch stops watching a folder that is gone or has another name now,
// and those in it. Under its new name it is a new folder.
func dropWatch(watcher *fsnotify.Watcher, path string) {
	for _, p := range watcher.WatchList() {
		if p == path || strings.HasPrefix(p, path+string(filepath.Separator)) {
			_ = watcher.Remove(p)
		}
	}
}

// reported holds what addFolder found, whose creation can be reported by
// the system as well.
type reported map[string]time.Time

const reportedFor = 5 * time.Second

func (r reported) add(path string) {
	now := time.Now()
	for p, at := range r {
		if now.Sub(at) > reportedFor {
			delete(r, p)
		}
	}
	r[path] = now
}

func (r reported) seen(event fsnotify.Event) bool {
	at, ok := r[event.Name]
	if !ok || event.Op != fsnotify.Create {
		return false
	}
	delete(r, event.Name)
	return time.Since(at) <= reportedFor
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
					Type:    "boolean",
					Default: false,
					Label:   "Include subdirectories",
					Order:   2,
					Widget:  "boolean",
				},
			},
			Required: []string{"files"},
		},
		Help: "**Watches files or directories** and emits a message for every change, with `msg.payload` set to the changed path and `msg.event` to the kind of change.\n\nA new file is reported twice: with the event `create`, when it is still empty, and with `write`. To read it, wait for `write`; a large file can come in several of them.\n\nSeveral paths are separated by commas. With subdirectories, folders that are created later are watched, too, and what is in them already is reported. Links to folders are not followed.\n\n" + base.FilesHelp,
		Icon: "eye",
		Tags: []string{"storage", "watch", "file", "inotify"},
	})
	if err != nil {
		panic(err)
	}
}
