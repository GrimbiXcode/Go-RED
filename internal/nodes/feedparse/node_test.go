package feedparse

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

const rss = `<?xml version="1.0" encoding="ISO-8859-1"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:atom="http://www.w3.org/2005/Atom">
<channel><title>News</title><atom:link href="http://x/self" rel="self"/><link>https://example.org/</link><description>D</description>
<item><title>Z` + "\xfc" + `rich &amp; co</title><link>/a</link><guid isPermaLink="false">g1</guid><pubDate>Fri, 02 Jan 2026 03:04:05 EST</pubDate>
<description><![CDATA[<b>Text</b>]]></description><content:encoded>Long&nbsp;text</content:encoded><dc:creator>Ada</dc:creator>
<category domain="d">c1</category><enclosure url="https://example.org/a.mp3" type="audio/mpeg" length="5"/></item>
<item><title>Two</title><guid>https://example.org/2</guid></item>
</channel></rss>`

const atom = `<feed xmlns="http://www.w3.org/2005/Atom" xml:lang="en"><title>A</title><link rel="self" href="/self"/><link href="/home"/>
<updated>2026-01-01T00:00:00Z</updated>
<entry><id>urn:1</id><title type="html">One &lt;i&gt;</title><link href="/1"/><updated>2026-01-02T00:00:00+01:00</updated>
<author><name>Bob</name><email>b@example.org</email></author><category term="t" label="T"/>
<content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">a <b title="&quot;">b</b> c &lt;</div></content></entry></feed>`

func TestParseRSS(t *testing.T) {
	feed, err := parse(strings.NewReader(rss), "text/xml", "https://example.org/feed")
	require.NoError(t, err)
	assert.Equal(t, "News", feed["title"])
	assert.Equal(t, "https://example.org/", feed["url"], "not the atom:link")
	items := feed["items"].([]any)
	require.Len(t, items, 2)
	one := items[0].(map[string]any)
	assert.Equal(t, "Zürich & co", one["title"])
	assert.Equal(t, "https://example.org/a", one["url"])
	assert.Equal(t, "g1", one["id"])
	assert.Equal(t, "2026-01-02T08:04:05.000Z", one["published"])
	assert.Equal(t, "<b>Text</b>", one["description"])
	assert.Equal(t, "Long\u00a0text", one["content"])
	assert.Equal(t, []any{map[string]any{"name": "Ada"}}, one["authors"])
	assert.Equal(t, []any{map[string]any{"url": "https://example.org/a.mp3", "mimeType": "audio/mpeg", "length": "5"}}, one["media"])
	two := items[1].(map[string]any)
	assert.Equal(t, "https://example.org/2", two["url"], "a permalink guid")
	assert.Nil(t, two["published"])

	// The charset of the answer wins over the document's.
	feed, err = parse(strings.NewReader(strings.Replace(rss, "\xfc", "ü", 1)), "text/xml; charset=utf-8", "")
	require.NoError(t, err)
	assert.Equal(t, "Zürich & co", feed["items"].([]any)[0].(map[string]any)["title"])
}

func TestParseAtomAndRSS1(t *testing.T) {
	feed, err := parse(strings.NewReader(atom), "", "https://example.org/feed")
	require.NoError(t, err)
	assert.Equal(t, "https://example.org/home", feed["url"])
	assert.Equal(t, "en", feed["language"])
	one := feed["items"].([]any)[0].(map[string]any)
	assert.Equal(t, "One <i>", one["title"])
	assert.Equal(t, "https://example.org/1", one["url"])
	assert.Equal(t, `<div>a <b title="&#34;">b</b> c &lt;</div>`, one["content"])
	assert.Equal(t, one["content"], one["description"])
	assert.Equal(t, "2026-01-01T23:00:00.000Z", one["published"])

	feed, err = parse(strings.NewReader(`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns="http://purl.org/rss/1.0/">
		<channel><title>Old</title></channel><item><title>I</title><link>http://x/1</link></item></rdf:RDF>`), "", "")
	require.NoError(t, err)
	assert.Equal(t, "Old", feed["title"])
	assert.Equal(t, "http://x/1", feed["items"].([]any)[0].(map[string]any)["id"])

	for _, bad := range []string{"", "<html></html>", "<rss><channel>", strings.Repeat("<a>", 200)} {
		_, err := parse(strings.NewReader(bad), "", "")
		assert.Error(t, err)
	}
}

func item(id, date string) string {
	return "<item><title>" + id + "</title><guid>" + id + "</guid><pubDate>" + date + "</pubDate></item>"
}

func TestSendsNewAndChangedArticles(t *testing.T) {
	var body atomic.Value
	const d1, d2 = "Fri, 02 Jan 2026 03:04:05 GMT", "Sat, 03 Jan 2026 03:04:05 GMT"
	body.Store(item("a", d1) + item("b", d1))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if body.Load() == "" {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte("<rss version='2.0'><channel>" + body.Load().(string) + "</channel></rss>"))
	}))
	defer server.Close()
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": server.URL, "ignorefirst": true}))
	rec := &nodetest.Recorder{}
	check := func(quiet bool) []string {
		rec.Reset()
		require.NoError(t, n.check(t.Context(), rec, quiet))
		topics := []string{}
		for _, m := range rec.Port(0) {
			topics = append(topics, m["topic"].(string))
		}
		return topics
	}
	assert.Empty(t, check(true))
	assert.Empty(t, check(false))
	body.Store(item("b", d2) + item("c", d1))
	assert.Equal(t, []string{"b", "c"}, check(false))
	body.Store(item("a", d1))
	assert.Empty(t, check(false), "an article that comes back is not new")
	body.Store("")
	assert.ErrorContains(t, n.check(t.Context(), rec, false), "500")

	assert.Error(t, (&Node{}).SetConfig(map[string]any{"url": "file:///etc/passwd"}))
}

// Undeploy must not wait for a server that does not answer.
func TestStartStopsWhileFetching(t *testing.T) {
	reached, release := make(chan struct{}, 1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	n := &Node{}
	require.NoError(t, n.SetConfig(map[string]any{"url": server.URL}))
	rec := &nodetest.Recorder{}
	stop := nodetest.Start(t, n, nodetest.Runtime(rec, registry.RuntimeOptions{}), rec)
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	stop()
	assert.Zero(t, rec.Len())
}
