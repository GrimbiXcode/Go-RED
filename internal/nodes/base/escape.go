package base

import "strings"

var escapes = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t")

// Unescape reads \n, \r and \t in a one-line setting as the characters they
// stand for. Real line breaks and tabs stay as they are.
func Unescape(s string) string { return escapes.Replace(s) }
