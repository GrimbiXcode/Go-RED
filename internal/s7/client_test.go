package s7

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/s7/s7test"
)

func clientOf(t *testing.T, plc *s7test.PLC, timeout time.Duration) *Client {
	c := NewClient(func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", plc.Addr())
	}, 0x100, TSAP(AsBasic, 0, 1), timeout)
	t.Cleanup(c.Close)
	return c
}

func write(t *testing.T, tag Tag, value any) Write {
	t.Helper()
	w, err := tag.Prepare(value)
	require.NoError(t, err)
	return w
}

func TestWriteAndReadEveryType(t *testing.T) {
	for _, pdu := range []int{240, 480, 960} {
		plc := s7test.New(t, pdu)
		block := make([]byte, 900)
		block[100], block[401] = 20, 30 // the longest lengths of the texts
		plc.SetBlock(1, block)
		c := clientOf(t, plc, time.Second)
		values := []struct {
			tag   Tag
			value any
		}{
			{tagOf(t, "DB1.DBX0.3", "", 0), true},
			{tagOf(t, "DB1.DBB1", USInt, 0), 200.0},
			{tagOf(t, "DB1.DBB2", SInt, 0), -5.0},
			{tagOf(t, "DB1.DBW4", Int, 0), -1234.0},
			{tagOf(t, "DB1.DBD6", DInt, 0), -70000.0},
			{tagOf(t, "DB1.DBD10", Real, 0), 23.1},
			{tagOf(t, "DB1.14", LReal, 0), 1.0 / 3},
			{tagOf(t, "DB1.22", LInt, 0), int64(-1 << 60)},
			{tagOf(t, "DB1.30", ULInt, 0), uint64(1<<64 - 1)},
			{tagOf(t, "DB1.40", DateAndTime, 0), "2026-12-27T23:59:58.123"},
			{tagOf(t, "DB1.50", DTL, 0), "2026-01-02T03:04:05.000000006"},
			{tagOf(t, "DB1.70", Char, 5), "abc"},
			{tagOf(t, "DB1.100", String, 20), "Größe"},
			{tagOf(t, "DB1.400", WString, 30), "Ω 😀"},
			{tagOf(t, "M10.7", "", 0), true},
			{tagOf(t, "QW2", UInt, 0), 65535.0},
		}
		var tags []Tag
		var writes []Write
		want := map[string]any{}
		for _, v := range values {
			tags, writes, want[v.tag.Name] = append(tags, v.tag), append(writes, write(t, v.tag, v.value)), v.value
		}
		require.NoError(t, c.WriteTags(t.Context(), writes))
		got, err := c.ReadTags(t.Context(), tags)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.LessOrEqual(t, plc.Largest(), pdu)
		assert.EqualValues(t, 0x80, plc.Get(0x83, 10), "the other bits stay")
		assert.Equal(t, 1, plc.Accepted())
		if pdu == 960 {
			assert.Len(t, plc.Requests(), 3, "lengths of the texts, write, read")
		}
	}
}

func TestLongTextInSeveralRequests(t *testing.T) {
	plc := s7test.New(t, 240)
	block := make([]byte, 600)
	block[0], block[256] = 254, 0xaa
	plc.SetBlock(7, block)
	c := clientOf(t, plc, time.Second)
	tag := tagOf(t, "DB7.0", String, 254)
	text := strings.Repeat("0123456789", 25)
	require.NoError(t, c.WriteTags(t.Context(), []Write{write(t, tag, text)}))
	got, err := c.ReadTags(t.Context(), []Tag{tag})
	require.NoError(t, err)
	assert.Equal(t, text, got[tag.Name])
	assert.EqualValues(t, 254, plc.Block(7)[0])
	assert.EqualValues(t, 0xaa, plc.Block(7)[256])
	assert.LessOrEqual(t, plc.Largest(), 240)

	raw := make([]byte, 500)
	for i := range raw {
		raw[i] = byte(i)
	}
	require.NoError(t, c.WriteRange(t.Context(), Range{Area: DataBlock, DB: 7, Start: 50}, raw))
	read, err := c.ReadRange(t.Context(), Range{Area: DataBlock, DB: 7, Start: 50, Length: 500})
	require.NoError(t, err)
	assert.Equal(t, raw, read)
	for _, r := range []Range{{Area: Memory}, {Area: Memory, Start: -1, Length: 1}, {Area: Memory, Start: 65535, Length: 2}} {
		_, err = c.ReadRange(t.Context(), r)
		assert.Error(t, err)
	}
}

// Writing a text into something else would destroy what comes after it.
func TestTextIsOnlyWrittenIntoAText(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, append([]byte{10, 0}, make([]byte, 60)...))
	c := clientOf(t, plc, time.Second)
	other := tagOf(t, "DB1.20", Int, 0)
	err := c.WriteTags(t.Context(), []Write{write(t, other, 5.0), write(t, tagOf(t, "DB1.0", String, 30), "a text that is longer")})
	assert.ErrorContains(t, err, "nothing was written")
	assert.Equal(t, append([]byte{10, 0}, make([]byte, 60)...), plc.Block(1))
	_, err = c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.0", String, 30)})
	assert.ErrorContains(t, err, "up to 10 characters")
	_, err = c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.20", String, 30)})
	assert.ErrorContains(t, err, "no STRING")
}

func TestPrepareRefusesWhatDoesNotFit(t *testing.T) {
	for _, c := range []struct {
		address, typ string
		value        any
	}{
		{"DB1.DBW0", Int, 40000.0}, {"DB1.DBB0", USInt, -1.0}, {"DB1.DBX0.0", "", 1.0}, {"DB1.0", String, "12345678901"}, {"DB1.0", String, "Ω"}, {"DB1.0", String, 5.0},
		{"DB1.0", WString, "12345678901"}, {"DB1.0", DateAndTime, "2026-01-01T00:00:00Z"}, {"DB1.0", DateAndTime, "1980-01-01T00:00:00"}, {"DB1.0", DTL, "1960-01-01T00:00:00"},
	} {
		_, err := tagOf(t, c.address, c.typ, 10).Prepare(c.value)
		assert.Error(t, err, "%+v", c)
	}
	w := write(t, tagOf(t, "DB1.0", DateAndTime, 0), "2026-12-27 01:02:03")
	assert.Equal(t, []byte{0x26, 0x12, 0x27, 1, 2, 3, 0, 1}, w.item.data)
}

func TestTimesThatAreNone(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, make([]byte, 40))
	got, err := clientOf(t, plc, time.Second).ReadTags(t.Context(), []Tag{tagOf(t, "DB1.0", DateAndTime, 0), tagOf(t, "DB1.10", DTL, 0)})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"DB1.0": nil, "DB1.10": nil}, got)
}

func TestPlan(t *testing.T) {
	tags := []Tag{tagOf(t, "DB1.DBW200", Int, 0), tagOf(t, "DB1.DBW0", Int, 0), tagOf(t, "DB2.DBW0", Int, 0), tagOf(t, "DB1.DBD18", Real, 0), tagOf(t, "DB1.DBD0", DWord, 0), tagOf(t, "DB1.DBW40", Int, 0)}
	var got [][3]int
	for _, b := range plan(tags) {
		got = append(got, [3]int{b.DB, b.Start, b.Length})
	}
	assert.Equal(t, [][3]int{{1, 0, 22}, {1, 40, 2}, {1, 200, 2}, {2, 0, 2}}, got)

	// More items than one request takes.
	plc := s7test.New(t, 960)
	plc.SetBlock(1, make([]byte, 2000))
	var many []Tag
	for i := range 50 {
		many = append(many, tagOf(t, fmt.Sprintf("DB1.DBW%d", i*40), Int, 0))
	}
	_, err := clientOf(t, plc, time.Second).ReadTags(t.Context(), many)
	require.NoError(t, err)
	assert.Equal(t, []s7test.Request{{Items: 20}, {Items: 20}, {Items: 10}}, plc.Requests())
}

func TestErrorsOfTheController(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, make([]byte, 10))
	c := clientOf(t, plc, time.Second)
	_, err := c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.DBW0", "", 0), tagOf(t, "DB2.DBW0", "", 0), tagOf(t, "DB1.DBW100", "", 0)})
	assert.ErrorContains(t, err, "reading DB2.DBW0: it does not exist, or the data block has optimized access")
	assert.ErrorContains(t, err, "reading DB1.DBW100: the address is outside")
	assert.NotContains(t, err.Error(), "DB1.DBW0")

	err = c.WriteTags(t.Context(), []Write{write(t, tagOf(t, "DB1.DBW0", "", 0), 7.0), write(t, tagOf(t, "DB2.DBW0", "", 0), 7.0), write(t, tagOf(t, "DB1.DBW2", "", 0), 8.0)})
	assert.ErrorContains(t, err, "writing DB2.DBW0")
	assert.ErrorContains(t, err, "2 of 3 values were written")
	assert.Equal(t, []byte{0, 7, 0, 8}, plc.Block(1)[:4])

	plc.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Error: 0x8104} })
	_, err = c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.DBW0", "", 0)})
	assert.ErrorContains(t, err, "PUT/GET")
	err = c.WriteTags(t.Context(), []Write{write(t, tagOf(t, "DB1.DBW0", "", 0), 9.0)})
	assert.ErrorContains(t, err, "PUT/GET")
	assert.NotContains(t, err.Error(), "may have")
	assert.Equal(t, 1, plc.Accepted(), "a refusal keeps the connection")
}

func TestReconnect(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, make([]byte, 10))
	c := clientOf(t, plc, time.Second)
	tag := tagOf(t, "DB1.DBW0", Int, 0)
	read := func() error { _, err := c.ReadTags(t.Context(), []Tag{tag}); return err }
	require.NoError(t, read())
	plc.Disconnect()
	require.NoError(t, read(), "a read notices and connects again")
	assert.Equal(t, 2, plc.Accepted())

	// A write whose confirmation is lost is not repeated.
	plc.Requests()
	plc.OnRequest(func(r s7test.Request) s7test.Answer { return s7test.Answer{Hangup: r.Write} })
	err := c.WriteTags(t.Context(), []Write{write(t, tag, 5.0)})
	assert.ErrorContains(t, err, "may have carried out")
	assert.Len(t, plc.Requests(), 1)
	assert.EqualValues(t, 5, plc.Block(1)[1])
	require.NoError(t, read())
}

func TestNoAnswerAndLateAnswer(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, []byte{0, 1, 0, 2})
	c := clientOf(t, plc, 60*time.Millisecond)
	plc.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Delay: 90 * time.Millisecond} })
	_, err := c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.DBW0", Int, 0)})
	assert.ErrorIs(t, err, ErrNoAnswer)
	plc.OnRequest(nil)
	got, err := c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.DBW2", Int, 0)})
	require.NoError(t, err)
	assert.Equal(t, 2.0, got["DB1.DBW2"])
}

func TestDamagedAnswers(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.SetBlock(1, make([]byte, 10))
	c := clientOf(t, plc, 100*time.Millisecond)
	head := func(ref byte, rest ...byte) []byte { return append([]byte{0x32, 3, 0, 0, 0, ref}, rest...) }
	ref := byte(1) // the first was for the size of the requests
	for _, raw := range [][]byte{
		{1}, head(0), head(0, 0, 2, 0, 0, 0, 0), head(0, 0, 2, 0, 4, 0, 0, 5, 1, 0xff, 4, 0, 16), head(0, 0, 2, 0, 4, 0, 0, 4, 1, 0xff, 4, 0, 16),
		head(0, 0, 2, 0, 6, 0, 0, 4, 1, 0xff, 4, 0, 200, 1, 2), head(0, 0, 2, 0, 3, 0, 0, 4, 1, 0xff, 4, 0),
	} {
		ref++
		if len(raw) > 5 {
			raw[5] = ref
		}
		plc.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Raw: raw} })
		_, err := c.ReadTags(t.Context(), []Tag{tagOf(t, "DB1.DBW0", Int, 0)})
		assert.ErrorIs(t, err, ErrDamaged, "%x", raw)
		ref++ // it connects again
	}
}

func TestWrongSlot(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.OnlyTSAP(TSAP(AsBasic, 0, 2))
	c := clientOf(t, plc, time.Second)
	_, err := c.ReadRange(t.Context(), Range{Area: Memory, Length: 1})
	assert.ErrorIs(t, err, errRefused)
	assert.ErrorIs(t, err, ErrNotConnected)
	_, err = c.ReadRange(t.Context(), Range{Area: Memory, Length: 1})
	assert.ErrorIs(t, err, errRefused)
	assert.Equal(t, 1, plc.Accepted(), "not at once again")
}

// Something else on that port must neither hang nor crash the client.
func TestNotAController(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	answers := [][]byte{[]byte("HTTP/1.1 400 Bad Request\r\n\r\n"), {3, 0, 0, 3, 0}, {3, 0, 0, 7, 9, 0xd0, 0}, {3, 0, 0xff, 0xff, 2, 0xd0, 0}}
	go func() {
		for _, a := range answers {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write(a)
			defer conn.Close()
		}
	}()
	for range answers {
		c := NewClient(func(ctx context.Context) (net.Conn, error) { return net.Dial("tcp", ln.Addr().String()) }, 0x100, 0x101, time.Second)
		_, err := c.ReadRange(t.Context(), Range{Area: Memory, Length: 1})
		assert.ErrorIs(t, err, ErrDamaged)
		c.Close()
	}
}

func TestCancelAndClose(t *testing.T) {
	plc := s7test.New(t, 240)
	plc.OnRequest(func(s7test.Request) s7test.Answer { return s7test.Answer{Silent: true} })
	c := clientOf(t, plc, 30*time.Second)
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 3 { // one waits for the answer, the others for their turn
		wg.Go(func() {
			_, err := c.ReadRange(ctx, Range{Area: Memory, Length: 1})
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		})
	}
	wg.Wait()
	failed := make(chan error, 1)
	go func() { _, err := c.ReadRange(t.Context(), Range{Area: Memory, Length: 1}); failed <- err }()
	require.Eventually(t, func() bool { return len(plc.Requests()) > 0 && plc.Accepted() == 2 }, 5*time.Second, time.Millisecond)
	c.Close()
	assert.Error(t, <-failed)
	_, err := c.ReadRange(t.Context(), Range{Area: Memory, Length: 1})
	assert.True(t, errors.Is(err, errClosed))
	assert.Less(t, time.Since(start), 5*time.Second)
}
