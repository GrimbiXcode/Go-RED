package logtail

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTail(t *testing.T) {
	var out bytes.Buffer
	tail := New(3, "setupCode")
	log := slog.New(tail.Handler(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo}), slog.String("instance", "Line 1")))
	log.Info("gone")
	log.Debug("not logged")
	log.Warn("locked", "setupCode", "ABCD-EFGH")
	log.With("flow", "press").WithGroup("g").Error("no answer", "err", errors.New("time out"), "level", 3)

	var got []Entry
	stop := tail.Read(10, func(e Entry) { got = append(got, e) })
	log.Info("new", "text", strings.Repeat("ä", maxText))
	stop()
	log.Info("not read")

	assert.Len(t, got, 4)
	assert.Equal(t, []string{"gone", "locked", "no answer", "new"}, []string{got[0].Text, got[1].Text, got[2].Text, got[3].Text})
	assert.Equal(t, "setupCode=…", got[1].Attributes)
	assert.Equal(t, `flow=press g.err="time out" g.level=3`, got[2].Attributes)
	assert.Equal(t, slog.LevelError, got[2].Level)
	assert.EqualValues(t, 3, got[3].ID)
	assert.LessOrEqual(t, len(got[3].Attributes), maxText+3)
	assert.Contains(t, out.String(), `msg=locked instance="Line 1" setupCode=ABCD-EFGH`, "the log itself has everything")

	got = nil
	tail.Read(2, func(e Entry) { got = append(got, e) })()
	assert.Len(t, got, 2)
	assert.Equal(t, "not read", got[1].Text)
}

func TestTailFromManyGoroutines(t *testing.T) {
	tail := New(50)
	log := slog.New(tail.Handler(slog.NewTextHandler(new(lockedBuffer), nil)))
	n := 0
	defer tail.Read(0, func(Entry) { n++ })()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 100 {
				log.With("i", i).Info(fmt.Sprint(j))
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 800, n)
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}
