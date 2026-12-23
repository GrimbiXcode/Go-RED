package jsonata

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A long evaluation stops when its context is cancelled, and the runtime
// works again afterwards.
func TestCancellationInterruptsARunningEvaluation(t *testing.T) {
	e := MustCompile(`$sum([1..5000000].($ * 2)) + $sum([1..5000000].($ * 3))`)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, err := e.Eval(ctx, nil, Bindings{})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)

	v, ok, err := MustCompile(`1 + 1`).Eval(context.Background(), nil, Bindings{})
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, int64(2), v)
}

// A regular expression that keeps backtracking ends with an error instead
// of holding the evaluation, and with it the flow, forever.
func TestRunawayRegularExpressionEnds(t *testing.T) {
	e := MustCompile(`$contains(text, /^(?=a)(a+)+$/)`)
	start := time.Now()
	_, _, err := e.Eval(context.Background(), map[string]any{"text": strings.Repeat("a", 60) + "b"}, Bindings{})
	assert.Error(t, err)
	assert.Less(t, time.Since(start), 2*regexTimeout)
}
