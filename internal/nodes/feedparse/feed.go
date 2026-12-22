package feedparse

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
)

// element is a node of the parsed document. Its children include its text,
// as nameless elements, to keep the order of mixed content.
type element struct {
	space, name string
	attrs       []xml.Attr
	text        strings.Builder
	children    []*element
}

const (
	maxDepth  = 100
	contentNS = "http://purl.org/rss/1.0/modules/content/"
	dublinNS  = "http://purl.org/dc/elements/1.1/"
	mediaNS   = "http://search.yahoo.com/mrss/"
	itunesNS  = "http://www.itunes.com/dtds/podcast-1.0.dtd"
	rss1NS    = "http://purl.org/rss/1.0/"
)

// parseTree reads an XML document. Feeds are often not quite well-formed,
// so the decoder is lenient and knows HTML's entities.
func parseTree(r io.Reader, contentType string) (*element, error) {
	convert := charset.NewReaderLabel
	if _, params, err := mime.ParseMediaType(contentType); err == nil && params["charset"] != "" {
		// The server's word counts more than the document's.
		if decoded, err := charset.NewReaderLabel(params["charset"], r); err == nil {
			r = decoded
			convert = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
		}
	}
	d := xml.NewDecoder(r)
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = convert
	var stack []*element
	for {
		token, err := d.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("the document is empty or ends early")
			}
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if len(stack) == maxDepth {
				return nil, errors.New("the document is nested too deeply")
			}
			e := &element{space: t.Name.Space, name: t.Name.Local, attrs: t.Copy().Attr}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, e)
			}
			stack = append(stack, e)
		case xml.CharData:
			if len(stack) > 0 {
				e, text := stack[len(stack)-1], &element{}
				e.text.Write(t)
				text.text.Write(t)
				e.children = append(e.children, text)
			}
		case xml.EndElement:
			if len(stack) == 1 {
				return stack[0], nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

func (e *element) attr(name string) string {
	for _, a := range e.attrs {
		if a.Name.Local == name {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

// all returns the children with this name; space "" means the feed's own
// vocabulary: no namespace, that of the element itself, or RSS 1.0.
func (e *element) all(space, name string) []*element {
	var out []*element
	for _, c := range e.children {
		own := c.space == "" || c.space == e.space || c.space == rss1NS
		if c.name == name && (c.space == space || space == "" && own) {
			out = append(out, c)
		}
	}
	return out
}

func (e *element) first(space, name string) *element {
	if all := e.all(space, name); len(all) > 0 {
		return all[0]
	}
	return &element{}
}

func (e *element) value() string { return strings.TrimSpace(e.text.String()) }

// content is an Atom text construct: text, escaped HTML, or XHTML elements.
func (e *element) content() string {
	if e.attr("type") != "xhtml" {
		return e.value()
	}
	var b strings.Builder
	for _, c := range e.children {
		c.writeXHTML(&b)
	}
	return b.String()
}

// writeXHTML writes the element back as markup.
func (e *element) writeXHTML(b *strings.Builder) {
	if e.name == "" {
		_ = xml.EscapeText(b, []byte(e.text.String()))
		return
	}
	b.WriteString("<" + e.name)
	for _, a := range e.attrs {
		if a.Name.Local != "xmlns" && a.Name.Space != "xmlns" {
			b.WriteString(" " + a.Name.Local + `="`)
			_ = xml.EscapeText(b, []byte(a.Value))
			b.WriteString(`"`)
		}
	}
	b.WriteString(">")
	for _, c := range e.children {
		c.writeXHTML(b)
	}
	b.WriteString("</" + e.name + ">")
}

// parse reads an RSS (0.9x, 1.0, 2.0) or Atom document into the shape
// Node-RED's node sends: feed properties and "items". Properties without a
// value are null.
func parse(r io.Reader, contentType, address string) (map[string]any, error) {
	root, err := parseTree(r, contentType)
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(address)
	var feed map[string]any
	var items []*element
	switch root.name {
	case "rss", "RDF":
		channel := root.first("", "channel")
		feed = rssFeed(channel, base)
		feed["meta"] = map[string]any{"type": "rss", "version": orNull(firstOf(root.attr("version"), map[bool]string{true: "1.0"}[root.name == "RDF"]))}
		items = append(channel.all("", "item"), root.all("", "item")...)
	case "feed":
		feed = atomFeed(root, base)
		feed["meta"] = map[string]any{"type": "atom", "version": "1.0"}
		items = root.all("", "entry")
	default:
		return nil, fmt.Errorf("a <%s> document is not an RSS or Atom feed", root.name)
	}
	list := make([]any, 0, len(items))
	for _, item := range items {
		if root.name == "feed" {
			list = append(list, atomItem(item, base))
		} else {
			list = append(list, rssItem(item, base))
		}
	}
	feed["items"] = list
	return feed, nil
}

func rssFeed(e *element, base *url.URL) map[string]any {
	return map[string]any{
		"title":       orNull(e.first("", "title").value()),
		"description": orNull(e.first("", "description").value()),
		"url":         link(base, e.first("", "link").value()),
		"language":    orNull(firstOf(e.first("", "language").value(), e.first(dublinNS, "language").value())),
		"copyright":   orNull(firstOf(e.first("", "copyright").value(), e.first(dublinNS, "rights").value())),
		"published":   date(firstOf(e.first("", "pubDate").value(), e.first(dublinNS, "date").value())),
		"updated":     date(firstOf(e.first("", "lastBuildDate").value(), e.first("", "pubDate").value())),
		"image":       image(base, firstOf(e.first("", "image").first("", "url").value(), e.first(itunesNS, "image").attr("href"))),
		"categories":  categories(e),
	}
}

func rssItem(e *element, base *url.URL) map[string]any {
	guid := e.first("", "guid")
	address := e.first("", "link").value()
	if address == "" && guid.value() != "" && guid.attr("isPermaLink") != "false" {
		address = guid.value()
	}
	var authors []any
	for _, a := range append(e.all("", "author"), e.all(dublinNS, "creator")...) {
		if v := a.value(); v != "" {
			authors = append(authors, map[string]any{"name": v})
		}
	}
	content := e.first(contentNS, "encoded").value()
	published := date(firstOf(e.first("", "pubDate").value(), e.first(dublinNS, "date").value()))
	return map[string]any{
		"id":          orNull(firstOf(guid.value(), address, e.first("", "title").value())),
		"title":       orNull(e.first("", "title").value()),
		"description": orNull(firstOf(e.first("", "description").value(), content)),
		"content":     orNull(content),
		"url":         link(base, address),
		"published":   published,
		"updated":     published,
		"image":       image(base, e.first(mediaNS, "thumbnail").attr("url")),
		"media":       media(append(e.all("", "enclosure"), e.all(mediaNS, "content")...), base, "url"),
		"authors":     orEmpty(authors),
		"categories":  categories(e),
	}
}

func atomFeed(e *element, base *url.URL) map[string]any {
	return map[string]any{
		"title":       orNull(e.first("", "title").content()),
		"description": orNull(e.first("", "subtitle").content()),
		"url":         link(base, atomLink(e, "alternate")),
		"language":    orNull(e.attr("lang")),
		"copyright":   orNull(e.first("", "rights").content()),
		"published":   date(e.first("", "updated").value()),
		"updated":     date(e.first("", "updated").value()),
		"image":       image(base, firstOf(e.first("", "logo").value(), e.first("", "icon").value())),
		"categories":  categories(e),
	}
}

func atomItem(e *element, base *url.URL) map[string]any {
	address := atomLink(e, "alternate")
	var authors []any
	for _, a := range e.all("", "author") {
		authors = append(authors, map[string]any{
			"name": orNull(a.first("", "name").value()), "email": orNull(a.first("", "email").value()), "url": link(base, a.first("", "uri").value()),
		})
	}
	var enclosures []*element
	for _, l := range e.all("", "link") {
		if l.attr("rel") == "enclosure" {
			enclosures = append(enclosures, l)
		}
	}
	content := e.first("", "content").content()
	updated := e.first("", "updated").value()
	return map[string]any{
		"id":          orNull(firstOf(e.first("", "id").value(), address)),
		"title":       orNull(e.first("", "title").content()),
		"description": orNull(firstOf(e.first("", "summary").content(), content)),
		"content":     orNull(content),
		"url":         link(base, address),
		"published":   date(firstOf(e.first("", "published").value(), updated)),
		"updated":     date(updated),
		"image":       image(base, e.first(mediaNS, "thumbnail").attr("url")),
		"media":       media(enclosures, base, "href"),
		"authors":     orEmpty(authors),
		"categories":  categories(e),
	}
}

func atomLink(e *element, rel string) string {
	for _, l := range e.all("", "link") {
		if r := l.attr("rel"); r == rel || r == "" {
			return l.attr("href")
		}
	}
	return ""
}

func categories(e *element) []any {
	out := []any{}
	for _, c := range e.all("", "category") {
		if term := firstOf(c.attr("term"), c.value()); term != "" {
			out = append(out, map[string]any{"term": term, "label": firstOf(c.attr("label"), term), "url": orNull(firstOf(c.attr("scheme"), c.attr("domain")))})
		}
	}
	return out
}

func media(elements []*element, base *url.URL, attr string) []any {
	out := []any{}
	for _, m := range elements {
		if address := link(base, m.attr(attr)); address != nil {
			out = append(out, map[string]any{"url": address, "mimeType": orNull(m.attr("type")), "length": orNull(m.attr("length"))})
		}
	}
	return out
}

func image(base *url.URL, address string) any {
	if u := link(base, address); u != nil {
		return map[string]any{"url": u}
	}
	return nil
}

// link resolves a possibly relative address; nil when there is none.
func link(base *url.URL, address string) any {
	if address == "" {
		return nil
	}
	if u, err := url.Parse(address); err == nil && base != nil {
		return base.ResolveReference(u).String()
	}
	return address
}

var dateLayouts = []string{
	time.RFC3339, time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"Mon, 2 Jan 2006 15:04 -0700", "Mon, 2 Jan 2006 15:04 MST", "2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 MST",
	time.RFC822Z, time.RFC822, "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02 15:04:05", "2006-01-02",
}

// North American zones, which RFC 822 allows and time.Parse does not know.
var zones = strings.NewReplacer(" EST", " -0500", " EDT", " -0400", " CST", " -0600", " CDT", " -0500", " MST", " -0700", " MDT", " -0600", " PST", " -0800", " PDT", " -0700")

// date returns the time as JavaScript writes one into JSON; nil when text
// is not a date.
func date(text string) any {
	text = zones.Replace(text)
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	}
	return nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func orEmpty(list []any) []any {
	if list == nil {
		return []any{}
	}
	return list
}
