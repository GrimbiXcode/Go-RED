// Package knx talks to KNX installations over KNXnet/IP: through a gateway
// (tunnelling, over UDP or TCP) or with the routers of the network
// (routing). It reads, writes and watches group addresses and turns the
// datapoint types into plain values.
package knx

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Group is a group address.
type Group uint16

// Individual is the address of a device.
type Individual uint16

func (g Group) String() string { return fmt.Sprintf("%d/%d/%d", g>>11, g>>8&7, g&0xff) }

func (i Individual) String() string { return fmt.Sprintf("%d.%d.%d", i>>12, i>>8&15, i&0xff) }

// numbers reads numbers with a separator, each up to its limit.
func numbers(s, separator string, limits ...uint64) ([]uint16, bool) {
	parts := strings.Split(strings.TrimSpace(s), separator)
	if len(parts) != len(limits) {
		return nil, false
	}
	list := make([]uint16, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n > limits[i] {
			return nil, false
		}
		list[i] = uint16(n)
	}
	return list, true
}

// ParseGroup reads a group address with three levels, two or none.
func ParseGroup(s string) (Group, error) {
	var g Group
	if n, ok := numbers(s, "/", 31, 7, 255); ok {
		g = Group(n[0]<<11 | n[1]<<8 | n[2])
	} else if n, ok := numbers(s, "/", 31, 2047); ok {
		g = Group(n[0]<<11 | n[1])
	} else if n, ok := numbers(s, "/", 65535); ok {
		g = Group(n[0])
	} else {
		return 0, fmt.Errorf("%q is not a group address like 1/2/3", s)
	}
	if g == 0 {
		return 0, errors.New("the group address 0/0/0 is that of all devices")
	}
	return g, nil
}

// ParseIndividual reads the address of a device, like 1.1.250.
func ParseIndividual(s string) (Individual, error) {
	n, ok := numbers(s, ".", 15, 15, 255)
	if !ok || n[0]|n[1]|n[2] == 0 {
		return 0, fmt.Errorf("%q is not the address of a device like 15.15.250", s)
	}
	return Individual(n[0]<<12 | n[1]<<8 | n[2]), nil
}
