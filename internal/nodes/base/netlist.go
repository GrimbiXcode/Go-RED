package base

import (
	"fmt"
	"net/netip"
	"strings"
)

// TrimmedList returns the items of list without surrounding space and
// without empty ones, which the editor's list widget leaves behind.
func TrimmedList(list []string) []string {
	var out []string
	for _, item := range list {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Prefixes parses IP addresses and networks ("10.0.0.5", "10.0.0.0/24").
func Prefixes(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range TrimmedList(list) {
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap().WithZone("")
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("%q is neither an IP address nor a network such as 10.0.0.0/24", item)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}
