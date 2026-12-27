package knx

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Tag is a group address with a name.
type Tag struct {
	Name  string
	Group Group
	Type  Type
	Unit  string
}

// ParseETS reads the group addresses from an XML export of the ETS. A name
// that is there more than once gets its address behind it. Types that are
// not supported are left out, so these values come as bytes.
func ParseETS(text string) ([]Tag, error) {
	d := xml.NewDecoder(strings.NewReader(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff")))
	var tags []Tag
	names, seen, root := map[string]int{}, map[Group]bool{}, false
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the export of the ETS: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if !root && start.Name.Local != "GroupAddress-Export" {
			return nil, errors.New("this is not an XML export of group addresses from the ETS")
		}
		root = true
		if start.Name.Local != "GroupAddress" {
			continue
		}
		var name, address, types string
		for _, a := range start.Attr {
			switch a.Name.Local {
			case "Name":
				name = strings.TrimSpace(a.Value)
			case "Address":
				address = a.Value
			case "DPTs":
				types = a.Value
			}
		}
		t := Tag{Name: name}
		if t.Group, err = ParseGroup(address); err != nil {
			return nil, fmt.Errorf("the export of the ETS: %s: %w", name, err)
		}
		if seen[t.Group] {
			return nil, fmt.Errorf("the export of the ETS has the address %s twice", t.Group)
		}
		seen[t.Group] = true
		if first := strings.FieldsFunc(types, func(r rune) bool { return r == ' ' || r == ',' }); len(first) > 0 {
			t.Type, _ = ParseType(first[0])
			t.Unit = t.Type.Unit()
		}
		names[name]++
		tags = append(tags, t)
	}
	if !root {
		return nil, errors.New("this is not an XML export of group addresses from the ETS")
	}
	for i, t := range tags {
		if t.Name == "" {
			tags[i].Name = t.Group.String()
		} else if names[t.Name] > 1 {
			tags[i].Name = fmt.Sprintf("%s (%s)", t.Name, t.Group)
		}
	}
	return tags, nil
}
