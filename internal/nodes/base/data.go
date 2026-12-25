package base

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What a node makes of bytes it received, with Node-RED's names. Bytes that
// are not text are a []byte in a message, never a string: a string is always
// valid UTF-8.
const (
	DataAuto       = "auto"        // text if it is valid UTF-8, else a buffer
	DataAutoDetect = "auto-detect" // the same, and JSON is parsed
	DataText       = "utf8"        // always text; what is no UTF-8 becomes U+FFFD
	DataBuffer     = "buffer"
	DataJSON       = "json" // parsed; anything else is an error
	DataBase64     = "base64"
)

var dataTypes = []string{DataAuto, DataAutoDetect, DataText, DataBuffer, DataJSON, DataBase64}

// DecodeData turns received bytes into the value of a message property. It takes
// data over. An empty datatype is DataAuto.
func DecodeData(data []byte, datatype string) (any, error) {
	switch datatype {
	case DataBuffer:
		return data, nil
	case DataBase64:
		return base64.StdEncoding.EncodeToString(data), nil
	case DataText:
		return strings.ToValidUTF8(string(data), "\uFFFD"), nil
	case DataJSON:
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, fmt.Errorf("not JSON: %w", err)
		}
		return v, nil
	}
	if !utf8.Valid(data) {
		return data, nil
	}
	if datatype == DataAutoDetect {
		var v any
		if json.Unmarshal(data, &v) == nil {
			return v, nil
		}
	}
	return string(data), nil
}

// TextOrBuffer is DecodeData with DataAuto.
func TextOrBuffer(data []byte) any {
	v, _ := DecodeData(data, DataAuto)
	return v
}

// ValidDataType reports whether DecodeData knows datatype.
func ValidDataType(datatype string) bool { return slices.Contains(dataTypes, datatype) }

// DataTypeProperty is the config property for DecodeData's datatype.
func DataTypeProperty(order int) registry.Property {
	return registry.Property{
		Type:    "string",
		Default: DataAuto,
		Label:   "Payload",
		Order:   order,
		Widget:  registry.WidgetSelect,
		Options: []registry.Option{
			{Value: DataAuto, Label: "Text, or a buffer if it is none"},
			{Value: DataAutoDetect, Label: "Parsed JSON, else text or a buffer"},
			{Value: DataText, Label: "Text (UTF-8)"},
			{Value: DataBuffer, Label: "Buffer"},
			{Value: DataJSON, Label: "Parsed JSON, anything else is an error"},
			{Value: DataBase64, Label: "Text in base64"},
		},
	}
}

// AsText returns the text of a string or of a buffer, for nodes that parse
// text. What is no UTF-8 in a buffer becomes U+FFFD.
func AsText(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case []byte:
		return strings.ToValidUTF8(string(t), "\uFFFD"), true
	}
	return "", false
}
