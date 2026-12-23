package modbus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// Function codes.
const (
	readCoils      = 1
	readDiscrete   = 2
	readHolding    = 3
	readInput      = 4
	writeCoil      = 5
	writeRegister  = 6
	writeCoils     = 15
	writeRegisters = 16
	maskWrite      = 22
)

// Areas of a device. Coils and discrete inputs are single bits, the others
// registers of 16 bits; coils and holding registers can be written.
const (
	Coil     = "coil"
	Discrete = "discrete"
	Input    = "input"
	Holding  = "holding"
)

// What one request can carry at most.
const (
	MaxReadRegisters  = 125
	MaxReadBits       = 2000
	MaxWriteRegisters = 123
	MaxWriteBits      = 1968
)

var functions = map[string]byte{Coil: readCoils, Discrete: readDiscrete, Holding: readHolding, Input: readInput}

// IsBits reports whether an area consists of bits; ok is false for an
// unknown area.
func IsBits(area string) (bits, ok bool) {
	_, ok = functions[area]
	return area == Coil || area == Discrete, ok
}

// Exception is the refusal of a request by the device.
type Exception byte

const busy Exception = 6

var exceptions = map[Exception]string{
	1: "the device does not know this function", 2: "the device has no such address", 3: "the device does not accept this value",
	4: "the device failed", 5: "the device needs longer for this", 6: "the device is busy", 8: "the memory of the device is damaged",
	10: "the gateway has no path to the device", 11: "the device behind the gateway does not answer",
}

func (e Exception) Error() string {
	text := exceptions[e]
	if text == "" {
		text = "the device refused the request"
	}
	return fmt.Sprintf("%s (exception %d)", text, byte(e))
}

// Client talks to one unit on a line.
type Client struct {
	Line    *Line
	Unit    byte
	Timeout time.Duration // for an answer
	Pause   time.Duration // before a request
	Retries int           // of a request that got no proper answer
	// Multiple uses the functions 15 and 16 also for a single value.
	Multiple bool

	// away: the last request failed. A device that is off gets one attempt
	// per request, so that it does not hold up the others on the line.
	away atomic.Bool
}

// do sends a request, again if that cannot do harm: a write that may have
// arrived is not repeated.
func (c *Client) do(ctx context.Context, pdu []byte, write bool) ([]byte, error) {
	attempts := 1 + c.Retries
	if c.away.Load() {
		attempts = 1
	}
	for attempt := 1; ; attempt++ {
		answer, err := c.Line.Do(ctx, c.Unit, pdu, c.Timeout, c.Pause)
		if err == nil {
			answer, err = check(answer, pdu[0])
		}
		var refused Exception
		var unsent notSentError
		isRefused, isUnsent := errors.As(err, &refused), errors.As(err, &unsent)
		if ctx.Err() == nil {
			c.away.Store(err != nil && !isRefused)
		}
		repeat := err != nil && !isUnsent && !write && !isRefused || isRefused && refused == busy
		if !repeat || attempt >= attempts || ctx.Err() != nil {
			if write && err != nil && !isUnsent && !isRefused {
				err = fmt.Errorf("%w; the device may have carried out the write", err)
			}
			return answer, err
		}
		if isRefused {
			select {
			case <-time.After(settle):
			case <-ctx.Done():
			}
		}
	}
}

func check(answer []byte, function byte) ([]byte, error) {
	switch {
	case len(answer) == 2 && answer[0] == function|0x80:
		return nil, Exception(answer[1])
	case len(answer) < 2 || answer[0] != function:
		return nil, fmt.Errorf("%w: it belongs to another function", ErrDamaged)
	}
	return answer, nil
}

func request(function byte, words ...int) []byte {
	pdu := []byte{function}
	for _, w := range words {
		pdu = binary.BigEndian.AppendUint16(pdu, uint16(w))
	}
	return pdu
}

func (c *Client) read(ctx context.Context, area string, address, count, size int) ([]byte, error) {
	answer, err := c.do(ctx, request(functions[area], address, count), false)
	if err != nil {
		return nil, err
	}
	if int(answer[1]) != size || len(answer) != 2+size {
		return nil, fmt.Errorf("%w: %d bytes instead of %d", ErrDamaged, len(answer)-2, size)
	}
	return answer[2:], nil
}

// ReadRegisters reads up to 125 registers, two bytes each.
func (c *Client) ReadRegisters(ctx context.Context, area string, address, count int) ([]byte, error) {
	return c.read(ctx, area, address, count, 2*count)
}

// ReadBits reads up to 2000 coils or discrete inputs.
func (c *Client) ReadBits(ctx context.Context, area string, address, count int) ([]bool, error) {
	data, err := c.read(ctx, area, address, count, (count+7)/8)
	if err != nil {
		return nil, err
	}
	bits := make([]bool, count)
	for i := range bits {
		bits[i] = data[i/8]>>(i%8)&1 == 1
	}
	return bits, nil
}

// write sends a write and compares the start of the answer, which repeats
// what was written.
func (c *Client) write(ctx context.Context, pdu []byte, repeated int) error {
	answer, err := c.do(ctx, pdu, true)
	if err == nil && !bytes.Equal(answer, pdu[:repeated]) {
		err = fmt.Errorf("%w: the device confirmed something else than was written", ErrDamaged)
	}
	return err
}

// WriteRegisters writes up to 123 holding registers.
func (c *Client) WriteRegisters(ctx context.Context, address int, data []byte) error {
	count := len(data) / 2
	if count == 1 && !c.Multiple {
		return c.write(ctx, append(request(writeRegister, address), data...), 5)
	}
	return c.write(ctx, append(append(request(writeRegisters, address, count), byte(len(data))), data...), 5)
}

// WriteCoils writes up to 1968 coils.
func (c *Client) WriteCoils(ctx context.Context, address int, bits []bool) error {
	if len(bits) == 1 && !c.Multiple {
		value := 0
		if bits[0] {
			value = 0xff00
		}
		return c.write(ctx, request(writeCoil, address, value), 5)
	}
	data := make([]byte, (len(bits)+7)/8)
	for i, bit := range bits {
		if bit {
			data[i/8] |= 1 << (i % 8)
		}
	}
	return c.write(ctx, append(append(request(writeCoils, address, len(bits)), byte(len(data))), data...), 5)
}

// WriteBit changes one bit of a holding register and leaves the others alone.
// The device does that itself, so nothing it changes meanwhile gets lost.
func (c *Client) WriteBit(ctx context.Context, address, bit int, on bool) error {
	and, or := 0xffff&^(1<<bit), 0
	if on {
		or = 1 << bit
	}
	return c.write(ctx, request(maskWrite, address, and, or), 7)
}
