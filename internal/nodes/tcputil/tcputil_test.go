package tcputil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func frames(r io.Reader, f Framing) (got []string, err error) {
	reader := NewReader(r, f)
	for {
		data, err := reader.Next()
		if len(data) > 0 || err == nil {
			got = append(got, string(data))
		}
		if err != nil {
			return got, err
		}
	}
}

func TestReader(t *testing.T) {
	long := strings.Repeat("x", 40_000)
	for _, tt := range []struct {
		name string
		f    Framing
		data string
		want []string
		err  error
	}{
		{"lines", Framing{Split: SplitLine}, "a\r\n\nb\rc\n" + long + "\nrest", []string{"a", "", "b\rc", long, "rest"}, io.EOF},
		{"lines with their breaks", Framing{Split: SplitLine, Keep: true}, "a\r\nb\n", []string{"a\r\n", "b\n"}, io.EOF},
		{"delimiter", Framing{Split: SplitDelimiter, Delimiter: []byte("\r\n")}, "a\nb\r\r\nc\r\n", []string{"a\nb\r", "c"}, io.EOF},
		{"delimiter that stays", Framing{Split: SplitDelimiter, Delimiter: []byte{3}, Keep: true}, "\x02a\x03\x02b\x03\x02", []string{"\x02a\x03", "\x02b\x03", "\x02"}, io.EOF},
		{"delimiter of equal bytes", Framing{Split: SplitDelimiter, Delimiter: []byte("--")}, "a---b--", []string{"a", "-b"}, io.EOF},
		{"length", Framing{Split: SplitLength, Length: 3}, "abcdef", []string{"abc", "def"}, io.EOF},
		{"length, cut off", Framing{Split: SplitLength, Length: 3}, "abcd", []string{"abc"}, IncompleteError{1, 3}},
		{"whole", Framing{Split: SplitWhole}, "a\nb", []string{"a\nb"}, io.EOF},
		{"nothing", Framing{Split: SplitWhole}, "", nil, io.EOF},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, tt.f.Validate())
			for _, r := range []io.Reader{strings.NewReader(tt.data), iotest.OneByteReader(strings.NewReader(tt.data))} {
				got, err := frames(r, tt.f)
				assert.Equal(t, tt.err, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
	got, err := frames(strings.NewReader("ab"), Framing{Split: SplitNone})
	assert.Equal(t, io.EOF, err)
	assert.Equal(t, []string{"ab"}, got)

	broken := errors.New("reset")
	for _, f := range []Framing{{Split: SplitLine}, {Split: SplitLength, Length: 5}, {Split: SplitWhole}} {
		got, err := frames(io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(broken)), f)
		assert.Equal(t, broken, err, f.Split)
		assert.Empty(t, got, "%s: a part is no telegram", f.Split)
	}
	for _, split := range []string{SplitLine, SplitWhole} {
		_, err = frames(bytes.NewReader(make([]byte, MaxFrame+1)), Framing{Split: split})
		assert.Equal(t, ErrTooLong, err, split)
	}
}

func TestFramingValidate(t *testing.T) {
	for _, f := range []Framing{{}, {Split: "x"}, {Split: SplitDelimiter}, {Split: SplitLength}, {Split: SplitLength, Length: MaxFrame + 1}} {
		assert.Error(t, f.Validate(), "%+v", f)
	}
	assert.Error(t, (&Framing{}).Configure(map[string]any{"delimiter": `\x0`}, "split", SplitNone))
}

func TestAnswers(t *testing.T) {
	near, far := net.Pipe()
	c := Add("f", near)
	other, _ := net.Pipe()
	defer Add("g", other).Close()
	assert.Equal(t, []*Conn{c}, OfFlow("f"))
	msg := registry.Msg{"_session": c.Session()}
	found, err := Find(msg)
	require.NoError(t, err)
	assert.Same(t, c, found)
	for _, msg := range []registry.Msg{{}, {"_session": map[string]any{"type": "websocket", "id": c.id}}} {
		_, err := Find(msg)
		assert.ErrorContains(t, err, "not from a tcp in node")
	}

	go func() { _ = c.Write(context.Background(), []byte("hi")) }()
	buf := make([]byte, 2)
	_, err = io.ReadFull(far, buf)
	require.NoError(t, err)
	assert.Equal(t, "hi", string(buf))

	// Nobody reads: the one that writes gives up, and so does who waits.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- c.Write(ctx, []byte("lost")) }()
	}
	for range 2 {
		assert.Error(t, <-results)
	}
	_, err = Find(msg)
	assert.Equal(t, ErrGone, err)
	assert.Empty(t, OfFlow("f"))
	assert.Equal(t, ErrGone, c.Write(context.Background(), nil))
	c.Close()
}

func TestLinger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, far) }()
		c := Add("f", near)
		begin := time.Now()
		c.Linger(t.Context())
		assert.Zero(t, time.Since(begin), "nobody would answer")

		done := Answering("f")
		defer done()
		time.AfterFunc(9*time.Second, func() { _ = c.Write(context.Background(), []byte("x")) })
		c.Linger(t.Context())
		assert.Equal(t, 19*time.Second, time.Since(begin))
		time.AfterFunc(time.Second, c.Close)
		c.Linger(t.Context())
		assert.Equal(t, 20*time.Second, time.Since(begin))
		_ = far.Close()
	})
}
