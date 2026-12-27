package filetransfer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/filestore"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// What a node does.
const (
	opWrite  = "write"
	opRead   = "read"
	opList   = "list"
	opMove   = "move"
	opRemove = "remove"
	opLink   = "link" // only s3
)

// Work is the "sftp" or the "s3" node.
type Work struct {
	kind      string
	place     string
	operation string
	name, to  typedvalue.Value
	format    string
	replace   bool
	options   filestore.WriteOptions
	names     patterns
	deep      bool
	most      int64
	valid     time.Duration
	timeout   time.Duration
	reporter  base.Reporter
}

// SetConfig implements registry.Node.
func (n *Work) SetConfig(config map[string]any) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s: %w", n.kind, err)
		}
	}()
	c := base.Config(config)
	n.place, n.operation, n.format = c.String("place", ""), c.String("operation", opWrite), c.String("format", asBuffer)
	n.name, n.to, n.replace = base.ParseValue(config["filename"]), base.ParseValue(config["to"]), c.Bool("replace", true)
	n.options = filestore.WriteOptions{Keep: !n.replace, Direct: !c.Bool("complete", true), ContentType: strings.TrimSpace(c.String("contentType", ""))}
	n.deep, n.most = c.Bool("deep", false), int64(c.Float("maxMB", 50)*mb)
	n.valid, n.timeout = c.Duration("validMs", time.Hour), c.Duration("timeoutMs", time.Minute)
	if config["filename"] == nil {
		n.name = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "filename"}
	}
	if n.names, err = parsePatterns(c.String("pattern", "")); err != nil {
		return err
	}
	switch {
	case n.place == "":
		return fmt.Errorf("a %s is required", configTypes[n.kind])
	case n.operation != opWrite && n.operation != opRead && n.operation != opList && n.operation != opMove && n.operation != opRemove && (n.operation != opLink || n.kind != kindS3):
		return fmt.Errorf("unknown operation %q", n.operation)
	case n.timeout <= 0 || n.most <= 0:
		return errors.New("the time limit and the size must be positive")
	case n.operation == opLink && (n.valid < time.Second || n.valid > filestore.MaxLink):
		return errors.New("a link can be valid between a second and seven days")
	}
	if err := n.name.Validate(); err != nil {
		return fmt.Errorf("the name of the file: %w", err)
	}
	if n.operation == opMove {
		if err := n.to.Validate(); err != nil {
			return fmt.Errorf("the new name: %w", err)
		}
	}
	return checkFormat(n.format, false)
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Work) ReceiveTimeout() time.Duration { return n.timeout + 5*time.Second }

// failed makes the error of a message. What is wrong with the file will not
// change, everything else somebody can repair.
func (n *Work) failed(err error) error {
	err = fmt.Errorf("%s: %w", n.kind, err)
	for _, fault := range []error{filestore.ErrName, filestore.ErrExists, filestore.ErrTooLarge, filestore.ErrNotFound} {
		if errors.Is(err, fault) {
			return registry.Permanent(err)
		}
	}
	return err
}

func (n *Work) path(ctx context.Context, v typedvalue.Value, msg registry.Msg) (string, error) {
	valueOf, _ := base.Resolvers(ctx, msg)
	raw, err := v.Resolve(valueOf)
	if err != nil {
		return "", err
	}
	if raw == nil {
		return "", nil
	}
	return strings.TrimSpace(base.ToString(raw)), nil
}

// Receive implements registry.InputNode.
func (n *Work) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	p, rt, err := find(ctx, n.kind, n.place)
	if err != nil {
		return n.failed(err)
	}
	store, err := p.files()
	if err != nil {
		return n.failed(err)
	}
	name, err := n.path(ctx, n.name, msg)
	if err != nil {
		return registry.Permanent(n.failed(fmt.Errorf("the name of the file: %w", err)))
	}
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	done, err := n.do(limited, ctx, store, name, msg)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("not finished after %s: %w", n.timeout, context.DeadlineExceeded)
	}
	n.reporter.Report(rt, done, err, short(err))
	if err != nil {
		if name != "" {
			err = fmt.Errorf("%s: %w", name, err)
		}
		return n.failed(err)
	}
	out.Send(0, msg)
	return nil
}

// do does the work and changes msg. It returns what the status says.
func (n *Work) do(ctx, whole context.Context, store filestore.Store, name string, msg registry.Msg) (string, error) {
	switch n.operation {
	case opWrite:
		data, err := encode(msg["payload"], n.format)
		if err != nil {
			return "", registry.Permanent(err)
		}
		if err := store.Write(ctx, name, data, n.options); err != nil {
			return "", err
		}
		msg["filename"] = name
		return "written", nil
	case opRead:
		data, err := store.Read(ctx, name, n.most)
		if err != nil {
			return "", err
		}
		msg["filename"] = name
		msg["payload"], err = decode(data, n.format)
		return "read", err
	case opList:
		files, err := store.List(ctx, name, n.deep)
		if err != nil {
			return "", err
		}
		list := []any{}
		for _, f := range files {
			if n.names.match(f.Name()) {
				list = append(list, map[string]any{"filename": f.Path, "file": f.Name(), "size": float64(f.Size), "modified": float64(f.Modified.UnixMilli()), "folder": f.Folder})
			}
		}
		msg["payload"] = list
		return fmt.Sprintf("%d files", len(list)), nil
	case opMove:
		to, err := n.path(whole, n.to, msg)
		if err != nil {
			return "", registry.Permanent(fmt.Errorf("the new name: %w", err))
		}
		if err := store.Move(ctx, name, to, !n.replace); err != nil {
			return "", err
		}
		msg["filename"] = to
		return "moved", nil
	case opRemove:
		if err := store.Remove(ctx, name); err != nil && !errors.Is(err, filestore.ErrNotFound) {
			return "", err
		}
		return "removed", nil
	default:
		link, err := store.(*filestore.S3).Link(name, n.valid, time.Now())
		if err != nil {
			return "", err
		}
		msg["payload"] = link
		return "link made", nil
	}
}

// Start implements registry.Starter.
func (n *Work) Start(ctx context.Context, _ registry.Output) error {
	p, _, err := find(ctx, n.kind, n.place)
	if err != nil {
		return n.failed(err)
	}
	base.WarnTarget(ctx, p.target())
	return nil
}
