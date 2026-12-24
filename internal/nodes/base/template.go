package base

import (
	"regexp"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

var tagPattern = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.]+)\s*\}\}`)

// RenderTemplate replaces every {{path}} in text with the string form of
// msg's value at that dot-path (empty if missing).
func RenderTemplate(text string, msg registry.Msg) string {
	return tagPattern.ReplaceAllStringFunc(text, func(match string) string {
		path := tagPattern.FindStringSubmatch(match)[1]
		val, _ := (typedvalue.Value{Type: typedvalue.TypeMsg, Value: path}).Resolve(typedvalue.Resolver{Message: msg})
		return ToString(val)
	})
}
