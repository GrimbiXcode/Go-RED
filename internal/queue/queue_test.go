package queue

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

func dir(t *testing.T) state.DataDir {
	t.Helper()
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	return data
}

func start(t *testing.T, data state.DataDir) *Store {
	t.Helper()
	s, err := Open(data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func queue(t *testing.T, s *Store, name string) registry.Queue {
	t.Helper()
	q, err := s.OpenQueue(name)
	require.NoError(t, err)
	return q
}

func put(t *testing.T, q registry.Queue, texts ...string) {
	t.Helper()
	stored := make(chan error, len(texts))
	for _, text := range texts {
		require.NoError(t, q.Put(context.Background(), []byte(text), func(err error) { stored <- err }))
	}
	for range texts {
		require.NoError(t, <-stored)
	}
}

func texts(t *testing.T, q registry.Queue) []string {
	t.Helper()
	list, err := q.Next(0, 100)
	require.NoError(t, err)
	out := []string{}
	for _, e := range list {
		out = append(out, string(e.Data))
	}
	return out
}

func TestQueue_KeepsEntriesInOrderAcrossARestart(t *testing.T) {
	data := dir(t)
	s := start(t, data)
	a, b := queue(t, s, "f/a"), queue(t, s, "f/b")
	put(t, a, "1", "2", "3")
	put(t, b, "x")
	first, err := a.Next(0, 1)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), first[0].At, time.Second)
	a.Remove(first[0].ID)
	second, err := a.Next(first[0].ID, 1)
	require.NoError(t, err)
	a.Failed(second[0].ID, 7)
	require.NoError(t, s.Close())

	s = start(t, data)
	a = queue(t, s, "f/a")
	assert.Equal(t, []string{"2", "3"}, texts(t, a))
	left, err := a.Next(0, 1)
	require.NoError(t, err)
	assert.Equal(t, 7, left[0].Attempts)
	n, bytes, err := a.Size()
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.EqualValues(t, 2, bytes)
	assert.Equal(t, []string{"x"}, texts(t, queue(t, s, "f/b")))

	info, err := os.Stat(data.Queues())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// Readers go forward by ID, so an ID must never come again.
func TestQueue_NeverUsesAnIDTwice(t *testing.T) {
	s := start(t, dir(t))
	q := queue(t, s, "f/a")
	put(t, q, "1")
	first, _ := q.Next(0, 1)
	q.Remove(first[0].ID)
	require.NoError(t, s.sync())
	put(t, q, "2")
	next, err := q.Next(first[0].ID, 1)
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, "2", string(next[0].Data))
}

func TestQueue_ClearLeavesWhatComesLater(t *testing.T) {
	s := start(t, dir(t))
	q := queue(t, s, "f/a")
	put(t, q, "old")
	var mu sync.Mutex
	var order []string
	note := func(what string) func(error) {
		return func(error) { mu.Lock(); order = append(order, what); mu.Unlock() }
	}
	ctx := context.Background()
	require.NoError(t, q.Put(ctx, []byte("before"), note("before")))
	require.NoError(t, q.Clear(ctx, note("clear")))
	require.NoError(t, q.Put(ctx, []byte("after"), note("after")))
	require.NoError(t, s.sync())
	assert.Equal(t, []string{"after"}, texts(t, q))
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"before", "clear", "after"}, order)
}

func TestQueue_NextIsBoundedBySize(t *testing.T) {
	s := start(t, dir(t))
	q := queue(t, s, "f/a")
	big := strings.Repeat("x", maxPageBytes/2)
	put(t, q, big, big, big)
	list, err := q.Next(0, 10)
	require.NoError(t, err)
	assert.Len(t, list, 2)
}

func TestStore_KeepsTheEntriesOfADeletedNodeForAWhile(t *testing.T) {
	data := dir(t)
	now := time.Now()
	s, err := open(data.Queues(), func() time.Time { return now })
	require.NoError(t, err)
	defer s.Close()
	put(t, queue(t, s, "f/a"), "1")
	put(t, queue(t, s, "f/b"), "2")
	put(t, queue(t, s, "f_x/a"), "3")
	queue(t, s, "f/empty")

	s.CleanQueues("f", func(id string) bool { return id == "f/b" })
	names := func() (n int) {
		require.NoError(t, s.db.QueryRow("SELECT count(*) FROM queues").Scan(&n))
		return n
	}
	assert.Equal(t, 3, names(), "nothing to keep of the empty one")
	assert.Equal(t, []string{"1"}, texts(t, queue(t, s, "f/a")), "it came back")

	s.CleanQueues("f", func(string) bool { return false })
	now = now.Add(keepGone + time.Hour)
	require.NoError(t, s.prune())
	assert.Empty(t, texts(t, queue(t, s, "f/a")))
	assert.Equal(t, []string{"3"}, texts(t, queue(t, s, "f_x/a")), "another flow")
}

func TestOpen_DamagedFileGoesToTheQuarantine(t *testing.T) {
	data := dir(t)
	require.NoError(t, os.WriteFile(data.Queues(), []byte(strings.Repeat("no database ", 100)), 0o600))
	s := start(t, data)
	put(t, queue(t, s, "f/a"), "1")
	kept, err := filepath.Glob(filepath.Join(data.Quarantine(), "queues.*.db"))
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

func TestStore_GivesTheDiskBack(t *testing.T) {
	data := dir(t)
	s := start(t, data)
	q := queue(t, s, "f/a")
	big := strings.Repeat("x", 1<<20)
	put(t, q, big, big, big, big)
	require.NoError(t, q.Clear(context.Background(), nil))
	require.NoError(t, s.sync())
	require.NoError(t, s.prune())
	require.NoError(t, s.Close())
	info, err := os.Stat(data.Queues())
	require.NoError(t, err)
	assert.Less(t, info.Size(), int64(1<<20))
}

func TestStore_ReportsAWriteThatFails(t *testing.T) {
	s := start(t, dir(t))
	q := queue(t, s, "f/a")
	put(t, q, "1")
	_, err := s.db.Exec("CREATE TRIGGER broken BEFORE INSERT ON entries BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	require.NoError(t, err)
	list, _ := q.Next(0, 1)
	q.Remove(list[0].ID)
	got := make(chan error, 1)
	require.NoError(t, q.Put(context.Background(), []byte("2"), func(err error) { got <- err }))
	assert.ErrorContains(t, <-got, "disk full")
	_, err = s.db.Exec("DROP TRIGGER broken")
	require.NoError(t, err)
	put(t, q, "3")
	assert.Equal(t, []string{"3"}, texts(t, q), "the deletion was not forgotten")
}

func TestStore_Closed(t *testing.T) {
	s := start(t, dir(t))
	q := queue(t, s, "f/a")
	require.NoError(t, s.Close())
	assert.ErrorIs(t, q.Put(context.Background(), nil, nil), ErrClosed)
	q.Remove(1)
	_, err := s.OpenQueue("f/b")
	assert.ErrorIs(t, err, ErrClosed)
	s.CleanQueues("f", func(string) bool { return false })
}

func BenchmarkPut(b *testing.B) {
	data, err := state.OpenDataDir(b.TempDir())
	require.NoError(b, err)
	s, err := Open(data)
	require.NoError(b, err)
	defer s.Close()
	q, err := s.OpenQueue("f/a")
	require.NoError(b, err)
	payload := []byte(fmt.Sprintf("%0200d", 1))
	var wg sync.WaitGroup
	wg.Add(b.N)
	for range b.N {
		require.NoError(b, q.Put(context.Background(), payload, func(error) { wg.Done() }))
	}
	wg.Wait()
}

func TestQueue_LastReadsBackwards(t *testing.T) {
	q := queue(t, start(t, dir(t)), "f//failed")
	for _, text := range []string{"1", "2", "3"} {
		// Without waiting for each: Sync does.
		require.NoError(t, q.Put(context.Background(), []byte(text), func(error) {}))
	}
	require.NoError(t, q.Sync())
	newest, err := q.Last(0, 2)
	require.NoError(t, err)
	require.Len(t, newest, 2)
	assert.Equal(t, []string{"3", "2"}, []string{string(newest[0].Data), string(newest[1].Data)})
	older, err := q.Last(newest[1].ID, 2)
	require.NoError(t, err)
	require.Len(t, older, 1)
	assert.Equal(t, "1", string(older[0].Data))
}

// A flow that stops cancels the context of the node that just got a message.
func TestPut_TakesAMessageWhileItsFlowStops(t *testing.T) {
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	s, err := Open(data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	q, err := s.OpenQueue("f/q")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		require.NoError(t, q.Put(ctx, []byte("x"), func(err error) { assert.NoError(t, err) }))
	}
	require.NoError(t, q.Sync())
	entries, _, err := q.Size()
	require.NoError(t, err)
	assert.Equal(t, 50, entries)
}
