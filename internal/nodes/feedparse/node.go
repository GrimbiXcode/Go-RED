// Package feedparse provides the "feedparse" node: it reads an RSS or Atom
// feed at an interval and sends one message for every new or changed
// article. The messages have the shape of node-red-node-feedparser's.
package feedparse

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const (
	fetchTimeout = 30 * time.Second
	maxFeedBytes = 10 << 20
	maxSeen      = 20000
)

// Node holds the configuration and what was seen since the deploy.
type Node struct {
	url         string
	interval    time.Duration
	ignoreFirst bool
	sendArray   bool

	seen map[string]string // article id → publication date
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.url = c.String("url", "")
	if u, err := url.Parse(n.url); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("feedparse: an http or https address is required")
	}
	minutes := c.Float("interval", 15)
	if minutes <= 0 {
		minutes = 15
	}
	n.interval = max(time.Second, time.Duration(min(minutes, 527040)*float64(time.Minute)))
	n.ignoreFirst = c.Bool("ignorefirst", false)
	n.sendArray = c.Bool("sendarray", false)
	n.seen = map[string]string{}
	return nil
}

// Start implements registry.Starter: it reads the feed now and then at
// every interval, until ctx ends.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	rt, _ := base.Runtime(ctx)
	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	quiet := n.ignoreFirst
	for {
		err := n.check(ctx, out, quiet)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil && rt != nil:
			rt.Status(registry.Status{Fill: "red", Shape: "dot", Text: "failed"})
			rt.Error(fmt.Errorf("feedparse: %w", err), nil)
		case err == nil:
			quiet = false
			if rt != nil {
				rt.Status(registry.Status{Fill: "green", Shape: "dot"})
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// check reads the feed once. quiet only remembers what is there.
func (n *Node) check(ctx context.Context, out registry.Output, quiet bool) error {
	feed, err := fetch(ctx, n.url)
	if err != nil {
		return err
	}
	if n.sendArray {
		return registry.SendWait(ctx, out, 0, feed)
	}
	current := map[string]string{}
	for _, item := range feed["items"].([]any) {
		article := item.(map[string]any)
		id, _ := article["id"].(string)
		published, _ := article["published"].(string)
		before, known := n.seen[id]
		current[id] = published
		if known && before == published || quiet {
			continue
		}
		_ = registry.SendWait(ctx, out, 0, registry.Msg{
			"topic": article["title"], "payload": article["description"], "link": article["url"], "article": article, "feed": n.url,
		})
	}
	// An article that is missing once may come back, so it stays known until
	// there are too many.
	if len(n.seen)+len(current) > maxSeen {
		clear(n.seen)
	}
	maps.Copy(n.seen, current)
	return nil
}

func fetch(ctx context.Context, address string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Go-RED")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.8")
	resp, err := (&http.Client{Transport: hostguard.Transport()}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", address, resp.Status)
	}
	feed, err := parse(io.LimitReader(resp.Body, maxFeedBytes), resp.Header.Get("Content-Type"), address)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", address, err)
	}
	return feed, nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("feedparse", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "feedparse",
		Type:        "feedparse",
		Name:        "Feed",
		Description: "Reads an RSS or Atom feed and sends new articles",
		Category:    "network",
		Icon:        "rss",
		Tags:        []string{"rss", "atom", "news"},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "One message per new or changed article", Required: true}},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"url": {
					Type: "string", Label: "Address", Order: 1, Widget: registry.WidgetText, Default: "", Placeholder: "https://example.org/feed.xml",
				},
				"interval": {
					Type: "number", Label: "Check every", Order: 2, Widget: registry.WidgetDuration, Unit: "min", Default: 15.0, Min: base.FloatPtr(0),
				},
				"ignorefirst": {
					Type: "boolean", Label: "Skip articles that are there at the start", Order: 3, Widget: registry.WidgetBoolean, Default: false,
				},
				"sendarray": {
					Type: "boolean", Label: "Send the whole feed as one message", Order: 4, Widget: registry.WidgetBoolean, Default: false,
				},
			},
			Required: []string{"url"},
		},
		Help: "**Reads an RSS or Atom feed** at an interval and sends one message for every new or changed article: `msg.topic` (title), `msg.payload` (description), `msg.link` and `msg.article` with everything the feed says.\n\n" +
			"*Send the whole feed* sends the feed each time instead, with the articles in `msg.items`.\n\nWhat was seen is forgotten at the next deploy.\n\n" + base.NetworkHelp,
	})
	if err != nil {
		panic(err)
	}
}
