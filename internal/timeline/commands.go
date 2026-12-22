package timeline

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

const (
	// maxCommands is how many commands of one point are kept, for at most
	// MaxDays.
	maxCommands = 100
)

// Command is an entry of the log of who operated a point.
type Command struct {
	Path string
	// ID tells apart commands of the same millisecond.
	ID     uint64
	At     time.Time
	User   string
	Value  any // bool, float64 or string
	Status string
}

// Log records a command or, with the same path, time and ID, what became of
// it. It only touches memory.
func (s *Store) Log(c Command) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, c)
}

func (c Command) write(tx *sql.Tx) error {
	value, err := json.Marshal(c.Value)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO commands (path, t, id, user, value, status) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET status = excluded.status",
		c.Path, c.At.UnixMilli(), int64(c.ID), c.User, string(value), c.Status)
	return err
}

// Commands returns the last commands of a point, the newest first.
func (s *Store) Commands(path string, limit int) ([]Command, error) {
	s.flush()
	rows, err := s.db.Query("SELECT t, id, user, value, status FROM commands WHERE path = ? ORDER BY t DESC, id DESC LIMIT ?", path, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Command{}
	for rows.Next() {
		c := Command{Path: path}
		var t, id int64
		var value string
		if err := rows.Scan(&t, &id, &c.User, &value, &c.Status); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(value), &c.Value); err != nil {
			return nil, fmt.Errorf("command of %s: %w", path, err)
		}
		c.ID, c.At = uint64(id), time.UnixMilli(t).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) pruneCommands(now time.Time) error {
	_, err := s.db.Exec(`DELETE FROM commands WHERE t < ? OR rowid IN (
		SELECT rowid FROM (SELECT rowid, row_number() OVER (PARTITION BY path ORDER BY t DESC, id DESC) AS n FROM commands) WHERE n > ?)`,
		now.AddDate(0, 0, -MaxDays).UnixMilli(), maxCommands)
	return err
}
