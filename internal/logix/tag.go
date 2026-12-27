package logix

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/frame"
)

// How a value is taken. The controller itself says what type a tag has.
const (
	Auto   = "auto"   // a number, a boolean or a STRING
	String = "string" // of a type of its own, made like STRING
	Raw    = "raw"    // the bytes, for a structure
)

const (
	// maxCount is the longest part of an array.
	maxCount = 10000
	// maxData is the most a value may have.
	maxData = 1 << 20

	stringHandle = 0x0fce // of STRING
	stringLength = 82
)

// Tag is a value of a controller with a name.
type Tag struct {
	Name    string
	Address Address
	Type    string
	Count   int // more than 1 for elements of an array
	// The value is the number in the controller times Scale plus Offset.
	Scale, Offset float64
	Unit          string
}

// Check reports what is wrong with the settings.
func (t Tag) Check() error {
	bad := func(text string) error { return fmt.Errorf("%s: %s", t.Name, text) }
	switch {
	case t.Name == "":
		return errors.New("a value has no name")
	case t.Type != Auto && t.Type != String && t.Type != Raw:
		return bad(fmt.Sprintf("unknown type %q", t.Type))
	case t.Count < 1 || t.Count > maxCount:
		return bad(fmt.Sprintf("a value has 1 to %d elements", maxCount))
	case t.Address.bit >= 0 && (t.Count > 1 || t.Type != Auto):
		return bad("a bit is a single value of true or false")
	}
	if err := (frame.Number{Scale: t.Scale, Offset: t.Offset}).CheckScale(); err != nil {
		return bad(err.Error())
	}
	return nil
}

// Codes of types.
const (
	codeBool        = 0xc1
	codeString      = 0xd0 // with a length of two bytes
	codeDWord       = 0xd3 // an array of BOOL has 32 in each
	codeShortString = 0xda // of a Micro800, with a length of one byte
	codeStructure   = 0x02a0
)

var numbers = map[uint16]string{
	0xc2: frame.Int8, 0xc3: frame.Int16, 0xc4: frame.Int32, 0xc5: frame.Int64, 0xc6: frame.Uint8, 0xc7: frame.Uint16, 0xc8: frame.Uint32, 0xc9: frame.Uint64,
	0xca: frame.Float32, 0xcb: frame.Float64, 0xd1: frame.Uint8, 0xd2: frame.Uint16, codeDWord: frame.Uint32, 0xd4: frame.Uint64,
	0xcc: frame.Int32, 0xcd: frame.Uint16, 0xce: frame.Uint32, 0xd6: frame.Int32, 0xd7: frame.Int64, 0xd8: frame.Int16, 0xdb: frame.Int32, // times and dates, as numbers
}

// kind is what a controller says about a tag.
type kind struct {
	code   uint16
	handle uint16 // of a structure
	size   int    // of an element, 0 if it varies
	bits   bool   // an array of BOOL
}

func (k kind) number(t Tag) frame.Number {
	return frame.Number{Type: numbers[k.code], Scale: t.Scale, Offset: t.Offset}
}

func (k kind) String() string {
	if k.code == codeStructure {
		return "a structure"
	}
	if name := numbers[k.code]; name != "" {
		return "a number (" + name + ")"
	}
	return map[uint16]string{codeBool: "a BOOL", codeString: "a text", codeShortString: "a text"}[k.code]
}

// key is under which the kind of a tag is kept: that of the array for an
// element.
func (t Tag) key() string { return string(t.first().path()) }

// first is the tag or, for an element of an array, the first one. It exists
// whatever the array is made of.
func (t Tag) first() Address {
	if _, ok := t.Address.element(); ok {
		return t.Address.at(0)
	}
	return t.Address
}

// want is something to read.
type want struct {
	path  []byte
	count int
	size  int // about how many bytes there will be
}

// found is what was read.
type found struct {
	kind
	data []byte
	err  error // a refusal
}

// fetch reads. err is one of the connection.
func (c *Client) fetch(ctx context.Context, open *conn, wants []want) ([]found, error) {
	jobs := make([]job, len(wants))
	for i, w := range wants {
		jobs[i] = job{request: request(svcRead, w.path, le.AppendUint16(nil, uint16(w.count))), answer: 4 + 4 + w.size}
	}
	replies, err := c.all(ctx, open, jobs)
	if err != nil {
		return nil, err
	}
	out := make([]found, len(wants))
	for i, r := range replies {
		f := &out[i]
		if r.status.Status == statusTooLarge {
			r = reply{status: Refusal{Status: statusMore}}
		}
		for first := true; ; first = false {
			if s := r.status; s.Status != 0 && s.Status != statusMore {
				f.err = s
				break
			}
			if len(r.data) > 0 {
				k, data, err := typeOf(r.data)
				if err != nil {
					return nil, err
				}
				if f.data != nil && k.code != f.code || len(f.data)+len(data) > maxData {
					return nil, fmt.Errorf("%w: its parts do not fit", ErrDamaged)
				}
				if len(data) == 0 {
					return nil, fmt.Errorf("%w: it has no data", ErrDamaged)
				}
				f.kind, f.data = k, append(f.data, data...)
			} else if r.status.Status == 0 || !first {
				return nil, fmt.Errorf("%w: it has no data", ErrDamaged)
			}
			if r.status.Status == 0 {
				break
			}
			w := wants[i]
			rest := le.AppendUint32(le.AppendUint16(nil, uint16(w.count)), uint32(len(f.data)))
			if r, err = c.exchange(ctx, open, cmdLinked, request(svcReadPart, w.path, rest)); err != nil {
				return nil, err
			}
		}
		if f.err != nil {
			continue
		}
		if err := f.measure(wants[i].count); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func typeOf(data []byte) (kind, []byte, error) {
	if len(data) < 2 {
		return kind{}, nil, fmt.Errorf("%w: it has no type", ErrDamaged)
	}
	k := kind{code: le.Uint16(data)}
	if data = data[2:]; k.code != codeStructure {
		return k, data, nil
	}
	if len(data) < 2 {
		return kind{}, nil, fmt.Errorf("%w: it has no type", ErrDamaged)
	}
	k.handle = le.Uint16(data)
	return k, data[2:], nil
}

// measure finds the size of an element and checks that all are there.
func (f *found) measure(count int) error {
	switch f.code {
	case codeString, codeShortString:
		return nil
	case codeBool:
		f.size = 1
	case codeStructure:
		f.size = len(f.data) / count
	default:
		if f.size = frame.Size(numbers[f.code]); f.size == 0 {
			f.err = valueError{fmt.Errorf("its type (%02X) is not supported", f.code)}
			return nil
		}
	}
	// In a packet, an odd number of bytes is filled up to an even one.
	if want := f.size * count; want&1 == 1 && len(f.data) == want+1 {
		f.data = f.data[:want]
	}
	if len(f.data) != f.size*count {
		return fmt.Errorf("%w: %d bytes for %d elements", ErrDamaged, len(f.data), count)
	}
	return nil
}

// learn finds out the kinds of tags that are not known yet. errs has those
// of tags that cannot be read.
func (c *Client) learn(ctx context.Context, open *conn, tags []Tag, wanted func(Tag) bool) (errs []error, err error) {
	errs = make([]error, len(tags))
	var wants []want
	var of []int
	for i, t := range tags {
		if _, known := open.types[t.key()]; !known && wanted(t) {
			wants, of = append(wants, want{path: t.first().path(), count: 1, size: 88}), append(of, i)
		}
	}
	if len(wants) == 0 {
		return errs, nil
	}
	all, err := c.fetch(ctx, open, wants)
	if err != nil {
		return nil, err
	}
	for j, f := range all {
		if i := of[j]; f.err != nil {
			errs[i] = f.err
		} else {
			open.know(c, tags[i], f.kind)
		}
	}
	return errs, nil
}

func (c *conn) know(of *Client, t Tag, k kind) kind {
	// A Micro800 has real DWORDs, and a byte for each BOOL.
	k.bits = k.code == codeDWord && of.route != ""
	c.types[t.key()] = k
	return k
}

// words are the numbers of 32 bits that hold count BOOLs from index.
func words(index, count int) (first, n int) { return index / 32, (index%32 + count + 31) / 32 }

func (t Tag) want(k kind, known bool) want {
	w := want{path: t.Address.path(), count: t.Count, size: 88}
	if known && k.bits && t.Address.bit < 0 {
		index, _ := t.Address.element()
		first, n := words(index, t.Count)
		return want{path: t.Address.at(first).path(), count: n, size: 4 * n}
	}
	if known && k.size > 0 {
		w.size = k.size * t.Count
	}
	return w
}

// ReadTags reads tags with as few requests as possible. If one of them
// cannot be read, there are no values.
func (c *Client) ReadTags(ctx context.Context, tags []Tag) (map[string]any, error) {
	for attempt := 1; ; attempt++ {
		open, end, err := c.begin(ctx)
		if err != nil {
			return nil, err
		}
		again := open.used && attempt == 1
		values, err := c.readOn(ctx, open, tags)
		end(err)
		// The controller may have closed a connection that was not used for
		// a while.
		if !again || !errors.Is(err, errClosed) || ctx.Err() != nil {
			return values, err
		}
	}
}

func (c *Client) readOn(ctx context.Context, open *conn, tags []Tag) (map[string]any, error) {
	// An array of BOOL is one of numbers of 32 bits, and only its type says so.
	errs, err := c.learn(ctx, open, tags, func(t Tag) bool {
		_, element := t.Address.element()
		return (element || t.Count > 1) && t.Address.bit < 0
	})
	if err != nil {
		return nil, err
	}
	var wants []want
	var of []int
	for i, t := range tags {
		if errs[i] == nil {
			k, known := open.types[t.key()]
			wants, of = append(wants, t.want(k, known)), append(of, i)
		}
	}
	all, err := c.fetch(ctx, open, wants)
	if err != nil {
		return nil, err
	}
	values := make(map[string]any, len(tags))
	for j, f := range all {
		i := of[j]
		if errs[i] = f.err; f.err != nil {
			delete(open.types, tags[i].key())
			continue
		}
		values[tags[i].Name], errs[i] = tags[i].decode(open.know(c, tags[i], f.kind), f.data)
	}
	var problems []error
	for i, e := range errs {
		if e != nil {
			problems = append(problems, fmt.Errorf("reading %s: %w", tags[i].Name, e))
		}
	}
	if len(problems) > 0 {
		return nil, valueError{errors.Join(problems...)}
	}
	return values, nil
}

// decode returns the value in data: a number, a boolean, a text, or nil for
// a REAL that is not a number; a list of them for several elements.
func (t Tag) decode(k kind, data []byte) (any, error) {
	if t.Type == Raw {
		if k.bits {
			return nil, errors.New("it is an array of BOOL; its bytes are not available")
		}
		return data, nil
	}
	if t.Address.bit >= 0 {
		if frame.Size(numbers[k.code]) == 0 || t.Address.bit >= 8*k.size || k.code == 0xca || k.code == 0xcb {
			return nil, fmt.Errorf("it is %s and has no bit %d", k, t.Address.bit)
		}
		return data[t.Address.bit/8]>>(t.Address.bit%8)&1 == 1, nil
	}
	if t.Type == String && k.code != codeStructure && k.code != codeString && k.code != codeShortString {
		return nil, fmt.Errorf("it is %s and not a text", k)
	}
	values := make([]any, t.Count)
	if k.bits {
		index, _ := t.Address.element()
		for i := range values {
			at := index%32 + i
			values[i] = data[at/8]>>(at%8)&1 == 1
		}
	} else {
		for i := range values {
			var err error
			if values[i], data, err = t.decodeOne(k, data); err != nil {
				return nil, err
			}
		}
	}
	if t.Count == 1 {
		return values[0], nil
	}
	return values, nil
}

func (t Tag) decodeOne(k kind, data []byte) (value any, rest []byte, err error) {
	one := data[:k.size]
	switch k.code {
	case codeBool:
		return one[0] != 0, data[1:], nil
	case codeStructure:
		if t.Type != String && k.handle != stringHandle {
			return nil, nil, errors.New(`it is a structure: add the member, such as Motor.Speed, or take the type "Bytes"`)
		}
		if k.size < 5 || uint64(le.Uint32(one)) > uint64(k.size-4) {
			return nil, nil, errors.New("it is a structure that is not made like STRING")
		}
		return latin1(one[4 : 4+le.Uint32(one)]), data[k.size:], nil
	case codeString, codeShortString:
		head := map[uint16]int{codeString: 2, codeShortString: 1}[k.code]
		if len(data) < head {
			return nil, nil, fmt.Errorf("%w: a text is cut off", ErrDamaged)
		}
		n := int(data[0])
		if head == 2 {
			n |= int(data[1]) << 8
		}
		if len(data) < head+n {
			return nil, nil, fmt.Errorf("%w: a text is cut off", ErrDamaged)
		}
		return latin1(data[head : head+n]), data[head+n:], nil
	}
	return k.number(t).Decode(reversed(one)), data[k.size:], nil
}

// reversed turns the order of bytes: numbers are written with the highest
// first in package frame and with the lowest first here.
func reversed(data []byte) []byte {
	out := slices.Clone(data)
	slices.Reverse(out)
	return out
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
			return nil, fmt.Errorf("the character %q is not possible in a text of the controller", r)
		}
		data = append(data, byte(r))
	}
	return data, nil
}

// Write is a value for a tag: a number, a boolean or a text, a list of them
// for several elements, or bytes for Raw.
type Write struct {
	Tag
	Value any
}

func toBool(v any) (bool, error) {
	switch v := v.(type) {
	case bool:
		return v, nil
	case string:
		if on, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return on, nil
		}
	case float64:
		if v == 0 || v == 1 {
			return v == 1, nil
		}
	}
	return false, errors.New("needs true or false")
}

func toNumber(v any) (any, error) {
	switch v := v.(type) {
	case float64, int64, uint64: // keep every digit
		return v, nil
	case int:
		return int64(v), nil
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f, nil
		}
	}
	return nil, errors.New("needs a number")
}

// encodeOne returns the bytes of a value. unsure is the length of a text if it
// is not certain that this many characters fit.
func (t Tag) encodeOne(k kind, value any) (data []byte, unsure int, err error) {
	switch k.code {
	case codeBool:
		on, err := toBool(value)
		if on {
			return []byte{1}, 0, err
		}
		return []byte{0}, 0, err
	case codeStructure, codeString, codeShortString:
		if k.code == codeStructure && t.Type != String && k.handle != stringHandle {
			return nil, 0, errors.New("it is a structure: write its members")
		}
		s, ok := value.(string)
		if !ok {
			return nil, 0, errors.New("needs a text")
		}
		text, err := toLatin1(s)
		if err != nil {
			return nil, 0, err
		}
		longest := map[uint16]int{codeStructure: k.size - 4, codeString: 0xffff, codeShortString: 0xff}[k.code]
		if k.handle == stringHandle {
			longest = stringLength
		}
		if len(text) > longest {
			return nil, 0, fmt.Errorf("the text is longer than %d characters", longest)
		}
		switch k.code {
		case codeString:
			return append(le.AppendUint16(nil, uint16(len(text))), text...), 0, nil
		case codeShortString:
			return append([]byte{byte(len(text))}, text...), 0, nil
		}
		// A structure is filled up to 4 bytes, so its size does not say exactly
		// how long the text may be.
		if k.handle != stringHandle && len(text) > longest-3 {
			unsure = len(text)
		}
		data = append(le.AppendUint32(make([]byte, 0, k.size), uint32(len(text))), text...)
		return append(data, make([]byte, k.size-len(data))...), unsure, nil
	}
	if t.Type == String {
		return nil, 0, fmt.Errorf("it is %s and not a text", k)
	}
	number, err := toNumber(value)
	if err != nil {
		return nil, 0, err
	}
	data, err = k.number(t).Encode(number)
	return reversed(data), 0, err
}

// modify sets the bits of set and clears those of clear in one step, as no
// write of the whole number could: the program may change others meanwhile.
func modify(path, set, clear []byte) job {
	data := append(le.AppendUint16(nil, uint16(len(set))), set...)
	for _, b := range clear {
		data = append(data, ^b)
	}
	return job{request: request(svcModify, path, data)}
}

// jobs returns the requests that write w, and the length of a text whose
// room has to be looked at first.
func (w Write) jobs(k kind, size int) (jobs []job, unsure int, err error) {
	if w.Address.bit >= 0 {
		on, err := toBool(w.Value)
		if err != nil {
			return nil, 0, err
		}
		if _, err = w.decode(k, make([]byte, max(k.size, 1))); err != nil {
			return nil, 0, err
		}
		mask, none := make([]byte, k.size), make([]byte, k.size)
		mask[w.Address.bit/8] = 1 << (w.Address.bit % 8)
		if on {
			return []job{modify(w.Address.path(), mask, none)}, 0, nil
		}
		return []job{modify(w.Address.path(), none, mask)}, 0, nil
	}
	var data []byte
	count := w.Count
	if w.Type == Raw {
		b, ok := w.Value.([]byte)
		if !ok {
			return nil, 0, errors.New("needs a buffer")
		}
		if k.bits {
			return nil, 0, errors.New("bytes cannot be written to an array of BOOL")
		}
		if len(b) != k.size*count || len(b) == 0 {
			return nil, 0, fmt.Errorf("needs %d bytes and not %d", k.size*count, len(b))
		}
		data = b
	} else {
		values := []any{w.Value}
		if count > 1 {
			var ok bool
			if values, ok = w.Value.([]any); !ok || len(values) != count {
				return nil, 0, fmt.Errorf("needs a list of %d values", count)
			}
		}
		if k.bits {
			return w.bools(values)
		}
		for i, v := range values {
			one, open, err := w.encodeOne(k, v)
			if err != nil {
				if count > 1 {
					err = fmt.Errorf("value %d: %w", i+1, err)
				}
				return nil, 0, err
			}
			data, unsure = append(data, one...), max(unsure, open)
		}
	}
	head := le.AppendUint16(nil, k.code)
	if k.code == codeStructure {
		head = le.AppendUint16(head, k.handle)
	}
	head = le.AppendUint16(head, uint16(count))
	path := w.Address.path()
	if whole := request(svcWrite, path, append(slices.Clone(head), data...)); len(whole) <= size {
		return []job{{request: whole}}, unsure, nil
	}
	if k.size == 0 {
		return nil, 0, errors.New("the text is too long for this controller")
	}
	// Elements stay whole, except large structures.
	most := (size - 2 - len(path) - len(head) - 4) &^ 7
	if k.size < most {
		most -= most % k.size
	}
	for at := 0; at < len(data); at += most {
		part := le.AppendUint32(slices.Clone(head), uint32(at))
		jobs = append(jobs, job{request: request(svcWritePart, path, append(part, data[at:min(at+most, len(data))]...))})
	}
	return jobs, unsure, nil
}

// bools writes elements of an array of BOOL.
func (w Write) bools(values []any) (jobs []job, unsure int, err error) {
	index, _ := w.Address.element()
	first, n := words(index, len(values))
	set, clear := make([]byte, 4*n), make([]byte, 4*n)
	for i, v := range values {
		on, err := toBool(v)
		if err != nil {
			return nil, 0, err
		}
		at, mask := index%32+i, clear
		if on {
			mask = set
		}
		mask[at/8] |= 1 << (at % 8)
	}
	for i := range n {
		jobs = append(jobs, modify(w.Address.at(first+i).path(), set[4*i:4*i+4], clear[4*i:4*i+4]))
	}
	return jobs, 0, nil
}

// WriteTags writes in the order given. All values are checked before the
// first one is written. A value larger than a request is written in parts.
func (c *Client) WriteTags(ctx context.Context, writes []Write) error {
	open, end, err := c.begin(ctx)
	if err != nil {
		return err
	}
	jobs, err := c.prepare(ctx, open, writes)
	if err != nil {
		end(err)
		return notSentError{err}
	}
	done, errs, err := c.writeOn(ctx, open, jobs)
	var problems []error
	for i, e := range errs {
		if e != nil {
			delete(open.types, writes[i].key()) // the program may have changed
			problems = append(problems, fmt.Errorf("writing %s: %w", writes[i].Name, e))
		}
	}
	end(err)
	if err != nil {
		if refused := (Refusal{}); !errors.As(err, &refused) {
			err = fmt.Errorf("%w; the controller may have carried out the write", err)
		}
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

// prepare finds out the types of the tags and makes the requests.
func (c *Client) prepare(ctx context.Context, open *conn, writes []Write) ([][]job, error) {
	tags := make([]Tag, len(writes))
	for i, w := range writes {
		tags[i] = w.Tag
	}
	problems, err := c.learn(ctx, open, tags, func(Tag) bool { return true })
	if err != nil {
		return nil, err
	}
	jobs := make([][]job, len(writes))
	var ends []want // the last character of texts that may be too long
	var of []int
	for i, w := range writes {
		if problems[i] != nil {
			continue
		}
		var unsure int
		if jobs[i], unsure, problems[i] = w.jobs(open.types[w.key()], open.size); unsure > 0 {
			ends, of = append(ends, want{path: w.Address.member("DATA", unsure-1).path(), count: 1, size: 1}), append(of, i)
		}
	}
	if len(ends) > 0 {
		all, err := c.fetch(ctx, open, ends)
		if err != nil {
			return nil, err
		}
		for j, f := range all {
			if f.err != nil {
				problems[of[j]] = errors.New("the text is longer than the one in the controller")
			}
		}
	}
	for i, p := range problems {
		if p != nil {
			problems[i] = fmt.Errorf("%s: %w", writes[i].Name, p)
		}
	}
	if err := errors.Join(problems...); err != nil {
		return nil, valueError{err}
	}
	return jobs, nil
}

func (c *Client) writeOn(ctx context.Context, open *conn, writes [][]job) (done int, errs []error, err error) {
	errs = make([]error, len(writes))
	for i := 0; i < len(writes); {
		if len(writes[i]) > 1 {
			for _, j := range writes[i] {
				r, err := c.exchange(ctx, open, cmdLinked, j.request)
				if err != nil {
					return done, errs, err
				}
				if r.status.Status != 0 {
					errs[i] = r.status
					break
				}
			}
			if errs[i] == nil {
				done++
			}
			i++
			continue
		}
		var together []job
		for _, w := range writes[i:] {
			if len(w) > 1 {
				break
			}
			together = append(together, w[0])
		}
		replies, err := c.all(ctx, open, together)
		for _, r := range replies {
			if r.status.Status != 0 {
				errs[i] = r.status
			} else {
				done++
			}
			i++
		}
		if err != nil {
			return done, errs, err
		}
	}
	return done, errs, nil
}
