package modbus_test

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/modbus/modbustest"
)

func client(t testing.TB, d *modbustest.Device, rtu bool, baud int) *modbus.Client {
	line := modbus.NewLine(func(ctx context.Context) (io.ReadWriteCloser, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", d.Address())
		if err != nil {
			return nil, err
		}
		return conn, nil
	}, rtu, baud)
	t.Cleanup(line.Close)
	return &modbus.Client{Line: line, Unit: 7, Timeout: 150 * time.Millisecond}
}

// each runs a test with the three kinds of lines; the last behaves like a
// serial port, whose connection stays when an answer is missing.
func each(t *testing.T, test func(t *testing.T, d *modbustest.Device, c *modbus.Client)) {
	for name, kind := range map[string]struct {
		rtu  bool
		baud int
	}{"tcp": {}, "rtu over tcp": {rtu: true}, "serial": {rtu: true, baud: 115200}} {
		t.Run(name, func(t *testing.T) {
			d := modbustest.New(t, kind.rtu)
			test(t, d, client(t, d, kind.rtu, kind.baud))
		})
	}
}

func TestReadAndWrite(t *testing.T) {
	ctx := context.Background()
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		d.Set(modbus.Holding, 10, 1, 2, 0xffff)
		d.Set(modbus.Input, 0, 42)
		d.Set(modbus.Discrete, 3, 1, 0, 0, 0, 0, 0, 0, 0, 1)
		data, err := c.ReadRegisters(ctx, modbus.Holding, 10, 3)
		require.NoError(t, err)
		assert.Equal(t, []byte{0, 1, 0, 2, 0xff, 0xff}, data)
		data, err = c.ReadRegisters(ctx, modbus.Input, 0, 1)
		require.NoError(t, err)
		assert.Equal(t, []byte{0, 42}, data)
		bits, err := c.ReadBits(ctx, modbus.Discrete, 3, 9)
		require.NoError(t, err)
		assert.Equal(t, []bool{true, false, false, false, false, false, false, false, true}, bits)
		data, err = c.ReadRegisters(ctx, modbus.Holding, 0, modbus.MaxReadRegisters)
		require.NoError(t, err)
		assert.Len(t, data, 250)
		d.Requests()

		require.NoError(t, c.WriteRegisters(ctx, 20, []byte{1, 2}))
		require.NoError(t, c.WriteRegisters(ctx, 21, []byte{3, 4, 5, 6}))
		require.NoError(t, c.WriteCoils(ctx, 5, []bool{true}))
		require.NoError(t, c.WriteCoils(ctx, 6, []bool{true, false, true, true, true, true, true, true, true}))
		require.NoError(t, c.WriteBit(ctx, 20, 15, true))
		require.NoError(t, c.WriteBit(ctx, 20, 1, false))
		assert.Equal(t, []uint16{0x8100, 0x0304, 0x0506}, d.Get(modbus.Holding, 20, 3))
		assert.Equal(t, []uint16{1, 1, 0, 1, 1, 1, 1, 1, 1, 1, 0}, d.Get(modbus.Coil, 5, 11))
		c.Multiple = true
		require.NoError(t, c.WriteRegisters(ctx, 20, []byte{0, 9}))
		require.NoError(t, c.WriteCoils(ctx, 5, []bool{false}))
		var functions []byte
		for _, r := range d.Requests() {
			assert.EqualValues(t, 7, r.Unit)
			functions = append(functions, r.Function)
		}
		assert.Equal(t, []byte{6, 16, 5, 15, 22, 22, 16, 15}, functions)
		assert.Equal(t, 1, d.Accepted(), "one connection for everything")
	})
}

func TestRequestsShareTheLineInTurn(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		for i := range 50 {
			d.Set(modbus.Holding, i, uint16(i))
		}
		c.Timeout = 5 * time.Second
		var wg sync.WaitGroup
		for i := range 50 {
			wg.Go(func() {
				data, err := c.ReadRegisters(context.Background(), modbus.Holding, i, 1)
				assert.NoError(t, err)
				assert.Equal(t, []byte{0, byte(i)}, data)
			})
		}
		wg.Wait()
	})
}

func TestRefusalIsNotRepeatedUnlessBusy(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		c.Retries = 3
		d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Exception: 2} })
		_, err := c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		assert.Equal(t, modbus.Exception(2), err)
		assert.EqualError(t, err, "the device has no such address (exception 2)")
		assert.Len(t, d.Requests(), 1)

		n := 0
		d.OnRequest(func(modbustest.Request) modbustest.Answer {
			n++
			if n < 3 {
				return modbustest.Answer{Exception: 6}
			}
			return modbustest.Answer{}
		})
		require.NoError(t, c.WriteRegisters(context.Background(), 0, []byte{0, 5}), "a busy device has not carried it out")
		assert.Len(t, d.Requests(), 3)
	})
}

func TestNoAnswer(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		c.Retries = 1
		d.Set(modbus.Holding, 0, 5)
		n := 0
		d.OnRequest(func(modbustest.Request) modbustest.Answer { n++; return modbustest.Answer{Silent: n == 1} })
		data, err := c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		require.NoError(t, err, "the second attempt")
		assert.Equal(t, []byte{0, 5}, data)
		assert.Len(t, d.Requests(), 2)

		d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Silent: true} })
		err = c.WriteRegisters(context.Background(), 0, []byte{0, 1})
		assert.ErrorIs(t, err, modbus.ErrNoAnswer)
		assert.ErrorContains(t, err, "may have carried out the write")
		assert.Len(t, d.Requests(), 1, "a write is not repeated")
		assert.Equal(t, []uint16{1}, d.Get(modbus.Holding, 0, 1))

		_, err = c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		assert.ErrorIs(t, err, modbus.ErrNoAnswer)
		assert.Len(t, d.Requests(), 1, "a device that is away gets one attempt")
	})
}

// The answer to a request that timed out must not be taken for the next one.
func TestLateAnswerIsNotMistaken(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		d.Set(modbus.Holding, 0, 111, 222)
		d.OnRequest(func(r modbustest.Request) modbustest.Answer {
			if r.Address == 0 {
				return modbustest.Answer{Delay: c.Timeout + 40*time.Millisecond}
			}
			return modbustest.Answer{}
		})
		_, err := c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		require.ErrorIs(t, err, modbus.ErrNoAnswer)
		data, err := c.ReadRegisters(context.Background(), modbus.Holding, 1, 1)
		require.NoError(t, err)
		assert.Equal(t, []byte{0, 222}, data)
	})
}

func TestDamagedAnswer(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Damaged: true} })
		_, err := c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		assert.Error(t, err)
		d.OnRequest(nil)
		_, err = c.ReadRegisters(context.Background(), modbus.Holding, 0, 1)
		assert.NoError(t, err, "the next one is fine")
	})
}

func TestReconnect(t *testing.T) {
	d := modbustest.New(t, false)
	c := client(t, d, false, 0)
	ctx := context.Background()
	require.NoError(t, c.WriteRegisters(ctx, 0, []byte{0, 1}))
	d.Disconnect() // devices close idle connections
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, c.WriteRegisters(ctx, 0, []byte{0, 2}), "nothing was lost, so there is no error")
	assert.Equal(t, 2, d.Accepted())

	d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Hangup: true} })
	err := c.WriteRegisters(ctx, 0, []byte{0, 3})
	assert.ErrorContains(t, err, "may have carried out")
	d.OnRequest(nil)
	require.NoError(t, c.WriteRegisters(ctx, 0, []byte{0, 4}))
}

func TestNotConnected(t *testing.T) {
	dials := 0
	line := modbus.NewLine(func(context.Context) (io.ReadWriteCloser, error) { dials++; return nil, io.ErrClosedPipe }, false, 0)
	c := &modbus.Client{Line: line, Timeout: time.Second, Retries: 5}
	for range 3 {
		err := c.WriteRegisters(context.Background(), 0, []byte{0, 1})
		assert.ErrorIs(t, err, modbus.ErrNotConnected)
		assert.ErrorIs(t, err, io.ErrClosedPipe)
		assert.NotContains(t, err.Error(), "may have")
	}
	assert.Equal(t, 1, dials, "not one attempt per request")
	line.Close()
	assert.ErrorIs(t, c.WriteRegisters(context.Background(), 0, []byte{0, 1}), modbus.ErrNotConnected)
}

func TestCancelAndClose(t *testing.T) {
	each(t, func(t *testing.T, d *modbustest.Device, c *modbus.Client) {
		c.Timeout = time.Minute
		d.OnRequest(func(modbustest.Request) modbustest.Answer { return modbustest.Answer{Silent: true} })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		first := make(chan error, 1)
		go func() { _, err := c.ReadBits(ctx, modbus.Coil, 0, 1); first <- err }()
		_, err := c.ReadBits(ctx, modbus.Coil, 0, 1)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorIs(t, <-first, context.DeadlineExceeded)

		go func() { _, err := c.ReadBits(context.Background(), modbus.Coil, 0, 1); first <- err }()
		time.Sleep(150 * time.Millisecond)
		c.Line.Close()
		select {
		case err := <-first:
			assert.Error(t, err)
		case <-time.After(time.Second):
			t.Fatal("Close did not end the request")
		}
	})
}

func req(function byte, address, number int) modbustest.Request {
	return modbustest.Request{Unit: 7, Function: function, Address: address, Number: number}
}

func TestReadTags(t *testing.T) {
	d := modbustest.New(t, false)
	c := client(t, d, false, 0)
	d.Set(modbus.Holding, 0, 230, 0xffff, 0x0001, 0x0000)
	d.Set(modbus.Holding, 10, 0x4248, 0)
	d.Set(modbus.Coil, 1, 1)
	tag := func(name, area string, address int, typ string) modbus.Tag {
		return modbus.Tag{Name: name, Area: area, Address: address, Type: typ, Scale: 1, Order: modbus.ABCD}
	}
	voltage := tag("voltage", modbus.Holding, 0, modbus.Uint16)
	voltage.Scale = 0.1
	tags := []modbus.Tag{
		tag("on", modbus.Coil, 1, ""), tag("power", modbus.Holding, 10, modbus.Float32), tag("minus", modbus.Holding, 1, modbus.Int16),
		voltage, tag("energy", modbus.Holding, 2, modbus.Uint32), tag("off", modbus.Coil, 0, ""),
	}
	want := map[string]any{"on": true, "off": false, "power": 50.0, "minus": -1.0, "voltage": 23.0, "energy": 65536.0}
	values, err := c.Read(context.Background(), tags, 125, 0)
	require.NoError(t, err)
	assert.Equal(t, want, values)
	assert.Equal(t, []modbustest.Request{req(1, 0, 2), req(3, 0, 4), req(3, 10, 2)}, d.Requests())

	values, err = c.Read(context.Background(), tags, 125, 6)
	require.NoError(t, err)
	assert.Equal(t, want, values)
	assert.Equal(t, []modbustest.Request{req(1, 0, 2), req(3, 0, 12)}, d.Requests())

	_, err = c.Read(context.Background(), tags, 3, 0)
	require.NoError(t, err)
	assert.Equal(t, []modbustest.Request{req(1, 0, 2), req(3, 0, 2), req(3, 2, 2), req(3, 10, 2)}, d.Requests(), "a value is never read in two parts")

	d.OnRequest(func(r modbustest.Request) modbustest.Answer {
		return modbustest.Answer{Exception: map[bool]byte{true: 2}[r.Address == 10]}
	})
	_, err = c.Read(context.Background(), tags, 125, 0)
	assert.EqualError(t, err, "reading power: the device has no such address (exception 2)")
}
