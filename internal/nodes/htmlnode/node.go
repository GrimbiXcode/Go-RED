// Package htmlnode provides the HTML node implementation (Node-RED type ID
// "html" - named htmlnode here to avoid shadowing the imported
// golang.org/x/net/html package within this file).
//
// HTML extracts content from an HTML string in msg.payload using a CSS
// selector and writes the result(s) to msg.payload.
//
// Scope cut vs. Node-RED (which uses cheerio, a full CSS selector engine -
// see docs/NODE_PALETTE_PLAN.md): only a minimal selector subset is
// supported, parsed and matched by hand rather than via a new dependency:
//   - simple selectors: an optional tag name, an optional #id, and any
//     number of .class selectors, e.g. "div.card#main"
//   - the descendant combinator (whitespace), e.g. "div.card p"
//
// Not supported: child (>), sibling (+, ~) combinators, attribute
// selectors ([href]), pseudo-classes (:nth-child, :first-child, ...), * or
// comma-separated selector lists; they are an error of the message.
package htmlnode

import (
	"context"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"golang.org/x/net/html"
)

// unsupported are the characters of selectors that would silently match nothing.
const unsupported = ">+~[]:,*"

// Node holds an HTML node's configuration.
type Node struct {
	// Selector is the (subset) CSS selector to match.
	Selector string
	// Ret is "html" (outer markup, the default), "text" (concatenated text
	// content), or "attr" (the value of Attr).
	Ret string
	// Attr is the attribute name to extract when Ret is "attr".
	Attr string
}

// Receive parses msg.payload as HTML and extracts every element matching
// Selector. A single match is written as a bare value; multiple matches (or
// zero) are written as an array.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	payload, ok := base.AsText(msg["payload"])
	if !ok {
		return fmt.Errorf("html: payload must be a string, got %T", msg["payload"])
	}

	if i := strings.IndexAny(n.Selector, unsupported); i >= 0 {
		return fmt.Errorf("html: %q is not supported in the selector %q, only tag, .class, #id and descendants", n.Selector[i:i+1], n.Selector)
	}

	doc, err := html.Parse(strings.NewReader(payload))
	if err != nil {
		return fmt.Errorf("html: %w", err)
	}

	matches := selectAll(doc, parseSelector(n.Selector))

	results := make([]interface{}, len(matches))
	for i, m := range matches {
		switch n.Ret {
		case "text":
			results[i] = textContent(m)
		case "attr":
			results[i] = getAttr(m, n.Attr)
		default:
			results[i] = renderHTML(m)
		}
	}

	if len(results) == 1 {
		msg["payload"] = results[0]
	} else {
		msg["payload"] = results
	}
	out.Send(0, msg)
	return nil
}

// simpleSelector is one whitespace-separated part of Selector: an optional
// tag name plus any number of #id/.class requirements.
type simpleSelector struct {
	Tag     string
	ID      string
	Classes []string
}

func parseSelector(sel string) []simpleSelector {
	fields := strings.Fields(sel)
	result := make([]simpleSelector, len(fields))
	for i, f := range fields {
		result[i] = parseSimpleSelector(f)
	}
	return result
}

func parseSimpleSelector(s string) simpleSelector {
	var ss simpleSelector
	i := 0
	for i < len(s) && s[i] != '.' && s[i] != '#' {
		i++
	}
	ss.Tag = s[:i]
	for i < len(s) {
		j := i + 1
		for j < len(s) && s[j] != '.' && s[j] != '#' {
			j++
		}
		switch s[i] {
		case '.':
			ss.Classes = append(ss.Classes, s[i+1:j])
		case '#':
			ss.ID = s[i+1 : j]
		}
		i = j
	}
	return ss
}

func matchesSimple(n *html.Node, ss simpleSelector) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if ss.Tag != "" && n.Data != ss.Tag {
		return false
	}
	if ss.ID != "" && getAttr(n, "id") != ss.ID {
		return false
	}
	for _, c := range ss.Classes {
		if !hasClass(n, c) {
			return false
		}
	}
	return true
}

// selectAll finds every node matching the last simpleSelector in the chain
// whose ancestors also satisfy the earlier ones, in order (a descendant
// combinator match - not a strict immediate-parent match).
func selectAll(root *html.Node, selectors []simpleSelector) []*html.Node {
	if len(selectors) == 0 {
		return nil
	}
	last := selectors[len(selectors)-1]

	var candidates []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if matchesSimple(n, last) {
			candidates = append(candidates, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)

	if len(selectors) == 1 {
		return candidates
	}

	ancestorSelectors := selectors[:len(selectors)-1]
	result := candidates[:0]
	for _, cand := range candidates {
		if ancestorsMatch(cand, ancestorSelectors) {
			result = append(result, cand)
		}
	}
	return result
}

// ancestorsMatch walks up from n's parent, consuming selectors from the end
// as each is matched by some ancestor (in order, but not necessarily
// consecutively) - true only if every selector was consumed.
func ancestorsMatch(n *html.Node, selectors []simpleSelector) bool {
	idx := len(selectors) - 1
	for p := n.Parent; p != nil && idx >= 0; p = p.Parent {
		if matchesSimple(p, selectors[idx]) {
			idx--
		}
	}
	return idx < 0
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(getAttr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func getAttr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func renderHTML(n *html.Node) string {
	var b strings.Builder
	if err := html.Render(&b, n); err != nil {
		return ""
	}
	return b.String()
}

// Validate checks Ret.
func (n *Node) Validate() error {
	switch n.Ret {
	case "", "html", "text", "attr":
		return nil
	default:
		return fmt.Errorf("html: unsupported ret %q", n.Ret)
	}
}

// SetConfig implements registry.Node; it returns Validate's error.
func (n *Node) SetConfig(config map[string]any) error {
	if s, ok := config["selector"].(string); ok {
		n.Selector = s
	}
	n.Ret = "html"
	if r, ok := config["ret"].(string); ok && r != "" {
		n.Ret = r
	}
	if a, ok := config["attr"].(string); ok {
		n.Attr = a
	}
	return n.Validate()
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("html", func() registry.Node {
		return &Node{Ret: "html"}
	}, registry.NodeMetadata{
		ID:          "html",
		Type:        "html",
		Name:        "HTML",
		Description: "Extracts elements from HTML with a CSS selector",
		Category:    "parser",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message with an HTML string payload", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message with the extracted content", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"selector": {
					Type:        "string",
					Default:     "",
					Label:       "CSS selector",
					Order:       1,
					Widget:      "text",
					Placeholder: "div.content p",
					Description: "Only tag, .class, #id and descendants (space)",
				},
				"ret": {
					Type:    "string",
					Default: "html",
					Label:   "Return",
					Order:   2,
					Widget:  "select",
					Options: []registry.Option{{Value: "html", Label: "HTML"}, {Value: "text", Label: "Text"}, {Value: "attr", Label: "Attribute value"}},
				},
				"attr": {
					Type:        "string",
					Default:     "",
					Label:       "Attribute",
					Placeholder: "href",
					Order:       3,
					Widget:      "text",
					VisibleWhen: &registry.Condition{Property: "ret", Values: []string{"attr"}},
				},
			},
		},
		Help: "**Extracts elements from HTML** in `msg.payload` with a CSS selector and returns their HTML, text or an attribute.\n\nThe selector may name tags, `.class` and `#id`, with a space for \"somewhere inside\": `div.content p`. Anything else (`>`, `+`, `~`, `[...]`, `:...`, `*`, lists with commas) is an error.",
		Icon: "code-xml",
		Tags: []string{"parser", "html", "selector"},
	})
	if err != nil {
		panic(err)
	}
}
