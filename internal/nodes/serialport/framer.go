package serialport

import (
	"bytes"
	"strconv"
	"strings"
	"time"
)

// Where a message ends in the stream of bytes.
const (
	SplitChar      = "char"      // after a character
	SplitTime      = "time"      // some time after its first byte
	SplitInterbyte = "interbyte" // after a silence
	SplitCount     = "count"     // after a number of bytes
)

const maxFrame = 32768

// framer cuts the stream into messages.
type framer struct {
	mode  string
	end   []byte        // SplitChar
	count int           // SplitCount
	wait  time.Duration // SplitTime, SplitInterbyte
	start []byte        // a message begins with this byte; empty: at once

	active bool
	buf    []byte
}

func newFramer(s Settings) *framer {
	f := &framer{mode: s.Split, start: parseChars(s.WaitFor)}
	switch s.Split {
	case SplitChar:
		f.end = parseChars(s.End)
	case SplitCount:
		f.count, _ = strconv.Atoi(strings.TrimSpace(s.End))
	default:
		ms, _ := strconv.ParseFloat(strings.TrimSpace(s.End), 64)
		f.wait = time.Duration(max(0, ms) * float64(time.Millisecond))
	}
	f.active = len(f.start) == 0
	return f
}

// feed adds bytes and returns the messages they complete.
func (f *framer) feed(data []byte) [][]byte {
	var out [][]byte
	for _, b := range data {
		if !f.active && b == f.start[0] {
			f.active = true
		}
		if !f.active {
			continue
		}
		f.buf = append(f.buf, b)
		done := len(f.buf) >= maxFrame
		switch f.mode {
		case SplitChar: // without an end every byte is a message
			done = done || bytes.HasSuffix(f.buf, f.end)
		case SplitCount:
			done = done || len(f.buf) >= f.count
		default:
			done = done || f.wait == 0
		}
		if done {
			out = append(out, f.flush())
		}
	}
	return out
}

// timed reports whether a timer ends the messages.
func (f *framer) timed() bool { return f.mode == SplitTime || f.mode == SplitInterbyte }

// flush returns what is there and begins the next message; nil if nothing.
func (f *framer) flush() []byte {
	data := f.buf
	f.buf = nil
	if data != nil {
		f.active = len(f.start) == 0
	}
	return data
}

var escapes = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\e`, "\x1b", `\f`, "\f", `\0`, "\x00")

// parseChars reads characters as the editor takes them: as they are, with
// escapes, or as the code of one byte (0x0a).
func parseChars(s string) []byte {
	if hex, ok := strings.CutPrefix(s, "0x"); ok {
		if n, err := strconv.ParseUint(hex, 16, 8); err == nil {
			return []byte{byte(n)}
		}
	}
	return []byte(escapes.Replace(s))
}
