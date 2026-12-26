package registry

import "regexp"

var secretRef = regexp.MustCompile(`^\$\{secret:([A-Za-z0-9][A-Za-z0-9._-]{0,127})\}$`)

// SecretRef returns the name in ${secret:name}. As the whole value of a
// credential property it stands for a secret the administrator releases to
// flows (hostguard.Secret); the engine puts it in when the node starts. The
// reference is no secret itself: it is shown, exported and kept in flow files.
func SecretRef(v any) (name string, ok bool) {
	s, _ := v.(string)
	m := secretRef.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1], true
}
