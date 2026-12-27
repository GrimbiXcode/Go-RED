package fleetstatus

import (
	"regexp"
	"strconv"
	"strings"
)

// older reports whether version a is before b. Versions that are not
// numbers, such as "dev", are not older than anything.
func older(a, b string) bool {
	x, preX, okX := parseVersion(a)
	y, preY, okY := parseVersion(b)
	if !okX || !okY {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return preX && !preY
}

// afterRelease is what git describe adds to the release a build is based on;
// other suffixes such as rc1 stand for something before it.
var afterRelease = regexp.MustCompile(`^(\d+-g[0-9a-f]+(-dirty)?|dirty)$`)

// parseVersion reads "v2.1" or "2.1.3-rc1+build". A number alone may be a
// commit.
func parseVersion(s string) (numbers [3]int, pre, ok bool) {
	s, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "v"), "+")
	s, suffix, _ := strings.Cut(s, "-")
	pre = suffix != "" && !afterRelease.MatchString(suffix)
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > len(numbers) {
		return numbers, false, false
	}
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 31)
		if err != nil {
			return numbers, false, false
		}
		numbers[i] = int(v)
	}
	return numbers, pre, true
}
