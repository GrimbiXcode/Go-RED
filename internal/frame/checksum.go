package frame

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"slices"
)

// Checksums at the end of a frame.
const (
	NoChecksum  = ""
	CRC16Modbus = "crc16-modbus"
	CRC16CCITT  = "crc16-ccitt"  // starts with 0xFFFF, also called CCITT-FALSE
	CRC16XModem = "crc16-xmodem" // the same, starts with 0
	CRC32       = "crc32"
	CRC8        = "crc8"
	Sum8        = "sum8"
	XOR8        = "xor8"
	LRC         = "lrc" // sum8 as a negative number
)

type checksum struct {
	size   int
	little bool // as usual sent with the lowest byte first
	sum    func([]byte) uint32
}

var checksums = map[string]checksum{
	CRC16Modbus: {2, true, func(data []byte) uint32 {
		crc := uint16(0xFFFF)
		for _, b := range data {
			crc ^= uint16(b)
			for range 8 {
				if crc&1 != 0 {
					crc = crc>>1 ^ 0xA001
				} else {
					crc >>= 1
				}
			}
		}
		return uint32(crc)
	}},
	CRC16CCITT:  {2, false, func(data []byte) uint32 { return crc(data, 16, 0x1021, 0xFFFF) }},
	CRC16XModem: {2, false, func(data []byte) uint32 { return crc(data, 16, 0x1021, 0) }},
	CRC8:        {1, false, func(data []byte) uint32 { return crc(data, 8, 0x07, 0) }},
	CRC32:       {4, false, crc32.ChecksumIEEE},
	Sum8:        {1, false, func(data []byte) uint32 { return uint32(sum(data)) }},
	LRC:         {1, false, func(data []byte) uint32 { return uint32(-sum(data)) }},
	XOR8: {1, false, func(data []byte) uint32 {
		var x byte
		for _, b := range data {
			x ^= b
		}
		return uint32(x)
	}},
}

func sum(data []byte) (s byte) {
	for _, b := range data {
		s += b
	}
	return s
}

// crc is a CRC of 8 or 16 bits that takes the highest bit first.
func crc(data []byte, bits int, poly, crc uint32) uint32 {
	top := uint32(1) << (bits - 1)
	for _, b := range data {
		crc ^= uint32(b) << (bits - 8)
		for range 8 {
			if crc&top != 0 {
				crc = crc<<1 ^ poly
			} else {
				crc <<= 1
			}
		}
	}
	return crc & (top<<1 - 1)
}

// Orders of a checksum.
const (
	AsUsual   = "" // lowest byte first for CRC16Modbus, highest for the others
	HighFirst = "high"
	LowFirst  = "low"
)

// Checksum is the check at the end of a frame.
type Checksum struct {
	Method string
	Order  string
	From   int // the first byte that counts
}

func (c Checksum) check() error {
	if _, ok := checksums[c.Method]; !ok && c.Method != NoChecksum {
		return fmt.Errorf("unknown checksum %q", c.Method)
	}
	if c.Order != AsUsual && c.Order != HighFirst && c.Order != LowFirst {
		return fmt.Errorf("unknown order of the checksum %q", c.Order)
	}
	if c.From < 0 {
		return fmt.Errorf("the checksum cannot start before the first byte")
	}
	return nil
}

func (c Checksum) of(data []byte) ([]byte, error) {
	method := checksums[c.Method]
	if c.From > len(data) {
		return nil, fmt.Errorf("the checksum starts at byte %d, there are only %d", c.From, len(data))
	}
	out := binary.BigEndian.AppendUint32(nil, method.sum(data[c.From:]))[4-method.size:]
	if c.Order == LowFirst || c.Order == AsUsual && method.little {
		slices.Reverse(out)
	}
	return out, nil
}

// split takes the checksum off data and verifies it.
func (c Checksum) split(data []byte) ([]byte, error) {
	if c.Method == NoChecksum {
		return data, nil
	}
	at := len(data) - checksums[c.Method].size
	if at < 0 {
		return nil, fmt.Errorf("%d bytes are too few for the checksum", len(data))
	}
	want, err := c.of(data[:at])
	if err != nil {
		return nil, err
	}
	if !slices.Equal(want, data[at:]) {
		return nil, fmt.Errorf("the checksum is wrong: %x came, %x is right", data[at:], want)
	}
	return data[:at], nil
}

func (c Checksum) add(data []byte) ([]byte, error) {
	if c.Method == NoChecksum {
		return data, nil
	}
	sum, err := c.of(data)
	return append(data, sum...), err
}
