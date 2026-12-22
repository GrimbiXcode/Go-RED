package timeline

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandLog(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.db")
	c := &clock{t: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	s := openAt(t, file, c)
	first := Command{Path: "p", ID: 1, At: c.t, User: "ada", Value: 21.5, Status: "pending"}
	s.Log(first)
	first.Status = "confirmed"
	s.Log(first)
	s.Log(Command{Path: "p", ID: 2, At: c.t.Add(time.Second), Value: "auto", Status: "pending"})
	s.Log(Command{Path: "q", ID: 3, At: c.t, Value: true, Status: "sent"})
	list, err := s.Commands("p", 10)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "auto", list[0].Value)
	assert.Equal(t, first, list[1])
	require.NoError(t, s.db.Close())

	// Whether the device did it is not known any more.
	s = openAt(t, file, c)
	list, err = s.Commands("p", 1)
	require.NoError(t, err)
	assert.Equal(t, "unconfirmed", list[0].Status)

	for i := range maxCommands + 5 {
		s.Log(Command{Path: "p", ID: uint64(10 + i), At: c.t.Add(time.Minute), Value: true, Status: "sent"})
	}
	s.flush()
	require.NoError(t, s.prune())
	list, err = s.Commands("p", 1000)
	require.NoError(t, err)
	assert.Len(t, list, maxCommands)
	assert.EqualValues(t, 10+maxCommands+4, list[0].ID, "the newest stay")
	require.NoError(t, s.Drop("p"))
	list, err = s.Commands("p", 10)
	require.NoError(t, err)
	assert.Empty(t, list)
	list, err = s.Commands("q", 10)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestVersion1IsUpgraded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.db")
	c := &clock{t: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	s := openAt(t, file, c)
	_, err := s.Track("p", 5)
	require.NoError(t, err)
	_, err = s.db.Exec("DROP TABLE commands; PRAGMA user_version = 1")
	require.NoError(t, err)
	require.NoError(t, s.db.Close())
	s = openAt(t, file, c)
	s.Log(Command{Path: "p", ID: 1, At: c.t, Value: true, Status: "sent"})
	list, err := s.Commands("p", 1)
	require.NoError(t, err)
	assert.Len(t, list, 1)
	id, err := s.id("p")
	require.NoError(t, err)
	assert.NotZero(t, id, "the history is still there")
}
