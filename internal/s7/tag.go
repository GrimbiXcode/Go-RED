package s7

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
)

// Types of values, named as in the engineering tools.
const (
	Bool        = "bool"
	Byte        = "byte"
	Word        = "word"
	DWord       = "dword"
	USInt       = "usint"
	SInt        = "sint"
	UInt        = "uint"
	Int         = "int"
	UDInt       = "udint"
	DInt        = "dint"
	ULInt       = "ulint"
	LInt        = "lint"
	Real        = "real"
	LReal       = "lreal"
	Char        = "char"    // Array of Char
	String      = "string"  // STRING[n]
	WString     = "wstring" // WSTRING[n]
	DateAndTime = "dt"      // DATE_AND_TIME
	DTL         = "dtl"
)

var numbers = map[string]string{
	Byte: frame.Uint8, USInt: frame.Uint8, SInt: frame.Int8, Word: frame.Uint16, UInt: frame.Uint16, Int: frame.Int16,
	DWord: frame.Uint32, UDInt: frame.Uint32, DInt: frame.Int32, ULInt: frame.Uint64, LInt: frame.Int64, Real: frame.Float32, LReal: frame.Float64,
}

// MaxText is the longest STRING, in characters.
const MaxText = 254

// Tag is a value of a controller with a name.
type Tag struct {
	Name    string
	Address Address
	Type    string // "" for the one of the address
	Length  int    // of a Char, String or WString, in characters
	// The value is the number in the controller times Scale plus Offset.
	Scale, Offset float64
	Unit          string
}

// Complete fills in what the address says and reports what is wrong.
func (t *Tag) Complete() error {
	if t.Name == "" {
		return errors.New("a value has no name")
	}
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%s: %s", t.Name, fmt.Sprintf(format, args...))
	}
	own := t.Address.Type()
	if t.Type == "" {
		if t.Type = own; own == "" {
			return bad("choose the type, the address does not say it")
		}
	}
	if t.Address.typ != "" && t.Type != own {
		return bad("the address says %s and not %s", own, t.Type)
	}
	if t.Address.length > 0 {
		t.Length = t.Address.length
	}
	size := frame.Size(numbers[t.Type])
	switch t.Type {
	case Bool:
		if s := t.Address.size; s != 'X' && s != 0 {
			return bad("a bit needs an address like DB1.DBX0.0 or M0.0")
		}
	case Char, String, WString:
		if t.Length < 1 || t.Length > MaxText {
			return bad("a text has 1 to %d characters", MaxText)
		}
	case DateAndTime, DTL:
	default:
		if size == 0 {
			return bad("unknown type %q", t.Type)
		}
		if err := t.number().CheckScale(); err != nil {
			return bad("%s", err)
		}
	}
	if t.Type != Bool && t.Address.Bit != 0 {
		return bad("only a bit begins at .%d", t.Address.Bit)
	}
	if t.Type != Bool {
		// "DB1.DBW2" with a type of four bytes is a mistake in one of them.
		if of := map[byte]int{'W': 2, 'D': 4}[t.Address.size]; of > 0 && of != t.size() {
			return bad("the address stands for %d bytes, but the type has %d", of, t.size())
		}
		if t.Address.size == 'X' && t.Address.Area != DataBlock {
			return bad("the address stands for a bit")
		}
	}
	if t.Address.Byte+t.size() > maxByte+1 {
		return bad("the address is too large")
	}
	return nil
}

func (t Tag) number() frame.Number {
	return frame.Number{Type: numbers[t.Type], Scale: t.Scale, Offset: t.Offset}
}

// size is the number of bytes of the value.
func (t Tag) size() int {
	switch t.Type {
	case Bool:
		return 1
	case Char:
		return t.Length
	case String:
		return 2 + t.Length
	case WString:
		return 4 + 2*t.Length
	case DateAndTime:
		return 8
	case DTL:
		return 12
	}
	return frame.Size(numbers[t.Type])
}

func (t Tag) span() Range {
	return Range{Area: t.Address.Area, DB: t.Address.DB, Start: t.Address.Byte, Length: t.size()}
}

// IsText reports whether the tag holds a text, a time included, IsBool
// whether it holds a boolean; any other is a number.
func (t Tag) IsText() bool { return t.Type != Bool && numbers[t.Type] == "" }

// IsBool: see IsText.
func (t Tag) IsBool() bool { return t.Type == Bool }

// decode returns the value in data: a number, a boolean, a text, or nil if
// the controller holds none (a REAL that is not a number, a date like
// 0000-00-00).
func (t Tag) decode(data []byte) (any, error) {
	switch t.Type {
	case Bool:
		return data[0]>>t.Address.Bit&1 == 1, nil
	case Char:
		return strings.TrimRight(latin1(data), " \x00"), nil
	case String:
		if most := int(data[0]); most != t.Length || int(data[1]) > most {
			return nil, t.noString(most, int(data[1]))
		}
		return latin1(data[2 : 2+int(data[1])]), nil
	case WString:
		most, now := int(binary.BigEndian.Uint16(data)), int(binary.BigEndian.Uint16(data[2:]))
		if most != t.Length || now > most {
			return nil, t.noString(most, now)
		}
		units := make([]uint16, now)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(data[4+2*i:])
		}
		return string(utf16.Decode(units)), nil
	case DateAndTime, DTL:
		return t.decodeTime(data), nil
	}
	return t.number().Decode(data), nil
}

// noString: the first bytes of a STRING are its longest and its present
// length. If they do not fit, something else is at this address.
func (t Tag) noString(most, now int) error {
	if most > 0 && now <= most && most <= MaxText {
		return fmt.Errorf("the text in the controller has up to %d characters and not %d; change the length", most, t.Length)
	}
	return fmt.Errorf("there is no %s at this address", strings.ToUpper(t.Type))
}

func latin1(data []byte) string {
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes)
}

func toLatin1(s string) ([]byte, error) {
	data := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return nil, fmt.Errorf("the character %q is not possible in this type", r)
		}
		data = append(data, byte(r))
	}
	return data, nil
}

// TimeLayout is a time as text. A controller has no time zone in its dates,
// so none is made up here.
const TimeLayout = "2006-01-02T15:04:05.999999999"

func bcd(b byte) (int, bool) { return int(b>>4)*10 + int(b&15), b>>4 < 10 && b&15 < 10 }

func toBCD(n int) byte { return byte(n/10<<4 | n%10) }

func (t Tag) decodeTime(data []byte) any {
	var f [7]int // year to seconds, ns
	if t.Type == DTL {
		f = [7]int{int(binary.BigEndian.Uint16(data)), int(data[2]), int(data[3]), int(data[5]), int(data[6]), int(data[7]), int(binary.BigEndian.Uint32(data[8:]))}
	} else {
		for i := range 6 {
			var ok bool
			if f[i], ok = bcd(data[i]); !ok {
				return nil
			}
		}
		tens, ok := bcd(data[6])
		if !ok || data[7]>>4 > 9 {
			return nil
		}
		f[6] = (tens*10 + int(data[7]>>4)) * int(time.Millisecond)
		if f[0] += 2000; f[0] >= 2090 {
			f[0] -= 100
		}
	}
	at := time.Date(f[0], time.Month(f[1]), f[2], f[3], f[4], f[5], f[6], time.UTC)
	if at.Year() != f[0] || int(at.Month()) != f[1] || at.Day() != f[2] || at.Hour() != f[3] || at.Minute() != f[4] || at.Second() != f[5] || at.Nanosecond() != f[6] {
		return nil
	}
	return at.Format(TimeLayout)
}

func (t Tag) encodeTime(s string) ([]byte, error) {
	at, err := time.Parse(TimeLayout, strings.Replace(strings.TrimSpace(s), " ", "T", 1))
	if err != nil {
		return nil, errors.New("needs a time like 2026-01-31T12:00:00, as the clock of the controller shows it and without a time zone")
	}
	weekday := byte(at.Weekday()) + 1 // Sunday is 1
	if t.Type == DTL {
		if at.Year() < 1970 || at.Year() > 2262 {
			return nil, errors.New("a DTL has the years 1970 to 2262")
		}
		data := binary.BigEndian.AppendUint16(nil, uint16(at.Year()))
		data = append(data, byte(at.Month()), byte(at.Day()), weekday, byte(at.Hour()), byte(at.Minute()), byte(at.Second()))
		return binary.BigEndian.AppendUint32(data, uint32(at.Nanosecond())), nil
	}
	if at.Year() < 1990 || at.Year() > 2089 {
		return nil, errors.New("a DATE_AND_TIME has the years 1990 to 2089")
	}
	ms := at.Nanosecond() / int(time.Millisecond)
	return []byte{toBCD(at.Year() % 100), toBCD(int(at.Month())), toBCD(at.Day()), toBCD(at.Hour()), toBCD(at.Minute()), toBCD(at.Second()), toBCD(ms / 10), byte(ms%10)<<4 | weekday}, nil
}

// block is what is read in one piece.
type block struct {
	Range
	tags []Tag
}

const (
	// maxBlock fits into the answer of a controller with the smallest usual
	// PDU, 240 bytes.
	maxBlock = 222
	// maxGap is how many unused bytes are read to save an item.
	maxGap = 16
)

// plan groups tags that are close to each other. A value longer than
// maxBlock is a block of its own.
func plan(tags []Tag) []block {
	sorted := slices.Clone(tags)
	slices.SortStableFunc(sorted, func(a, b Tag) int {
		return cmp.Or(cmp.Compare(a.Address.Area, b.Address.Area), cmp.Compare(a.Address.DB, b.Address.DB), cmp.Compare(a.Address.Byte, b.Address.Byte))
	})
	var blocks []block
	for _, t := range sorted {
		s := t.span()
		if n := len(blocks); n > 0 {
			b := &blocks[n-1]
			end := max(b.Start+b.Length, s.Start+s.Length)
			if b.Area == s.Area && b.DB == s.DB && s.Start <= b.Start+b.Length+maxGap && end-b.Start <= maxBlock {
				b.Length, b.tags = end-b.Start, append(b.tags, t)
				continue
			}
		}
		blocks = append(blocks, block{Range: s, tags: []Tag{t}})
	}
	return blocks
}

func (b block) String() string {
	if n := len(b.tags); n > 1 {
		return fmt.Sprintf("%s to %s", b.tags[0].Name, b.tags[n-1].Name)
	}
	return b.tags[0].Name
}

// ReadTags reads tags with as few requests as possible. If one of them
// cannot be read, there are no values.
func (c *Client) ReadTags(ctx context.Context, tags []Tag) (map[string]any, error) {
	blocks := plan(tags)
	ranges := make([]Range, len(blocks))
	for i, b := range blocks {
		ranges[i] = b.Range
	}
	data, errs, err := c.read(ctx, ranges)
	if err != nil {
		return nil, err
	}
	values := make(map[string]any, len(tags))
	var problems []error
	for i, b := range blocks {
		if errs[i] != nil {
			problems = append(problems, fmt.Errorf("reading %s: %w", b, errs[i]))
			continue
		}
		for _, t := range b.tags {
			at := t.Address.Byte - b.Start
			v, err := t.decode(data[i][at : at+t.size()])
			if err != nil {
				problems = append(problems, fmt.Errorf("reading %s: %w", t.Name, err))
			}
			values[t.Name] = v
		}
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	return values, nil
}

// Write is a value on its way to a controller, already checked.
type Write struct {
	Name string
	item item
	// head is the length of the head of a text, which says how long the text
	// in the controller may be; most is what the tag says.
	head, most int
}

// Prepare checks that value (a float64, int64, uint64, bool or string) fits
// the tag and returns the write.
func (t Tag) Prepare(value any) (Write, error) {
	w := Write{Name: t.Name, item: item{Range: t.span(), bit: -1}}
	bad := func(err error) (Write, error) { return Write{}, fmt.Errorf("%s: %w", t.Name, err) }
	if t.Type == Bool {
		on, ok := value.(bool)
		if !ok {
			return bad(errors.New("needs true or false"))
		}
		w.item.bit, w.item.data = t.Address.Bit, []byte{0}
		if on {
			w.item.data[0] = 1
		}
		return w, nil
	}
	if !t.IsText() {
		data, err := t.number().Encode(value)
		if err != nil {
			return bad(err)
		}
		w.item.data = data
		return w, nil
	}
	s, ok := value.(string)
	if !ok {
		return bad(errors.New("needs a text"))
	}
	var data []byte
	var err error
	switch t.Type {
	case DateAndTime, DTL:
		data, err = t.encodeTime(s)
	case WString:
		units := utf16.Encode([]rune(s))
		if len(units) > t.Length {
			return bad(t.tooLong())
		}
		data = binary.BigEndian.AppendUint16(nil, uint16(len(units)))
		for _, u := range units {
			data = binary.BigEndian.AppendUint16(data, u)
		}
		w.head = 2
	default:
		if data, err = toLatin1(s); err != nil {
			break
		}
		if len(data) > t.Length {
			return bad(t.tooLong())
		}
		if t.Type == Char {
			data = append(data, strings.Repeat(" ", t.Length-len(data))...)
		} else {
			data = append([]byte{byte(len(data))}, data...)
			w.head = 1
		}
	}
	if err != nil {
		return bad(err)
	}
	// The longest length stays as it is in the controller.
	w.most = t.Length
	w.item.Start += w.head
	w.item.data, w.item.Length = data, len(data)
	return w, nil
}

func (t Tag) tooLong() error { return fmt.Errorf("the text is longer than %d characters", t.Length) }

// checkTexts refuses to write a text where the controller has none of that
// length: it would overwrite what comes after it.
func (c *Client) checkTexts(ctx context.Context, writes []Write) error {
	var heads []Range
	var of []Write
	for _, w := range writes {
		if w.head > 0 {
			r := w.item.Range
			r.Start, r.Length = r.Start-w.head, w.head
			heads, of = append(heads, r), append(of, w)
		}
	}
	if len(heads) == 0 {
		return nil
	}
	data, errs, err := c.read(ctx, heads)
	if err != nil {
		return notSentError{err}
	}
	for i, w := range of {
		if errs[i] != nil {
			return notSentError{fmt.Errorf("%s: %w", w.Name, errs[i])}
		}
		most := int(data[i][0])
		if w.head == 2 {
			most = int(binary.BigEndian.Uint16(data[i]))
		}
		if most != w.most {
			return notSentError{fmt.Errorf("%s: the controller has no text of up to %d characters here (it says %d), so nothing was written", w.Name, w.most, most)}
		}
	}
	return nil
}

// WriteTags writes in the order given. Each value is written in one piece,
// except texts longer than a request.
func (c *Client) WriteTags(ctx context.Context, writes []Write) error {
	if err := c.checkTexts(ctx, writes); err != nil {
		return err
	}
	items := make([]item, len(writes))
	for i, w := range writes {
		items[i] = w.item
	}
	done, errs, err := c.write(ctx, items)
	var problems []error
	for i, e := range errs {
		if e != nil {
			problems = append(problems, fmt.Errorf("writing %s: %w", writes[i].Name, e))
		}
	}
	if err != nil {
		problems = append(problems, err)
	}
	if len(problems) == 0 {
		return nil
	}
	err = errors.Join(problems...)
	if done > 0 {
		err = fmt.Errorf("%w (%d of %d values were written)", err, done, len(writes))
	}
	return err
}
