package filetransfer

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"

	"golang.org/x/text/encoding/charmap"

	"github.com/GrimbiXcode/Go-RED/internal/filestore"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// What msg.payload is for a file.
const (
	asBuffer = "buffer"
	asText   = "text"
	asANSI   = "windows-1252" // text, as many ERP systems write it
	asNone   = "none"         // the file is not read
)

const mb = 1 << 20

var utf8Mark = []byte("\ufeff")

func checkFormat(format string, none bool) error {
	switch format {
	case asBuffer, asText, asANSI:
		return nil
	case asNone:
		if none {
			return nil
		}
	}
	return fmt.Errorf("unknown payload %q", format)
}

func decode(data []byte, format string) (any, error) {
	switch format {
	case asText:
		return string(bytes.TrimPrefix(data, utf8Mark)), nil
	case asANSI:
		text, err := charmap.Windows1252.NewDecoder().Bytes(data)
		return string(text), err
	}
	return data, nil
}

func encode(payload any, format string) ([]byte, error) {
	data, err := base.ToBytes(payload)
	if _, raw := payload.([]byte); err == nil && format == asANSI && !raw {
		if data, err = charmap.Windows1252.NewEncoder().Bytes(data); err != nil {
			return nil, errors.New("the text has characters that Windows-1252 does not know")
		}
	}
	return data, err
}

// describe tells the message about a file.
func describe(msg registry.Msg, f filestore.File) {
	msg["filename"], msg["file"], msg["size"], msg["modified"] = f.Path, f.Name(), float64(f.Size), float64(f.Modified.UnixMilli())
}

// patterns are names with * and ?, such as "*.csv".
type patterns []string

func parsePatterns(text string) (patterns, error) {
	list := base.TrimmedList(strings.Split(text, ","))
	for _, p := range list {
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("the pattern %q is not valid", p)
		}
	}
	return list, nil
}

// match reports whether a name fits. Without a pattern everything does,
// upper and lower case are the same, and hidden files, such as those that are
// not complete yet, must be asked for.
func (list patterns) match(name string) bool {
	hidden := strings.HasPrefix(name, ".")
	if len(list) == 0 {
		return !hidden
	}
	for _, p := range list {
		if ok, _ := path.Match(strings.ToLower(p), strings.ToLower(name)); ok && (!hidden || strings.HasPrefix(p, ".")) {
			return true
		}
	}
	return false
}
