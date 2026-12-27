package logix

import (
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Address is where a value is: the name of a tag with members, an element of
// an array and a bit.
type Address struct {
	text  string
	parts []part
	bit   int // -1 for none
}

type part struct {
	name  string
	index []int
}

// maxAddress is far more than a controller allows for a tag.
const maxAddress = 200

var partPattern = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*(?::[A-Za-z0-9_]+)*)(?:\[\s*(\d{1,9}(?:\s*,\s*\d{1,9}){0,2})\s*\])?$`)

// ParseAddress reads an address as Studio 5000 writes it: Speed,
// Program:Main.Speed, Line[3].Motor.Current, Matrix[1,2], Word.5 or
// Local:1:I.Data.
func ParseAddress(s string) (Address, error) {
	s = strings.TrimSpace(s)
	a := Address{text: s, bit: -1}
	if s == "" {
		return a, errors.New("the address of the tag is missing")
	}
	if len(s) > maxAddress {
		return a, fmt.Errorf("%q is too long", s)
	}
	parts := strings.Split(s, ".")
	if n := len(parts); n > 1 {
		if bit, err := strconv.ParseUint(parts[n-1], 10, 8); err == nil {
			if bit > 63 {
				return a, fmt.Errorf("%q: there is no bit %d", s, bit)
			}
			a.bit, parts = int(bit), parts[:n-1]
		}
	}
	for _, p := range parts {
		m := partPattern.FindStringSubmatch(p)
		if m == nil {
			return a, fmt.Errorf("%q is not the address of a tag like Speed, Program:Main.Speed or Line[3].Current", s)
		}
		next := part{name: m[1]}
		for _, i := range strings.Split(m[2], ",") {
			if i = strings.TrimSpace(i); i != "" {
				n, _ := strconv.Atoi(i) // at most nine digits
				next.index = append(next.index, n)
			}
		}
		a.parts = append(a.parts, next)
	}
	return a, nil
}

func (a Address) String() string { return a.text }

// element returns the index at the end, if there is a single one: only then
// the array may be one of BOOL.
func (a Address) element() (int, bool) {
	index := a.parts[len(a.parts)-1].index
	if len(index) != 1 {
		return 0, false
	}
	return index[0], true
}

// at returns the address with another index at the end.
func (a Address) at(index int) Address {
	parts := append([]part(nil), a.parts...)
	parts[len(parts)-1].index = []int{index}
	a.parts = parts
	return a
}

// member returns the address of a member.
func (a Address) member(name string, index int) Address {
	a.parts = append(append([]part(nil), a.parts...), part{name: name, index: []int{index}})
	return a
}

// path returns the address, without the bit, as the protocol wants it.
func (a Address) path() []byte {
	var out []byte
	for _, p := range a.parts {
		out = append(append(out, 0x91, byte(len(p.name))), p.name...)
		if len(p.name)&1 == 1 {
			out = append(out, 0)
		}
		for _, i := range p.index {
			switch {
			case i <= 0xff:
				out = append(out, 0x28, byte(i))
			case i <= 0xffff:
				out = binary.LittleEndian.AppendUint16(append(out, 0x29, 0), uint16(i))
			default:
				out = binary.LittleEndian.AppendUint32(append(out, 0x2a, 0), uint32(i))
			}
		}
	}
	return out
}

// Slot is the route to the CPU in a slot of the rack.
func Slot(slot int) string { return string([]byte{1, byte(slot)}) }

// ParseRoute reads a route from the device that is connected to the CPU, as
// pairs of a port and what is there: "1,0" is slot 0 of the rack,
// "1,3,2,10.0.0.5,1,0" goes on through the network card in slot 3.
func ParseRoute(s string) (string, error) {
	fields := strings.Split(s, ",")
	if len(fields)%2 != 0 || len(fields) > 16 {
		return "", errors.New("a route is pairs of a port and a slot or address, such as 1,0")
	}
	var out []byte
	for i := 0; i < len(fields); i += 2 {
		port, err := strconv.ParseUint(strings.TrimSpace(fields[i]), 10, 8)
		if err != nil || port < 1 || port > 14 {
			return "", fmt.Errorf("%q is not a port from 1 to 14", fields[i])
		}
		link := strings.TrimSpace(fields[i+1])
		if n, err := strconv.ParseUint(link, 10, 8); err == nil {
			out = append(out, byte(port), byte(n))
			continue
		}
		if len(link) < 3 || len(link) > 64 || !strings.Contains(link, ".") {
			return "", fmt.Errorf("%q is neither a number up to 255 nor an address", link)
		}
		out = append(append(out, 0x10|byte(port), byte(len(link))), link...)
		if len(link)&1 == 1 {
			out = append(out, 0)
		}
	}
	return string(out), nil
}
