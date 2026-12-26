package base

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Delimiter reads a one-line setting that stands for bytes: what separates
// texts or telegrams. \n, \r, \t, \0, \\ and \xNN (two hex digits, such as
// \x03 for ETX) stand for one byte, everything else for itself.
func Delimiter(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for {
		i := strings.IndexByte(s, '\\')
		if i < 0 || i == len(s)-1 {
			return append(out, s...), nil
		}
		out = append(out, s[:i]...)
		c := s[i+1]
		s = s[i+2:]
		switch c {
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case '0':
			out = append(out, 0)
		case '\\':
			out = append(out, '\\')
		case 'x':
			if len(s) < 2 {
				return nil, fmt.Errorf(`\x needs two hex digits`)
			}
			b, err := strconv.ParseUint(s[:2], 16, 8)
			if err != nil {
				return nil, fmt.Errorf(`\x%s: two hex digits are needed`, s[:2])
			}
			out = append(out, byte(b))
			s = s[2:]
		default:
			out = append(out, '\\', c)
		}
	}
}

// DelimiterText is the setting that Delimiter reads as data.
func DelimiterText(data []byte) string {
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		switch {
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\\':
			out.WriteString(`\\`)
		case r < ' ' || r == 0x7f || r == utf8.RuneError && size == 1:
			fmt.Fprintf(&out, `\x%02x`, data[0])
		default:
			out.WriteRune(r)
		}
		data = data[size:]
	}
	return out.String()
}
