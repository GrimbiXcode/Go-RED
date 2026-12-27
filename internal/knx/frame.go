package knx

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Services of KNXnet/IP.
const (
	connectRequest     = 0x0205
	connectResponse    = 0x0206
	stateRequest       = 0x0207
	stateResponse      = 0x0208
	disconnectRequest  = 0x0209
	disconnectResponse = 0x020a
	tunnelRequest      = 0x0420
	tunnelAck          = 0x0421
	routingIndication  = 0x0530
	routingLost        = 0x0531
	routingBusy        = 0x0532
)

const (
	headerSize = 6
	maxPacket  = 1024
)

// packet returns a KNXnet/IP packet.
func packet(service uint16, body ...byte) []byte {
	b := append(make([]byte, 0, headerSize+len(body)), headerSize, 0x10)
	b = binary.BigEndian.AppendUint16(b, service)
	b = binary.BigEndian.AppendUint16(b, uint16(headerSize+len(body)))
	return append(b, body...)
}

// unpack returns the service and the body of a packet.
func unpack(b []byte) (service uint16, body []byte, err error) {
	if len(b) < headerSize || b[0] != headerSize || b[1] != 0x10 {
		return 0, nil, errors.New("this is not KNXnet/IP")
	}
	if size := int(binary.BigEndian.Uint16(b[4:])); size != len(b) {
		return 0, nil, fmt.Errorf("the packet has %d bytes and says %d", len(b), size)
	}
	return binary.BigEndian.Uint16(b[2:]), b[headerSize:], nil
}

// Kinds of telegrams.
const (
	Read     = "read"
	Response = "response"
	Write    = "write"
)

// Event is a telegram to a group address.
type Event struct {
	Group  Group
	Source Individual
	Kind   string // Read, Response or Write
	Data   Data   // not for Read
}

// Codes of cEMI messages.
const (
	dataRequest    = 0x11
	dataIndication = 0x29
	dataConfirm    = 0x2e
)

// maxData is the longest value of a telegram that is not an extended one.
const maxData = 14

// message returns the cEMI message for a telegram.
func message(code byte, e Event) []byte {
	control := byte(0xbc) // a standard frame with low priority
	payload := []byte{0, 0}
	switch e.Kind {
	case Response:
		payload[1] = 0x40
	case Write:
		payload[1] = 0x80
	}
	if e.Kind != Read {
		if e.Data.Bytes == nil {
			payload[1] |= e.Data.Small & 63
		} else {
			payload = append(payload, e.Data.Bytes...)
		}
	}
	b := []byte{code, 0, control, 0xe0} // a group address, 6 hops
	b = binary.BigEndian.AppendUint16(b, uint16(e.Source))
	b = binary.BigEndian.AppendUint16(b, uint16(e.Group))
	return append(append(b, byte(len(payload)-1)), payload...)
}

// parse reads a cEMI message. ok is false for one that is not a telegram to
// a group address, like those for programming devices.
func parse(b []byte) (code byte, e Event, failed, ok bool) {
	if len(b) < 2 {
		return 0, e, false, false
	}
	code = b[0]
	start := 2 + int(b[1]) // after additional information
	if code != dataRequest && code != dataIndication && code != dataConfirm || len(b) < start+9 {
		return code, e, false, false
	}
	b = b[start:]
	failed = b[0]&1 != 0
	e.Source, e.Group = Individual(binary.BigEndian.Uint16(b[2:])), Group(binary.BigEndian.Uint16(b[4:]))
	size, payload := int(b[6]), b[7:]
	if b[1]&0x80 == 0 || size == 0 || len(payload) != size+1 || payload[0]&0xfc != 0 {
		return code, e, failed, false
	}
	switch (uint16(payload[0])<<8 | uint16(payload[1])) & 0x3c0 {
	case 0:
		e.Kind = Read
		return code, e, failed, true
	case 0x40:
		e.Kind = Response
	case 0x80:
		e.Kind = Write
	default:
		return code, e, failed, false
	}
	if size == 1 {
		e.Data.Small = payload[1] & 63
	} else {
		e.Data.Bytes = append([]byte(nil), payload[2:]...)
	}
	return code, e, failed, true
}
