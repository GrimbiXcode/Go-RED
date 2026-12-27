package httprequest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/encoding/htmlindex"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// How a server tells where its next page is (Node.Paging).
const (
	PagingNone   = "none"
	PagingLink   = "link"   // header Link: <address>; rel="next"
	PagingURL    = "url"    // address in the answer
	PagingToken  = "token"  // token in the answer, sent back as a parameter
	PagingNumber = "number" // counted until a page is empty
)

const (
	defaultMaxPages = 100
	// maxPagesTime bounds all pages of one message.
	maxPagesTime = 10 * time.Minute
	// maxPagedBytes bounds what one message collects.
	maxPagedBytes = 64 << 20
)

// page is what a flow gets of one page.
type page struct {
	*answer
	content interface{} // its list, or the whole answer
}

// pages fetches one page after the other and calls emit for each; last is
// true for the last one. An error means that pages are missing.
func (c *call) pages(ctx context.Context, first *answer, address *url.URL, emit func(p page, last bool) error) error {
	n := c.node
	number := n.PageStart
	var ready *page // the page before, not known to be the last one yet
	for count, got := 1, first; ; count++ {
		if got.status >= 300 {
			return fmt.Errorf("page %d: the server answered %d %s", count, got.status, http.StatusText(got.status))
		}
		body := got.payload()
		if got.cut {
			return fmt.Errorf("page %d is larger than %d MiB", count, maxResponseBytes>>20)
		}
		current := page{answer: got, content: body}
		var list []interface{}
		if n.PageItems != "" || n.Paging == PagingNumber || !n.PageEach {
			v, found := inAnswer(body, n.PageItems)
			var ok bool
			if list, ok = v.([]interface{}); !ok && !(found && v == nil) { // null: no entries
				return fmt.Errorf("page %d: there is no list %s", count, at(n.PageItems))
			}
			if list == nil {
				list = []interface{}{}
			}
			current.content = list
		}
		if n.Paging == PagingNumber && len(list) == 0 {
			if ready == nil {
				ready = &current
			}
			return emit(*ready, true)
		}
		if ready != nil {
			if err := emit(*ready, false); err != nil {
				return err
			}
		}
		ready = &current

		var next *url.URL
		if n.Paging == PagingNumber {
			number++
			next = withParameter(address, n.PageParameter, strconv.Itoa(number))
		} else {
			var err error
			if next, err = n.next(got, body, address); err != nil {
				return fmt.Errorf("page %d: %w", count, err)
			}
		}
		if next == nil {
			return emit(*ready, true)
		}
		if next.String() == address.String() {
			return fmt.Errorf("page %d names itself as the next page", count)
		}
		if count >= n.maxPages() {
			return fmt.Errorf("there are more than %d pages", n.maxPages())
		}
		address = next
		var err error
		if got, err = c.send(ctx, address); err != nil {
			return fmt.Errorf("page %d: %w", count+1, err)
		}
	}
}

// next is the address after the page got, nil if it was the last one.
func (n *Node) next(got *answer, body interface{}, address *url.URL) (*url.URL, error) {
	var link string
	switch n.Paging {
	case PagingLink:
		link = nextLink(got.header.Values("Link"))
	default:
		switch v, _ := inAnswer(body, n.PageNext); v := v.(type) {
		case nil, bool: // absent, null or false
		case string:
			link = v
		case float64:
			link = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			return nil, fmt.Errorf("%s is neither text nor a number", at(n.PageNext))
		}
		if n.Paging == PagingToken && link != "" {
			return withParameter(address, n.PageParameter, link), nil
		}
	}
	if link == "" {
		return nil, nil
	}
	next, err := got.address.Parse(link)
	if err != nil {
		return nil, errors.New("the address of the next page is not valid")
	}
	// Headers and login are meant for the server the node asks.
	if !httpclient.SameServer(address, next) {
		return nil, fmt.Errorf("the next page is on another server (%s://%s)", next.Scheme, next.Host)
	}
	next.Fragment = ""
	return next, nil
}

func (n *Node) maxPages() int {
	if n.MaxPages <= 0 {
		return defaultMaxPages
	}
	return n.MaxPages
}

func (n *Node) checkPaging() error {
	switch n.Paging {
	case "", PagingNone, PagingLink:
	case PagingURL:
		if n.PageNext == "" {
			return errors.New("where is the address of the next page?")
		}
	case PagingToken:
		if n.PageNext == "" || n.PageParameter == "" {
			return errors.New("the next page needs where its token is, and the parameter that sends it")
		}
	case PagingNumber:
		if n.PageParameter == "" {
			return errors.New("the parameter with the page number is missing")
		}
	default:
		return fmt.Errorf("unknown paging %q", n.Paging)
	}
	for _, path := range []string{n.PageNext, n.PageItems} {
		if _, err := typedvalue.ParsePath(path); err != nil {
			return err
		}
	}
	return nil
}

func withParameter(u *url.URL, name, value string) *url.URL {
	next := *u
	httpclient.SetQuery(&next, name, value)
	return &next
}

// inAnswer finds path in an answer; an empty path is the answer itself. A
// property with exactly this name comes first: "@odata.nextLink" is one.
func inAnswer(body interface{}, path string) (interface{}, bool) {
	if path == "" {
		return body, true
	}
	object, ok := body.(map[string]interface{})
	if !ok {
		return nil, false
	}
	if value, ok := object[path]; ok {
		return value, true
	}
	return typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: path}.Get(typedvalue.PropertyResolver{Message: object})
}

func at(path string) string {
	if path == "" {
		return "in the answer"
	}
	return fmt.Sprintf("at %q in the answer", path)
}

// nextLink finds the target of rel="next" in Link headers (RFC 8288).
func nextLink(headers []string) string {
	for _, rest := range headers {
		for {
			_, after, ok := strings.Cut(rest, "<")
			if !ok {
				break
			}
			target, parameters, ok := strings.Cut(after, ">")
			if !ok {
				break
			}
			// They end at a comma outside quotes.
			quoted, start := false, 0
			var list []string
			end := strings.IndexFunc(parameters, func(r rune) bool {
				if r == '"' {
					quoted = !quoted
				}
				return r == ',' && !quoted
			})
			if end < 0 {
				end = len(parameters)
			}
			rest, parameters = parameters[end:], parameters[:end]
			quoted = false
			for i, r := range parameters {
				if r == '"' {
					quoted = !quoted
				} else if r == ';' && !quoted {
					list = append(list, parameters[start:i])
					start = i + 1
				}
			}
			for _, parameter := range append(list, parameters[start:]) {
				name, value, _ := strings.Cut(strings.TrimSpace(parameter), "=")
				if !strings.EqualFold(strings.TrimSpace(name), "rel") {
					continue
				}
				for _, rel := range strings.Fields(strings.Trim(strings.TrimSpace(value), `"`)) {
					if strings.EqualFold(rel, "next") {
						return strings.TrimSpace(target)
					}
				}
			}
		}
	}
	return ""
}

// sendPages passes the pages on: each as a part of a sequence, or the lists
// of all in one message.
func (n *Node) sendPages(ctx context.Context, c *call, first *answer, address *url.URL, msg registry.Msg, out registry.Output) error {
	if n.PageEach {
		id, index := uuid.New().String(), 0
		delete(msg, "payload")
		return c.pages(ctx, first, address, func(p page, last bool) error {
			part := registry.CloneMsg(msg)
			p.describe(part)
			part["payload"] = p.content
			info := map[string]interface{}{"id": id, "index": float64(index), "type": "array", "property": "payload"}
			index++
			if last { // only now is it known
				info["count"] = float64(index)
			}
			part["parts"] = info
			out.Send(0, part)
			return nil
		})
	}
	all, size, count := []interface{}{}, 0, 0
	return c.pages(ctx, first, address, func(p page, last bool) error {
		all = append(all, p.content.([]interface{})...)
		count++
		if size += len(p.body); size > maxPagedBytes {
			return fmt.Errorf("the pages are larger than %d MiB together; send each page on its own instead", maxPagedBytes>>20)
		}
		if last {
			p.describe(msg)
			msg["payload"], msg["pages"] = all, float64(count)
			out.Send(0, msg)
		}
		return nil
	})
}

// describe sets everything of the answer but the payload.
func (a *answer) describe(msg registry.Msg) {
	msg["statusCode"] = float64(a.status)
	msg["headers"] = headerToMap(a.header)
}

// payload is the body: parsed if it is JSON, else text, or a buffer if it is
// none.
func (a *answer) payload() (v interface{}) {
	if isJSON(a.header.Get("Content-Type")) && json.Unmarshal(a.body, &v) == nil {
		return v
	}
	if text, ok := a.text(); ok {
		return text
	}
	return a.body
}

// text is the body in the character set the server names, or UTF-8. ok is
// false if it is not text in that.
func (a *answer) text() (s string, ok bool) {
	if _, params, err := mime.ParseMediaType(a.header.Get("Content-Type")); err == nil && params["charset"] != "" {
		if set, err := htmlindex.Get(params["charset"]); err == nil {
			if decoded, err := set.NewDecoder().Bytes(a.body); err == nil && !bytes.ContainsRune(decoded, utf8.RuneError) {
				return string(decoded), true
			}
		}
	}
	return strings.ToValidUTF8(string(a.body), "\uFFFD"), utf8.Valid(a.body)
}

// as is the body as the node is set to return it. An error comes with what
// payload makes of it.
func (a *answer) as(ret string) (v interface{}, err error) {
	switch ret {
	case ReturnText:
		text, _ := a.text()
		return text, nil
	case ReturnBuffer:
		return a.body, nil
	case ReturnObject:
		if err := json.Unmarshal(a.body, &v); err != nil {
			return a.payload(), fmt.Errorf("the answer is not JSON: %w", err)
		}
		return v, nil
	}
	return a.payload(), nil
}
