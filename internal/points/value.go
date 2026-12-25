package points

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxText caps the length of a text value in bytes.
const maxText = 4096

// normalize turns what a flow wrote into the value of a point of kind: a
// float64, bool, string, Table or *Image. Devices often send numbers as text, so "21.5"
// is a number, also for KindAuto.
func normalize(kind Kind, v any) (any, Kind, error) {
	switch t := v.(type) {
	case nil:
		return nil, "", fmt.Errorf("there is no value to write")
	case Table:
		if kind == KindAuto || kind == KindTable {
			return t, KindTable, nil
		}
	case *Image:
		if kind == KindAuto || kind == KindImage {
			return t, KindImage, nil
		}
		return nil, "", fmt.Errorf("an image is no %s", kind)
	case []byte:
		if kind == KindImage || kind == KindAuto && imageType(t) != "" {
			img, err := picture(t)
			return img, KindImage, err
		}
		if !utf8.Valid(t) {
			return nil, "", fmt.Errorf("binary data cannot be shown")
		}
		v = string(t)
	case json.Number:
		v = t.String()
	}
	switch kind {
	case KindNumber:
		if n, ok := number(v); ok {
			return n, KindNumber, nil
		}
		return nil, "", fmt.Errorf("the point holds numbers, but got %s", describe(v))
	case KindBoolean:
		if b, ok := boolean(v); ok {
			return b, KindBoolean, nil
		}
		return nil, "", fmt.Errorf("the point holds true or false, but got %s", describe(v))
	case KindTable:
		rows, err := table(v)
		return rows, KindTable, err
	case KindImage:
		img, err := picture(v)
		return img, KindImage, err
	case KindText:
		return text(v), KindText, nil
	}
	if b, ok := v.(bool); ok {
		return b, KindBoolean, nil
	}
	if n, ok := number(v); ok {
		return n, KindNumber, nil
	}
	if s, ok := v.(string); ok && (s == "true" || s == "false") {
		return s == "true", KindBoolean, nil
	}
	if isRows(v) {
		rows, err := table(v)
		return rows, KindTable, err
	}
	return text(v), KindText, nil
}

func number(v any) (float64, bool) {
	var n float64
	switch t := v.(type) {
	case float64:
		n = t
	case float32:
		n = float64(t)
	case int:
		n = float64(t)
	case int64:
		n = float64(t)
	case int32:
		n = float64(t)
	case uint64:
		n = float64(t)
	case string:
		s := strings.TrimSpace(t)
		// ParseFloat also reads "inf", "nan", hex and underscores.
		if s == "" || strings.Trim(s, "0123456789+-.eE") != "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		n = f
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

func boolean(v any) (bool, bool) {
	if b, ok := v.(bool); ok {
		return b, true
	}
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true", "on", "1":
			return true, true
		case "false", "off", "0":
			return false, true
		}
	}
	if n, ok := number(v); ok && (n == 0 || n == 1) {
		return n == 1, true
	}
	return false, false
}

func text(v any) string {
	s, ok := v.(string)
	if data, isBytes := v.([]byte); isBytes {
		s, ok = string(data), true // made valid below
	}
	if !ok {
		data, err := json.Marshal(v)
		if err != nil {
			s = fmt.Sprint(v)
		} else {
			s = string(data)
		}
	}
	if len(s) > maxText {
		s = s[:maxText]
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
}

// describe names a value in an error message, short.
func describe(v any) string {
	s := []rune(text(v))
	if len(s) > 40 {
		s = append(s[:40], '…')
	}
	return strconv.Quote(string(s))
}
