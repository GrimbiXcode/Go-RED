package filetransfer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/filestore"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What happens to a file that is handled.
const (
	thenRemove = "remove"
	thenMove   = "move"
	thenKeep   = "keep"
)

// When a file is handled.
const (
	confirmNext  = "next"
	confirmNodes = "nodes"
)

const (
	keyToken = "_file"
	stateKey = "files"
	maxPause = 5 * time.Minute
	// stopWait is how long a stop waits for the file under way, finishWait
	// how long for its end on the server.
	stopWait   = 2 * time.Second
	finishWait = 2 * time.Second
)

// version is how a file looked; one that looks different is a new file.
type version struct {
	Size     int64 `json:"s"`
	Modified int64 `json:"m"` // in seconds, more not every server says
}

func versionOf(f filestore.File) version { return version{f.Size, f.Modified.Unix()} }

// trouble is a file that failed.
type trouble struct {
	version
	attempts int
	next     time.Time
}

// Incoming is the "sftp in" or the "s3 in" node.
type Incoming struct {
	kind       string
	place      string
	folder     string
	names      patterns
	deep       bool
	every      time.Duration
	settle     bool
	format     string
	most       int64
	then       string
	doneFolder string
	badFolder  string
	confirm    string
	nodes      []string
	attempts   int
	timeout    time.Duration
	keep       string // context store
	reporter   base.Reporter

	rt     *registry.NodeRuntime
	number atomic.Int64
	marked chan mark

	// Only for the loop. handled are files that the flow is through with and
	// that are still there, before is the last look.
	handled map[string]version
	before  map[string]version
	failing map[string]trouble
	changed bool
}

// mark is what became of a file with confirmNodes.
type mark struct {
	number int64
	err    error
}

// SetConfig implements registry.Node.
func (n *Incoming) SetConfig(config map[string]any) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s in: %w", n.kind, err)
		}
	}()
	c := base.Config(config)
	trimmed := func(key string) string { return strings.TrimSpace(c.String(key, "")) }
	n.place, n.folder, n.deep = c.String("place", ""), trimmed("folder"), c.Bool("deep", false)
	n.every, n.settle = c.Duration("everyMs", 30*time.Second), n.kind == kindSFTP && c.Bool("settle", true)
	n.format, n.most = c.String("format", asBuffer), int64(c.Float("maxMB", 50)*mb)
	n.then, n.doneFolder, n.badFolder = c.String("then", thenMove), trimmed("doneFolder"), trimmed("failedFolder")
	n.confirm, n.nodes = c.String("confirm", confirmNext), base.TrimmedList(c.StringSlice("nodes"))
	n.attempts, n.timeout, n.keep = c.Int("attempts", 5), c.Duration("timeoutMs", 5*time.Minute), trimmed("store")
	if n.names, err = parsePatterns(c.String("pattern", "")); err != nil {
		return err
	}
	switch {
	case n.place == "":
		return fmt.Errorf("a %s is required", configTypes[n.kind])
	case n.every < time.Second || n.timeout <= 0 || n.most <= 0:
		return errors.New("the time between two looks must be a second at least, the time limit and the size positive")
	case n.then != thenRemove && n.then != thenMove && n.then != thenKeep:
		return fmt.Errorf("unknown end %q for a file", n.then)
	case n.then == thenMove && n.doneFolder == "":
		return errors.New("the folder for the files that are done is required")
	case n.confirm != confirmNext && n.confirm != confirmNodes:
		return fmt.Errorf("unknown confirmation %q", n.confirm)
	case n.confirm == confirmNodes && len(n.nodes) == 0:
		return errors.New("choose the nodes that confirm a file")
	case n.attempts < 0:
		return errors.New("the attempts cannot be negative")
	}
	if n.then != thenMove {
		n.doneFolder = ""
	}
	for _, folder := range []string{n.doneFolder, n.badFolder} {
		if folder != "" && plain(folder) == plain(n.folder) {
			return errors.New("files must go to another folder than the one they come from")
		}
	}
	return checkFormat(n.format, true)
}

// Open implements registry.Opener.
func (n *Incoming) Open(rt *registry.NodeRuntime) error {
	n.rt, n.marked = rt, make(chan mark, 16)
	if n.confirm == confirmNodes {
		tell := func(msg registry.Msg, err error) {
			node, number, _ := strings.Cut(base.ToString(msg[keyToken]), "/")
			if id, bad := strconv.ParseInt(number, 10, 64); bad == nil && node == rt.NodeID && id == n.number.Load() {
				select {
				case n.marked <- mark{id, err}:
				default: // the first ones count
				}
			}
		}
		rt.OnComplete(func(evt registry.NodeCompleteEvent) {
			if slices.Contains(n.nodes, evt.NodeID) {
				tell(evt.Msg, nil)
			}
		})
		rt.OnFailure(func(evt registry.NodeErrorEvent) {
			tell(evt.Msg, cmp.Or(evt.Err, errors.New("a node failed")))
		})
	}
	return nil
}

// Start implements registry.Starter.
func (n *Incoming) Start(ctx context.Context, _ registry.Output) error {
	p, _, err := find(ctx, n.kind, n.place)
	if err != nil {
		return fmt.Errorf("%s in: %w", n.kind, err)
	}
	store, err := p.files()
	if err != nil {
		return fmt.Errorf("%s in: %w", n.kind, err)
	}
	if base.WarnTarget(ctx, p.target()) {
		return nil
	}
	n.handled, n.failing = map[string]version{}, map[string]trouble{}
	kept := n.rt.Context(registry.ContextScopeNode, n.keep)
	base.LoadState(kept, stateKey, &n.handled)
	misses := 0
	for {
		err := n.look(ctx, store)
		if n.changed {
			base.KeepState(kept, stateKey, n.handled)
			n.changed = false
		}
		if ctx.Err() != nil {
			return nil
		}
		pause := n.every
		if err != nil {
			misses++
			pause = growing(n.every, misses)
			if n.reporter.Report(n.rt, "", err, short(err)) {
				n.rt.Error(fmt.Errorf("%s in: %w", n.kind, err), nil)
			}
		} else {
			misses = 0
			n.reporter.Report(n.rt, n.status(), nil, "")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
	}
}

// growing is the pause after so many failures in a row.
func growing(first time.Duration, failures int) time.Duration {
	return max(first, time.Duration(min(float64(maxPause), float64(first)*math.Pow(2, float64(failures-1)))))
}

func (n *Incoming) status() string {
	if left := len(n.failing); left > 0 {
		return fmt.Sprintf("%d files failed", left)
	}
	return "waiting for files"
}

func (n *Incoming) limited(ctx context.Context, do func(context.Context) error) error {
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	err := do(limited)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("not finished after %s: %w", n.timeout, context.DeadlineExceeded)
	}
	return err
}

// plain is a path without what makes no difference.
func plain(name string) string { return strings.TrimPrefix(path.Clean("/"+name), "/") }

// below reports whether a file is in a folder.
func below(file, folder string) bool {
	return folder != "" && strings.HasPrefix(plain(file), plain(folder)+"/")
}

// look hands over the files that are there. An error means that the server
// did not do its part; the rest has to wait for the next look.
func (n *Incoming) look(ctx context.Context, store filestore.Store) error {
	var files []filestore.File
	err := n.limited(ctx, func(ctx context.Context) (err error) {
		files, err = store.List(ctx, n.folder, n.deep)
		return err
	})
	if errors.Is(err, filestore.ErrNotFound) {
		return fmt.Errorf("the folder %q: %w", n.folder, err)
	}
	if err != nil {
		return err
	}
	there, ready := map[string]version{}, files[:0]
	for _, f := range files {
		if f.Folder || !n.names.match(f.Name()) || below(f.Path, n.doneFolder) || below(f.Path, n.badFolder) {
			continue
		}
		v := versionOf(f)
		there[f.Path] = v
		if last, seen := n.before[f.Path]; n.settle && (!seen || last != v) {
			continue // somebody may still be writing it
		}
		ready = append(ready, f)
	}
	n.before = there
	for name, v := range n.handled {
		if there[name] != v { // gone, or a new one
			delete(n.handled, name)
			n.changed = true
		}
	}
	for name, t := range n.failing {
		if there[name] != t.version {
			delete(n.failing, name)
		}
	}
	slices.SortStableFunc(ready, func(a, b filestore.File) int { return a.Modified.Compare(b.Modified) })
	var first error
	for _, f := range ready {
		if ctx.Err() != nil {
			return nil
		}
		err := n.take(ctx, store, f)
		if _, one := errors.AsType[notAway](err); err != nil && !one {
			return err
		}
		first = cmp.Or(first, err)
	}
	return first
}

// notAway says that a file could not be put away. The others go on.
type notAway struct{ error }

func (e notAway) Unwrap() error { return e.error }

// take hands over a file and does with it what comes after.
func (n *Incoming) take(ctx context.Context, store filestore.Store, f filestore.File) error {
	v := versionOf(f)
	if n.handled[f.Path] == v {
		return n.finish(ctx, store, f) // left from the last time
	}
	t, failed := n.failing[f.Path]
	if failed && (t.next.IsZero() || time.Now().Before(t.next)) {
		return nil
	}
	t.version = v
	msg := registry.Msg{"payload": f.Path}
	describe(msg, f)
	if n.format != asNone {
		var data []byte
		err := n.limited(ctx, func(ctx context.Context) (err error) {
			data, err = store.Read(ctx, f.Path, n.most)
			return err
		})
		switch {
		case errors.Is(err, filestore.ErrNotFound):
			return nil // somebody was faster
		case errors.Is(err, filestore.ErrTooLarge), errors.Is(err, filestore.ErrDenied), errors.Is(err, filestore.ErrName):
			n.rt.Error(fmt.Errorf("%s in: %s: %w", n.kind, f.Path, err), nil)
			t.attempts = n.attempts // a repetition will not help
			return n.failed(ctx, store, f, t, true)
		case err != nil:
			return err
		case int64(len(data)) != f.Size:
			delete(n.before, f.Path) // it has changed since the list
			return nil
		}
		if msg["payload"], err = decode(data, n.format); err != nil {
			n.rt.Error(fmt.Errorf("%s in: %s: %w", n.kind, f.Path, err), nil)
			return n.failed(ctx, store, f, t, true)
		}
	}
	msg["attempt"] = float64(t.attempts + 1)
	last := n.attempts > 0 && t.attempts+1 >= n.attempts
	sent, err := n.pass(ctx, msg, last)
	switch {
	case err != nil && ctx.Err() != nil:
		return nil // interrupted by the stop, it comes again
	case errors.Is(err, registry.ErrNotWired):
		return errors.New("no node is connected, the files stay where they are")
	case !sent:
		return err
	case err != nil:
		t.attempts++
		return n.failed(ctx, store, f, t, last)
	}
	delete(n.failing, f.Path)
	n.handled[f.Path], n.changed = v, true
	return n.finish(ctx, store, f)
}

// failed notes a failure. After the last one the file goes to the folder
// for them, or stays and is left alone until it changes.
func (n *Incoming) failed(ctx context.Context, store filestore.Store, f filestore.File, t trouble, last bool) error {
	t.next = time.Time{}
	if !last {
		t.next = time.Now().Add(growing(n.every, t.attempts))
	}
	n.failing[f.Path] = t
	if !last || n.badFolder == "" {
		return nil
	}
	if err := n.limited(ctx, func(ctx context.Context) error { return n.away(ctx, store, f, n.badFolder) }); err != nil {
		return notAway{fmt.Errorf("%s has failed, but could not be put away: %w", f.Path, err)}
	}
	delete(n.failing, f.Path)
	return nil
}

// pass sends the message and waits until the flow is through with it. sent
// is false if the flow did not even take it.
func (n *Incoming) pass(ctx context.Context, msg registry.Msg, last bool) (sent bool, err error) {
	number := n.number.Add(1)
	msg[keyToken] = n.rt.NodeID + "/" + strconv.FormatInt(number, 10)
	if n.confirm == confirmNext {
		delete(msg, keyToken)
	}
	done := make(chan error, 1)
	err = n.rt.SendTracked(ctx, 0, msg, registry.Tracking{
		Done: func(err error) { done <- err },
		OnFailure: func(error) registry.Handling {
			if last {
				return registry.Unhandled
			}
			return registry.Kept
		},
	})
	if err != nil {
		return false, err
	}
	limit := time.NewTimer(n.timeout)
	defer limit.Stop()
	stopped, stopping := ctx.Done(), (<-chan time.Time)(nil)
	for {
		select {
		case err := <-done:
			if err != nil || n.confirm == confirmNext {
				return true, err
			}
		case m := <-n.marked:
			if m.number == number {
				return true, m.err
			}
		case <-limit.C:
			if n.confirm == confirmNodes {
				err := fmt.Errorf("no chosen node has finished the file within %s", n.timeout)
				n.rt.Error(fmt.Errorf("%s in: %v: %w", n.kind, msg["filename"], err), nil)
				return true, err
			}
			// The next node still works on it; to send it again would not help.
		case <-stopped:
			stopped, stopping = nil, time.After(stopWait)
		case <-stopping:
			return true, ctx.Err()
		}
	}
}

// finish does with a handled file what is set. If that fails the file is
// not handed over again, only this is repeated.
func (n *Incoming) finish(ctx context.Context, store filestore.Store, f filestore.File) error {
	if n.then == thenKeep {
		return nil
	}
	if ctx.Err() != nil { // the flow stops: a moment for this last step
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), finishWait)
		defer cancel()
	}
	// Another one can have come under the same name while the flow worked.
	err := n.limited(ctx, func(ctx context.Context) error {
		switch now, err := store.Stat(ctx, f.Path); {
		case err != nil:
			return err
		case versionOf(now) != versionOf(f):
			return nil
		case n.then == thenMove:
			return n.away(ctx, store, f, n.doneFolder)
		}
		return store.Remove(ctx, f.Path)
	})
	if err != nil && !errors.Is(err, filestore.ErrNotFound) {
		return notAway{fmt.Errorf("%s is handled, but could not be put away: %w", f.Path, err)}
	}
	delete(n.handled, f.Path)
	n.changed = true
	return nil
}

// away moves a file to a folder. One with the same name stays, the new one
// gets the time in its name.
func (n *Incoming) away(ctx context.Context, store filestore.Store, f filestore.File, folder string) error {
	name := f.Name()
	if n.deep {
		name = strings.TrimPrefix(strings.TrimPrefix(plain(f.Path), plain(n.folder)), "/")
	}
	to := path.Join(folder, name)
	err := store.Move(ctx, f.Path, to, true)
	if errors.Is(err, filestore.ErrExists) {
		ext := path.Ext(to)
		err = store.Move(ctx, f.Path, strings.TrimSuffix(to, ext)+time.Now().UTC().Format("-20060102T150405.000Z")+ext, true)
	}
	return err
}
