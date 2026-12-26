// Package tcputil has what the TCP nodes share: how a stream becomes
// telegrams, and the connections that "tcp out" can answer on.
package tcputil

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// MaxFrame is the longest telegram that is collected.
const MaxFrame = 10 << 20

// Split values: where a telegram ends.
const (
	SplitNone      = "none"      // nowhere: whatever arrives together
	SplitLine      = "line"      // at "\n", with or without "\r"
	SplitDelimiter = "delimiter" // at the delimiter
	SplitLength    = "length"    // after a number of bytes
	SplitWhole     = "whole"     // where the connection ends
)

// ErrTooLong is a telegram of more than MaxFrame bytes.
var ErrTooLong = fmt.Errorf("a telegram has more than %d MiB", MaxFrame>>20)

// IncompleteError is a connection that ended within a telegram.
type IncompleteError struct{ Got, Want int }

func (e IncompleteError) Error() string {
	return fmt.Sprintf("the connection ended after %d of %d bytes", e.Got, e.Want)
}

// Framing says how a stream is split.
type Framing struct {
	Split     string
	Delimiter []byte
	Keep      bool // the delimiter or line break stays at the end
	Length    int
}

// Validate checks the framing.
func (f Framing) Validate() error {
	switch f.Split {
	case SplitNone, SplitLine, SplitWhole:
	case SplitDelimiter:
		if len(f.Delimiter) == 0 {
			return errors.New("the delimiter is missing")
		}
	case SplitLength:
		if f.Length < 1 || f.Length > MaxFrame {
			return fmt.Errorf("the length must be between 1 and %d bytes", MaxFrame)
		}
	default:
		return fmt.Errorf("unknown way to split %q", f.Split)
	}
	return nil
}

// Reader reads telegrams from a stream.
type Reader struct {
	framing Framing
	src     *bufio.Reader
}

// NewReader returns a Reader of r.
func NewReader(r io.Reader, f Framing) *Reader {
	return &Reader{framing: f, src: bufio.NewReaderSize(r, 16<<10)}
}

// Next returns the next telegram, which the caller may keep. At the end of
// the stream it is what came after the last delimiter, or nil, with io.EOF.
func (r *Reader) Next() ([]byte, error) {
	switch f := r.framing; f.Split {
	case SplitLine:
		line, err := r.until([]byte{'\n'})
		if err == nil && !f.Keep {
			line = bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
		}
		return line, err
	case SplitDelimiter:
		data, err := r.until(f.Delimiter)
		if err == nil && !f.Keep {
			data = data[:len(data)-len(f.Delimiter)]
		}
		return data, err
	case SplitLength:
		// It grows with what arrives: a client can announce nothing, but
		// many may connect and stay silent.
		var data bytes.Buffer
		n, err := io.CopyN(&data, r.src, int64(f.Length))
		if err == io.EOF && n > 0 {
			err = IncompleteError{int(n), f.Length}
		}
		if err != nil {
			return nil, err
		}
		return data.Bytes(), nil
	case SplitWhole:
		data, err := io.ReadAll(io.LimitReader(r.src, MaxFrame+1))
		if err == nil && len(data) > MaxFrame {
			err = ErrTooLong
		}
		if err != nil {
			return nil, err
		}
		return data, io.EOF
	default:
		if _, err := r.src.Peek(1); err != nil {
			return nil, err
		}
		data := make([]byte, r.src.Buffered())
		_, err := io.ReadFull(r.src, data)
		return data, err
	}
}

// until reads up to and including the delimiter.
func (r *Reader) until(delimiter []byte) ([]byte, error) {
	var data []byte
	for {
		piece, err := r.src.ReadSlice(delimiter[len(delimiter)-1])
		if len(data)+len(piece) > MaxFrame {
			return nil, ErrTooLong
		}
		data = append(data, piece...)
		if err == nil && bytes.HasSuffix(data, delimiter) {
			return data, nil
		}
		if err != nil && err != bufio.ErrBufferFull {
			if err != io.EOF {
				data = nil
			}
			return data, err
		}
	}
}

// Wait waits until there is something to read.
func (r *Reader) Wait() error {
	_, err := r.src.Peek(1)
	return err
}

// Discard drops what has been read from the stream but not asked for.
func (r *Reader) Discard() { _, _ = r.src.Discard(r.src.Buffered()) }

// Configure reads the properties of FramingProperties.
func (f *Framing) Configure(config map[string]any, splitKey, def string) error {
	c := base.Config(config)
	f.Split = c.String(splitKey, def)
	f.Keep = c.Bool("keepDelimiter", false)
	f.Length = c.Int("length", 0)
	var err error
	if f.Delimiter, err = base.Delimiter(c.String("delimiter", "")); err != nil {
		return fmt.Errorf("delimiter: %w", err)
	}
	return nil
}

// AddProperties adds the properties that belong to the property splitKey,
// with the orders from order to order+2.
func AddProperties(to map[string]registry.Property, splitKey string, order int) {
	when := func(values ...string) *registry.Condition {
		return &registry.Condition{Property: splitKey, Values: values}
	}
	to["delimiter"] = registry.Property{Type: "string", Default: "", Label: "Delimiter", Order: order, Widget: registry.WidgetText,
		VisibleWhen: when(SplitDelimiter), Description: `\r, \n, \t and \x03 (ETX) stand for one byte`}
	to["keepDelimiter"] = registry.Property{Type: "boolean", Default: false, Label: "Keep the delimiter", Order: order + 1, Widget: registry.WidgetBoolean,
		VisibleWhen: when(SplitDelimiter, SplitLine)}
	to["length"] = registry.Property{Type: "number", Min: base.FloatPtr(1), Max: base.FloatPtr(MaxFrame), Label: "Length in bytes", Order: order + 2, Widget: registry.WidgetNumber,
		VisibleWhen: when(SplitLength)}
}

// Payload is data as a node's data type says.
func Payload(data []byte, datatype string) any {
	if datatype == "utf8" {
		return string(data)
	}
	if data == nil {
		data = []byte{}
	}
	return data
}
