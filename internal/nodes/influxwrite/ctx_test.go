package influxwrite

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestReceive_Cancelled(t *testing.T) {
	hang := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer s.Close()
	defer close(hang)
	base, _ := runtime(t, map[string]any{"version": "3", "url": s.URL, "database": "d"})
	ctx, cancel := context.WithCancel(base)
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err := nodetest.Run(ctx, write(t, nil), registry.Msg{"payload": 1.0})
	assert.ErrorIs(t, err, context.Canceled)

	_, err = nodetest.Run(base, write(t, map[string]any{"timeoutMs": 20.0}), registry.Msg{"payload": 1.0})
	assert.ErrorContains(t, err, "no answer after 20ms")
	assert.True(t, errors.Is(err, context.DeadlineExceeded))
}
