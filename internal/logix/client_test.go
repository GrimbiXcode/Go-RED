package logix_test

import (
	"context"
	"encoding/binary"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/logix/logixtest"
)

var le = binary.LittleEndian

func client(t *testing.T, p *logixtest.PLC, route string, timeout time.Duration) *logix.Client {
	c := logix.NewClient(func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", p.Addr()) }, route, timeout)
	t.Cleanup(c.Close)
	return c
}

func plc(t *testing.T, o logixtest.Options) (*logixtest.PLC, *logix.Client) {
	if o.Route == "" {
		o.Route = logix.Slot(0)
	}
	p := logixtest.New(t, o)
	return p, client(t, p, o.Route, 200*time.Millisecond)
}

func tag(t testing.TB, address string, change ...func(*logix.Tag)) logix.Tag {
	a, err := logix.ParseAddress(address)
	require.NoError(t, err)
	out := logix.Tag{Name: address, Address: a, Type: logix.Auto, Count: 1, Scale: 1}
	for _, f := range change {
		f(&out)
	}
	require.NoError(t, out.Check())
	return out
}

func count(n int) func(*logix.Tag)     { return func(t *logix.Tag) { t.Count = n } }
func typ(s string) func(*logix.Tag)    { return func(t *logix.Tag) { t.Type = s } }
func scale(f float64) func(*logix.Tag) { return func(t *logix.Tag) { t.Scale = f } }

func text(size int, s string) []byte {
	return append(append(le.AppendUint32(nil, uint32(len(s))), s...), make([]byte, size-4-len(s))...)
}

func ints(n int) []byte {
	var out []byte
	for i := range n {
		out = le.AppendUint32(out, uint32(i))
	}
	return out
}

// Every type, on a connection with large requests, with small ones, and to a
// controller without packets.
func TestWriteAndReadEveryType(t *testing.T) {
	for name, o := range map[string]logixtest.Options{"large": {}, "small": {NoLarge: true}, "single": {NoLarge: true, NoPackets: true}} {
		t.Run(name, func(t *testing.T) {
			p, c := plc(t, o)
			zero := func(n int) []byte { return make([]byte, n) }
			var tags []logix.Tag
			var writes []logix.Write
			want := map[string]any{}
			add := func(value any, address string, change ...func(*logix.Tag)) {
				tg := tag(t, address, change...)
				tags, want[address] = append(tags, tg), value
				writes = append(writes, logix.Write{Tag: tg, Value: value})
			}
			for name, v := range map[string]struct {
				code  uint16
				size  int
				value any
			}{
				"Bool": {0xc1, 1, true}, "Sint": {0xc2, 1, -128.0}, "Int": {0xc3, 2, -2.0}, "Dint": {0xc4, 4, -70000.0}, "Lint": {0xc5, 8, int64(math.MinInt64)},
				"Usint": {0xc6, 1, 255.0}, "Uint": {0xc7, 2, 65535.0}, "Udint": {0xc8, 4, 4294967295.0}, "Ulint": {0xc9, 8, uint64(math.MaxUint64)},
				"Real": {0xca, 4, 23.1}, "Lreal": {0xcb, 8, 1e-200},
			} {
				p.Set(name, v.code, v.size, zero(v.size)...)
				add(v.value, name)
			}
			p.Set("Program:Main.Speed", 0xc3, 2, zero(2)...)
			add(12.3, "Program:Main.Speed", scale(0.1))
			p.SetStructure("Order", 0x0fce, 88, zero(88)...)
			add("Müller 7", "Order")
			p.SetStructure("Short", 0x1111, 24, zero(24)...)
			p.Set("Short.DATA", 0xc2, 1, zero(20)...)
			add("exactly twenty chars", "Short", typ(logix.String))
			p.SetStructure("Texts", 0x0fce, 88, zero(20*88)...)
			add(append(slicesOf("a", 19), "b"), "Texts", count(20))
			p.SetStructure("Motor", 0x2222, 600, zero(600)...)
			add([]byte(strings.Repeat("xyz", 200)), "Motor", typ(logix.Raw))
			p.Set("Flags", 0xd3, 4, 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff)
			add(true, "Flags[35]")
			add([]any{false, true, false, true}, "Flags[62]", count(4))
			p.Set("List", 0xc4, 4, zero(4*3000)...)
			numbers := make([]any, 2000)
			for i := range numbers {
				numbers[i] = float64(-i)
			}
			add(numbers, "List[1000]", count(2000))
			p.Set("Word", 0xc4, 4, 0xff, 0xff, 0xff, 0xff)
			add(false, "Word.31")
			p.Set("Micro", 0xda, 1, zero(9)...)

			require.NoError(t, c.WriteTags(t.Context(), writes))
			got, err := c.ReadTags(t.Context(), tags)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			assert.Equal(t, []byte{0xff, 0xff, 0xff, 0x7f}, p.Get("Word"), "other bits stay")
			assert.Equal(t, []byte{0xff, 0xff, 0xff, 0xff, 8, 0, 0, 0x80, 0xfe, 0xff, 0xff, 0xff}, p.Get("Flags"))
			assert.Equal(t, 1, p.Accepted())
			assert.LessOrEqual(t, p.Largest(), map[bool]int{false: 4000, true: 500}[o.NoLarge])
			got, err = c.ReadTags(t.Context(), tags[:1])
			require.NoError(t, err)
			assert.Len(t, got, 1)
		})
	}
}

func slicesOf(s string, n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestPackets(t *testing.T) {
	p, c := plc(t, logixtest.Options{NoLarge: true})
	var tags []logix.Tag
	for i := range 100 {
		name := "Tag_" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		p.Set(name, 0xc4, 4, byte(i), 0, 0, 0)
		tags = append(tags, tag(t, name))
	}
	for range 2 {
		values, err := c.ReadTags(t.Context(), tags)
		require.NoError(t, err)
		assert.Len(t, values, 100)
		assert.Equal(t, 99.0, values[tags[99].Name])
	}
	p.Requests()
	_, err := c.ReadTags(t.Context(), tags)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(p.Requests()), 5, "known tags are packed closely")
	assert.LessOrEqual(t, p.Largest(), 500)
}

func TestMicro800(t *testing.T) {
	p := logixtest.New(t, logixtest.Options{NoLarge: true, NoPackets: true})
	c := client(t, p, "", 200*time.Millisecond)
	p.Set("Mask", 0xd3, 4, 5, 0, 0, 0, 9, 0, 0, 0)
	p.Set("Flags", 0xc1, 1, 0, 1, 0)
	p.Set("Order", 0xda, 1, 3, 'A', '-', '1')
	p.Set("B", 0xc1, 1, 0)
	values, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "Mask[1]"), tag(t, "Flags[1]"), tag(t, "B")})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"Mask[1]": 9.0, "Flags[1]": true, "B": false}, values)
	require.NoError(t, c.WriteTags(t.Context(), []logix.Write{{Tag: tag(t, "Flags[2]"), Value: 1.0}, {Tag: tag(t, "Mask[0]"), Value: 7.0}}))
	assert.Equal(t, []byte{0, 1, 1}, p.Get("Flags"))
	for _, r := range p.Requests() {
		assert.False(t, r.Has(0x0a))
	}
}

func TestWhatCannotBeRead(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 1, 0, 0, 0)
	p.Set("Real", 0xca, 4, 0, 0, 0xc0, 0x7f)
	p.Set("Odd", 0x99, 4, 0, 0, 0, 0)
	p.Set("Flags", 0xd3, 4, 0, 0, 0, 0)
	p.SetStructure("Motor", 0x2222, 8, 200, 0, 0, 0, 0, 0, 0, 0)
	values, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "Real"), tag(t, "A.0"), tag(t, "A.1")})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"Real": nil, "A.0": true, "A.1": false}, values)
	for want, tg := range map[string]logix.Tag{
		"no such tag": tag(t, "Nix"), "end of the array": tag(t, "A", count(2)), "type (99) is not supported": tag(t, "Odd"),
		"add the member": tag(t, "Motor"), "not made like STRING": tag(t, "Motor", typ(logix.String)), "not a text": tag(t, "A", typ(logix.String)),
		"no bit 32": tag(t, "A.32"), "no bit 1": tag(t, "Real.1"), "beyond the end": tag(t, "Flags[32]"), "are not available": tag(t, "Flags[1]", typ(logix.Raw)),
	} {
		values, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A"), tg})
		assert.ErrorContains(t, err, want)
		assert.ErrorContains(t, err, "reading "+tg.Name)
		assert.Nil(t, values)
	}
	assert.Equal(t, 1, p.Accepted(), "the connection is still good")
}

func TestNothingIsWrittenIfOneValueIsWrong(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc3, 2, 0, 0, 0, 0)
	p.Set("Run", 0xc1, 1, 0)
	p.Set("Flags", 0xd3, 4, 0, 0, 0, 0)
	p.SetStructure("Order", 0x0fce, 88, make([]byte, 88)...)
	p.SetStructure("Short", 0x1111, 24, make([]byte, 24)...)
	p.Set("Short.DATA", 0xc2, 1, make([]byte, 18)...)
	p.SetStructure("Motor", 0x2222, 8, make([]byte, 8)...)
	good := logix.Write{Tag: tag(t, "A"), Value: 5.0}
	for name, w := range map[string]logix.Write{
		"range": {Tag: tag(t, "A"), Value: 40000.0}, "text": {Tag: tag(t, "A"), Value: "x"}, "half": {Tag: tag(t, "Run"), Value: 0.5}, "number as text": {Tag: tag(t, "Order"), Value: 5.0},
		"long": {Tag: tag(t, "Order"), Value: strings.Repeat("x", 83)}, "a little too long": {Tag: tag(t, "Short", typ(logix.String)), Value: strings.Repeat("x", 19)},
		"character": {Tag: tag(t, "Order"), Value: "5 €"}, "structure": {Tag: tag(t, "Motor"), Value: "x"}, "bytes": {Tag: tag(t, "Motor", typ(logix.Raw)), Value: []byte{1}},
		"list": {Tag: tag(t, "A", count(2)), Value: []any{1.0}}, "in a list": {Tag: tag(t, "A", count(2)), Value: []any{1.0, "x"}}, "unknown": {Tag: tag(t, "Nix"), Value: 1.0},
		"bit": {Tag: tag(t, "A.16"), Value: true}, "flags": {Tag: tag(t, "Flags[1]"), Value: "x"}, "nil": {Tag: tag(t, "A"), Value: nil},
	} {
		p.Requests()
		assert.Error(t, c.WriteTags(t.Context(), []logix.Write{good, w}), name)
		for _, r := range p.Requests() {
			assert.False(t, r.Has(0x4d, 0x53, 0x4e), name)
		}
	}
	require.NoError(t, c.WriteTags(t.Context(), []logix.Write{good, {Tag: tag(t, "Short", typ(logix.String)), Value: strings.Repeat("x", 18)}}))
	assert.Equal(t, []byte{5, 0, 0, 0}, p.Get("A"))
	assert.Equal(t, 1, p.Accepted())
}

func TestRefusedWrites(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 0, 0, 0, 0)
	p.Set("B", 0xc4, 4, 0, 0, 0, 0)
	writes := []logix.Write{{Tag: tag(t, "A"), Value: 1.0}, {Tag: tag(t, "B"), Value: 2.0}}
	require.NoError(t, c.WriteTags(t.Context(), writes))
	p.Set("B", 0xc3, 2, 0, 0) // a new program
	err := c.WriteTags(t.Context(), writes)
	assert.ErrorContains(t, err, "writing B: the type does not match")
	assert.ErrorContains(t, err, "1 of 2")
	assert.NotContains(t, err.Error(), "may have carried out")
	require.NoError(t, c.WriteTags(t.Context(), writes), "the type is asked for again")
	assert.Equal(t, []byte{2, 0}, p.Get("B"))
}

func TestReconnect(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 1, 0, 0, 0)
	read := func() error { _, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")}); return err }
	require.NoError(t, read())
	p.Disconnect()
	require.NoError(t, read())
	assert.Equal(t, 2, p.Accepted())

	hangup := true
	p.OnRequest(func(logixtest.Request) logixtest.Answer {
		h := hangup
		hangup = false
		return logixtest.Answer{Hangup: h}
	})
	require.NoError(t, read(), "a read is repeated once")

	write := []logix.Write{{Tag: tag(t, "A"), Value: 5.0}}
	require.NoError(t, c.WriteTags(t.Context(), write))
	p.OnRequest(func(r logixtest.Request) logixtest.Answer { return logixtest.Answer{Hangup: r.Has(0x4d)} })
	p.Requests()
	assert.ErrorContains(t, c.WriteTags(t.Context(), write), "may have carried out")
	assert.Len(t, p.Requests(), 1, "a write is not repeated")
}

func TestNoAnswerAndLateAnswer(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 1, 0, 0, 0)
	p.Set("B", 0xc4, 4, 2, 0, 0, 0)
	p.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Delay: 250 * time.Millisecond} })
	_, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	assert.ErrorIs(t, err, logix.ErrNoAnswer)
	p.OnRequest(nil)
	values, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "B")})
	require.NoError(t, err)
	assert.Equal(t, 2.0, values["B"])
}

func TestDamagedAnswers(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 1, 0, 0, 0)
	for _, raw := range [][]byte{
		{}, {0xcc}, {0xcd, 0, 0, 0}, {0xcc, 0, 0, 5}, {0xcc, 0, 0, 0}, {0xcc, 0, 0, 0, 0xc4}, {0xcc, 0, 0, 0, 0xc4, 0}, {0xcc, 0, 0, 0, 0xc4, 0, 1}, {0xcc, 0, 0, 0, 0xa0, 2, 1},
		{0xcc, 0, 0, 0, 0xc4, 0, 1, 0, 0, 0, 0, 0}, {0xcc, 0, 6, 0},
	} {
		if len(raw) == 0 {
			raw = []byte{0}
		}
		p.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Raw: raw} })
		_, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
		assert.ErrorIs(t, err, logix.ErrDamaged, "%x", raw)
	}
	for _, raw := range [][]byte{{0x8a, 0, 0, 0}, {0x8a, 0, 0, 0, 1, 0, 4, 0}, {0x8a, 0, 0, 0, 2, 0, 6, 0, 200, 0}, {0x8a, 0, 0, 0, 2, 0, 6, 0, 2, 0}, {0x8a, 0, 0, 0, 2, 0, 0, 0, 0, 0}} {
		p.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Raw: raw} })
		_, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A"), tag(t, "B")})
		assert.ErrorIs(t, err, logix.ErrDamaged, "%x", raw)
	}
}

func TestWhoIsNoController(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("HTTP/1.1 400 Bad Request\r\nServer: x\r\n\r\n"))
		}
	}()
	c := logix.NewClient(func(ctx context.Context) (net.Conn, error) { return net.Dial("tcp", ln.Addr().String()) }, "", 200*time.Millisecond)
	defer c.Close()
	_, err = c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	assert.ErrorIs(t, err, logix.ErrNotConnected)
	assert.ErrorContains(t, err, "not EtherNet/IP")
}

func TestWrongSlot(t *testing.T) {
	p := logixtest.New(t, logixtest.Options{Route: logix.Slot(2)})
	c := client(t, p, logix.Slot(0), 200*time.Millisecond)
	_, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	assert.ErrorIs(t, err, logix.ErrNotConnected)
	assert.ErrorContains(t, err, "nothing at this slot")
	accepted := p.Accepted()
	_, err = c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	assert.Error(t, err)
	assert.Equal(t, accepted, p.Accepted(), "not tried again at once")
}

func TestCloseTellsTheController(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("A", 0xc4, 4, 1, 0, 0, 0)
	_, err := c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	require.NoError(t, err)
	assert.Equal(t, 1, p.Open())
	c.Close()
	assert.Eventually(t, func() bool { return p.Open() == 0 }, time.Second, time.Millisecond)
	_, err = c.ReadTags(t.Context(), []logix.Tag{tag(t, "A")})
	assert.Error(t, err)
}

func TestCancellation(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.OnRequest(func(logixtest.Request) logixtest.Answer { return logixtest.Answer{Silent: true} })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.ReadTags(ctx, []logix.Tag{tag(t, "A")})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 150*time.Millisecond)
}

func TestManyAtOnce(t *testing.T) {
	p, c := plc(t, logixtest.Options{})
	p.Set("List", 0xc4, 4, ints(50)...)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := tag(t, "List[0]")
			a.Address, _ = logix.ParseAddress("List[" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "]")
			values, err := c.ReadTags(t.Context(), []logix.Tag{a})
			assert.NoError(t, err)
			assert.Equal(t, float64(i), values["List[0]"])
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, p.Accepted())
}
