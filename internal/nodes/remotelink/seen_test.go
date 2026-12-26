package remotelink

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type receipt struct{ acks, returns int }

func (r *receipt) Ack()         { r.acks++ }
func (r *receipt) Return() bool { r.returns++; return true }

// A copy that comes while the first message is under way ends with it:
// acknowledged at once, the broker would forget a message that is not safe.
func TestSeen_ACopyEndsWithTheFirst(t *testing.T) {
	var s Seen
	first, copied, later := &receipt{}, &receipt{}, &receipt{}
	r := s.First("1", first)
	require.NotNil(t, r)
	assert.Nil(t, s.First("1", copied))
	assert.Zero(t, copied.acks)
	r.Ack()
	assert.Equal(t, 1, first.acks)
	assert.Equal(t, 1, copied.acks)
	assert.Nil(t, s.First("1", later))
	assert.Equal(t, 1, later.acks)

	first, copied = &receipt{}, &receipt{}
	r = s.First("2", first)
	assert.Nil(t, s.First("2", copied))
	assert.True(t, r.Return())
	assert.Equal(t, 1, first.returns)
	assert.Equal(t, 1, copied.returns)
	assert.NotNil(t, s.First("2", first), "it comes again and is new")
}

func TestSeen_ForgetsTheOldest(t *testing.T) {
	var s Seen
	for i := range remembered + 10 {
		s.First(strconv.Itoa(i), &receipt{}).Ack()
	}
	assert.Len(t, s.known, remembered)
	assert.NotNil(t, s.First("0", &receipt{}))
	assert.Nil(t, s.First(strconv.Itoa(remembered), &receipt{}))
}
