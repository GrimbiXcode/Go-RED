package influx

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Point is a point of a time series. Points with the same measurement, tags
// and time are the same point: storing it again replaces its fields.
type Point struct {
	Measurement string
	Tags        map[string]string // empty values are left out
	Fields      map[string]any    // float64, int64, bool or string
	Time        time.Time
}

var (
	earliest = time.Unix(0, math.MinInt64+2)
	latest   = time.Unix(0, math.MaxInt64-1)
)

// Series is what the points of one time series have in common.
func (p Point) Series() string {
	var b strings.Builder
	b.WriteString(strconv.Quote(p.Measurement))
	for _, name := range keys(p.Tags) {
		if p.Tags[name] != "" {
			b.WriteString("," + strconv.Quote(name) + "=" + strconv.Quote(p.Tags[name]))
		}
	}
	return b.String()
}

// Line writes the point as a line of the line protocol, with a time in
// nanoseconds and without the line break.
func (v Version) Line(p Point) (string, error) {
	var b strings.Builder
	if strings.HasPrefix(p.Measurement, "#") {
		return "", errors.New("the name of a measurement cannot start with #")
	}
	if err := v.write(&b, "the measurement", p.Measurement, ", "); err != nil {
		return "", err
	}
	for _, name := range keys(p.Tags) {
		if p.Tags[name] == "" {
			continue
		}
		if _, both := p.Fields[name]; both {
			return "", fmt.Errorf("%q is a tag and a field", name)
		}
		b.WriteByte(',')
		if err := v.name(&b, "tag", name); err != nil {
			return "", err
		}
		b.WriteByte('=')
		if err := v.write(&b, "the tag "+strconv.Quote(name), p.Tags[name], ",= "); err != nil {
			return "", err
		}
	}
	if len(p.Fields) == 0 {
		return "", errors.New("there is no field to store")
	}
	separator := byte(' ')
	for _, name := range keys(p.Fields) {
		b.WriteByte(separator)
		separator = ','
		if err := v.name(&b, "field", name); err != nil {
			return "", err
		}
		b.WriteByte('=')
		switch value := p.Fields[name].(type) {
		case float64:
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return "", fmt.Errorf("the field %q: %v cannot be stored", name, value)
			}
			b.WriteString(strconv.FormatFloat(value, 'g', -1, 64))
		case int64:
			b.WriteString(strconv.FormatInt(value, 10) + "i")
		case bool:
			b.WriteString(strconv.FormatBool(value))
		case string:
			b.WriteByte('"')
			_, _ = strings.NewReplacer(`"`, `\"`, `\`, `\\`).WriteString(&b, value)
			b.WriteByte('"')
		default:
			return "", fmt.Errorf("the field %q: a %T cannot be stored", name, value)
		}
	}
	if p.Time.Before(earliest) || p.Time.After(latest) {
		return "", fmt.Errorf("the time %s cannot be stored", p.Time.UTC().Format(time.RFC3339))
	}
	b.WriteString(" " + strconv.FormatInt(p.Time.UnixNano(), 10))
	return b.String(), nil
}

func (v Version) name(b *strings.Builder, kind, name string) error {
	if name == "time" {
		return fmt.Errorf("a %s cannot have the name time", kind)
	}
	return v.write(b, "the name of a "+kind, name, ",= ")
}

// write adds text with a backslash before each of special. The protocol has
// no way to write a line break or a backslash at the end.
func (v Version) write(b *strings.Builder, what, text, special string) error {
	switch {
	case text == "":
		return fmt.Errorf("%s is empty", what)
	case strings.ContainsAny(text, "\n\r"):
		return fmt.Errorf("%s has a line break: %q", what, text)
	case strings.HasSuffix(text, `\`):
		return fmt.Errorf("%s ends with a backslash: %q", what, text)
	}
	for _, r := range text {
		// Versions 1 and 2 take a backslash before anything else as it is,
		// version 3 as the beginning of an escape.
		if strings.ContainsRune(special, r) || r == '\\' && v == V3 {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return nil
}

func keys[T any](m map[string]T) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
