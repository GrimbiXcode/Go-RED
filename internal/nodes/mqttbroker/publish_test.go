package mqttbroker

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pipe is an open link whose messages end when the test says so.
type pipe struct {
	link
	sent []*result
}

func (p *pipe) isOpen() bool { return true }
func (p *pipe) publish(context.Context, Publication) token {
	r := newResult()
	p.sent = append(p.sent, r)
	return r
}

func TestPublish_WaitsForTheBroker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &pipe{}
		n := &Node{link: p, unconfirmed: make(chan struct{}, 1)}
		got, sent := make(chan error, 1), 0
		publish := func(ctx context.Context) { got <- n.Publish(ctx, Publication{Topic: "t", QoS: 2}, func() { sent++ }) }
		go publish(t.Context())
		synctest.Wait()
		assert.Equal(t, 1, sent, "the next message can follow")
		assert.Empty(t, got)

		// One with QoS 2 at a time here.
		ctx, cancel := context.WithCancel(t.Context())
		other := make(chan error, 1)
		go func() { other <- n.Publish(ctx, Publication{QoS: 2}, nil) }()
		synctest.Wait()
		require.Len(t, p.sent, 1)
		cancel()
		assert.ErrorIs(t, <-other, context.Canceled)

		p.sent[0].finish(errors.New("refused"))
		assert.ErrorContains(t, <-got, "refused")

		go publish(t.Context())
		start := time.Now()
		assert.ErrorContains(t, <-got, "timed out after 10s")
		assert.Equal(t, publishTimeout, time.Since(start))
		assert.Empty(t, n.unconfirmed)
	})
}
