package points

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Table is the value of a table: the rows as a JSON array of objects. It is
// a string so that values can be compared and are never changed.
type Table string

// MarshalJSON writes the rows.
func (t Table) MarshalJSON() ([]byte, error) { return []byte(t), nil }

// Image is the value of a picture. It is never changed.
type Image struct {
	// ID changes with the content.
	ID   string
	Type string
	Data []byte
}

// MarshalJSON writes the ID: the picture itself is fetched on its own.
func (i *Image) MarshalJSON() ([]byte, error) { return json.Marshal(i.ID) }

// Column is a column of a table.
type Column struct {
	// Key is the property of the rows.
	Key string `json:"key"`
	// Label is the title; empty means the key.
	Label string `json:"label,omitempty"`
}

const (
	maxRows      = 500
	maxTableSize = 128 << 10
	maxImageSize = 8 << 20
	maxColumns   = 30
)

// imageTypes are the pictures every browser shows. SVG is missing on
// purpose: it is a document that can carry scripts.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp"}

// table reads rows: an array of objects, or one object as a single row.
func table(v any) (Table, error) {
	if t, ok := v.(Table); ok {
		return t, nil
	}
	if s, ok := v.(string); ok {
		var parsed any
		if json.Unmarshal([]byte(s), &parsed) != nil {
			return "", fmt.Errorf("the point holds a table, but got %s", describe(v))
		}
		v = parsed
	}
	if row, ok := v.(map[string]any); ok {
		v = []any{row}
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("the point holds a table: %w", err)
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(data, &rows) != nil || rows == nil || slices.ContainsFunc(rows, func(r map[string]json.RawMessage) bool { return r == nil }) {
		return "", fmt.Errorf("a table needs an array of objects, but got %s", describe(v))
	}
	if len(rows) > maxRows || len(data) > maxTableSize {
		return "", fmt.Errorf("a table may have at most %d rows and %d KB", maxRows, maxTableSize>>10)
	}
	return Table(data), nil
}

// isRows reports whether v is an array of objects, so a point that follows
// its values shows a table.
func isRows(v any) bool {
	switch rows := v.(type) {
	case []map[string]any:
		return len(rows) > 0
	case []any:
		return len(rows) > 0 && !slices.ContainsFunc(rows, func(r any) bool { _, ok := r.(map[string]any); return !ok })
	}
	return false
}

// picture reads an image from its bytes, or from a data URL.
func picture(v any) (*Image, error) {
	var data []byte
	switch t := v.(type) {
	case *Image:
		return t, nil
	case []byte:
		data = t
	case string:
		head, body, ok := strings.Cut(t, ";base64,")
		if !ok || !strings.HasPrefix(head, "data:image/") {
			return nil, fmt.Errorf("the point holds an image: send its bytes (a Buffer) or a data URL")
		}
		var err error
		if data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(body)); err != nil {
			return nil, fmt.Errorf("the data URL of the image is damaged")
		}
	default:
		return nil, fmt.Errorf("the point holds an image: send its bytes (a Buffer) or a data URL")
	}
	if len(data) > maxImageSize {
		return nil, fmt.Errorf("an image may have at most %d MB", maxImageSize>>20)
	}
	typ := imageType(data)
	if typ == "" {
		return nil, fmt.Errorf("this is no image that a browser shows: use PNG, JPEG, GIF, WebP or BMP")
	}
	sum := sha256.Sum256(data)
	return &Image{ID: hex.EncodeToString(sum[:8]), Type: typ, Data: bytes.Clone(data)}, nil
}

func imageType(data []byte) string {
	if typ := http.DetectContentType(data); slices.Contains(imageTypes, typ) {
		return typ
	}
	return ""
}
