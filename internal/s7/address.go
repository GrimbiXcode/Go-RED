package s7

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Area is a kind of memory of a controller.
type Area byte

// Areas that can be read and written.
const (
	Inputs    Area = 0x81
	Outputs   Area = 0x82
	Memory    Area = 0x83 // "M", bit memory
	DataBlock Area = 0x84
)

// The letters of the areas, with the German ones of STEP 7.
var letters = map[byte]Area{'I': Inputs, 'E': Inputs, 'Q': Outputs, 'A': Outputs, 'M': Memory}

// Address is where a value begins.
type Address struct {
	Area Area
	DB   int
	Byte int
	Bit  int
	// size is what the letter in the address says: 'X', 'B', 'W', 'D', or 0
	// for an address with an offset only.
	size byte
	// typ and length are of the notation "DB1,REAL4".
	typ    string
	length int
}

const maxByte = 1<<16 - 1

var (
	dbAddress   = regexp.MustCompile(`^DB(\d{1,5})\.(?:DB([XBWD]))?(\d{1,5})(?:\.(\d))?$`)
	listAddress = regexp.MustCompile(`^DB(\d{1,5}),([A-Z]+)(\d{1,5})(?:\.(\d{1,5}))?$`)
	bitAddress  = regexp.MustCompile(`^([IEQAM])(?:([BWD])(\d{1,5})|(\d{1,5})\.(\d))$`)
)

// ParseAddress reads an address as the engineering tools write it: DB1.DBD4,
// DB1.DBX0.3, the bare offset of a data block (DB1.4 or DB1.4.0), M10.1, IW2,
// QB0, with English or German letters. It also takes the notation of
// node-red-contrib-s7, DB1,REAL4, which has the type in it.
func ParseAddress(text string) (Address, error) {
	s := strings.TrimPrefix(strings.ToUpper(strings.ReplaceAll(text, " ", "")), "%")
	bad := func(why string) (Address, error) { return Address{}, fmt.Errorf("%q: %s", text, why) }
	a := Address{Area: DataBlock}
	var db, at, bit string
	if m := dbAddress.FindStringSubmatch(s); m != nil {
		db, at, bit = m[1], m[3], m[4]
		if m[2] != "" {
			a.size = m[2][0]
		}
	} else if m := listAddress.FindStringSubmatch(s); m != nil {
		db, at = m[1], m[3]
		if a.typ = listTypes[m[2]]; a.typ == "" {
			return bad(fmt.Sprintf("the type %s is not known", m[2]))
		}
		switch {
		case a.typ == Bool:
			if bit = m[4]; len(bit) != 1 {
				return bad("a bit from 0 to 7 is missing")
			}
		case a.typ == Char || a.typ == String:
			a.length, _ = strconv.Atoi(m[4])
			if a.length == 0 && a.typ == Char {
				a.length = 1
			}
		case m[4] != "":
			return bad("arrays are not possible, give every value a name")
		}
	} else if m := bitAddress.FindStringSubmatch(s); m != nil {
		a.Area = letters[m[1][0]]
		if m[2] != "" {
			a.size, at = m[2][0], m[3]
		} else {
			a.size, at, bit = 'X', m[4], m[5]
		}
	} else {
		return bad("this is no address like DB1.DBD4, DB1.DBX0.0, M10.1 or IW2")
	}
	if a.Area == DataBlock {
		if a.DB, _ = strconv.Atoi(db); a.DB < 1 || a.DB > maxByte {
			return bad("there is no data block with this number")
		}
	}
	if a.Byte, _ = strconv.Atoi(at); a.Byte > maxByte {
		return bad("the address is too large")
	}
	if a.size == 'X' && bit == "" {
		return bad("a bit from 0 to 7 is missing")
	}
	if bit != "" {
		if a.size != 'X' && a.size != 0 {
			return bad("only a single bit has a number after the second point")
		}
		if a.Bit = int(bit[0] - '0'); a.Bit > 7 {
			return bad("a byte has the bits 0 to 7")
		}
	}
	return a, nil
}

// listTypes are the types of the notation DB1,REAL4.
var listTypes = map[string]string{
	"X": Bool, "BOOL": Bool, "BIT": Bool, "B": Byte, "BYTE": Byte, "C": Char, "CHAR": Char, "S": String, "STRING": String,
	"I": Int, "INT": Int, "DI": DInt, "DINT": DInt, "W": Word, "WORD": Word, "DW": DWord, "DWORD": DWord, "UINT": UInt, "UDINT": UDInt,
	"R": Real, "REAL": Real, "LR": LReal, "LREAL": LReal, "LI": LInt, "LINT": LInt, "DT": DateAndTime, "DTL": DTL,
}

// Type is the type an address stands for by itself, "" if it does not say.
func (a Address) Type() string {
	if a.typ != "" {
		return a.typ
	}
	return map[byte]string{'X': Bool, 'B': Byte, 'W': Word, 'D': DWord}[a.size]
}
