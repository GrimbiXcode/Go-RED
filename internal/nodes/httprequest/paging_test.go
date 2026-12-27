package httprequest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/join"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// orders serves 1 to 5, two on a page, in the way its path names.
func orders(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"), "every page needs the login")
		assert.Equal(t, "7", r.URL.Query().Get("plant"), "the rest of the query stays")
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		list := []any{}
		for i := 2*page - 1; i <= min(2*page, 5); i++ {
			list = append(list, i)
		}
		w.Header().Set("Content-Type", "application/json")
		answer, more := any(list), page < 3
		following := fmt.Sprintf("%s?plant=7&page=%d", r.URL.Path, page+1)
		switch r.URL.Path {
		case "/link":
			w.Header().Add("Link", `<`+srv.URL+`/link?plant=7>; rel="first"; title="a, b"`)
			if more {
				w.Header().Add("Link", `</x>; rel=last, <`+following+`>; title="next, please"; rel="next"`)
			}
		case "/url":
			paging := map[string]any{"next": nil}
			if more {
				paging["next"] = srv.URL + following
			}
			answer = map[string]any{"data": list, "paging": paging}
		case "/token":
			object := map[string]any{"data": list}
			if more {
				object["cursor"] = page + 1
			}
			answer = object
		}
		assert.NoError(t, json.NewEncoder(w).Encode(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

var pagings = map[string]map[string]any{
	"link":   {"paging": "link"},
	"url":    {"paging": "url", "pageNext": "paging.next", "pageItems": "data"},
	"token":  {"paging": "token", "pageNext": "cursor", "pageParameter": "page", "pageItems": "data"},
	"number": {"paging": "number", "pageParameter": "page"},
}

func paged(t *testing.T, srv *httptest.Server, name string, more map[string]any) *Node {
	config := map[string]any{"authType": "bearer", "password": "tok"}
	for k, v := range pagings[name] {
		config[k] = v
	}
	for k, v := range more {
		config[k] = v
	}
	return configured(t, srv.URL+"/"+name+"?plant=7", config)
}

func TestPaging(t *testing.T) {
	srv := orders(t)
	all := []interface{}{1.0, 2.0, 3.0, 4.0, 5.0}
	for name := range pagings {
		out, err := nodetest.Single(t, context.Background(), paged(t, srv, name, nil), registry.Msg{"topic": "o"})
		require.NoError(t, err, name)
		assert.Equal(t, all, out["payload"], name)
		assert.Equal(t, 3.0, out["pages"], name)
		assert.Equal(t, 200.0, out["statusCode"], name)
		assert.Equal(t, "o", out["topic"], name)

		// One by one, and joined again.
		rec, err := nodetest.Run(context.Background(), paged(t, srv, name, map[string]any{"pageOutput": "each"}), registry.Msg{"topic": "o"})
		require.NoError(t, err, name)
		parts := rec.Port(0)
		require.Len(t, parts, 3, name)
		assert.Equal(t, []interface{}{3.0, 4.0}, parts[1]["payload"], name)
		assert.NotContains(t, parts[1]["parts"], "count", name)
		assert.Equal(t, 3.0, parts[2]["parts"].(map[string]interface{})["count"], name)
		var joined []registry.Msg
		together := &join.Node{}
		for _, part := range parts {
			rec, err := nodetest.Run(context.Background(), together, part)
			require.NoError(t, err, name)
			joined = append(joined, rec.Port(0)...)
		}
		require.Len(t, joined, 1, name)
		assert.Equal(t, []interface{}{all[:2:2], all[2:4:4], all[4:]}, joined[0]["payload"], name)

		_, err = nodetest.Single(t, context.Background(), paged(t, srv, name, map[string]any{"maxPages": 2.0}), registry.Msg{})
		assert.ErrorContains(t, err, "more than 2 pages", name)
	}
	out, err := nodetest.Single(t, context.Background(), paged(t, srv, "number", map[string]any{"pageStart": 9.0}), registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{}, out["payload"], "an empty list is a page too")
}

func TestPaging_NeverLooksComplete(t *testing.T) {
	var asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("another server was asked") }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("p") == "2" {
			w.WriteHeader(500)
			return
		}
		next := map[string]string{"/fails": "?p=2", "/self": "/self", "/other": other.URL, "/list": ""}[r.URL.Path]
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []int{1}, "next": next})
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/fails": "page 2: the server answered 500", "/self": "names itself", "/other": "another server"} {
		n := configured(t, srv.URL+path, map[string]any{"paging": "url", "pageNext": "next", "pageItems": "items"})
		rec, err := nodetest.Run(context.Background(), n, registry.Msg{})
		assert.ErrorContains(t, err, want)
		assert.Empty(t, rec.All())
	}
	n := configured(t, srv.URL+"/list", map[string]any{"paging": "url", "pageNext": "next", "pageItems": "itmes"})
	_, err := nodetest.Single(t, context.Background(), n, registry.Msg{})
	assert.ErrorContains(t, err, `no list at "itmes"`, "a wrong path is no empty list")

	// The first answer is a refusal: nothing to follow.
	n = configured(t, srv.URL+"/fails?p=2", map[string]any{"paging": "link"})
	out, err := nodetest.Single(t, context.Background(), n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, 500.0, out["statusCode"])
}

// OData calls the next page "@odata.nextLink", a name with a dot in it.
func TestPaging_NameWithADot(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.RawQuery == "" {
			_, _ = w.Write([]byte(`{"value":[1],"@odata.nextLink":"` + srv.URL + `/?p=2"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":[2]}`))
	}))
	defer srv.Close()
	n := configured(t, srv.URL, map[string]any{"paging": "url", "pageNext": "@odata.nextLink", "pageItems": "value"})
	out, err := nodetest.Single(t, context.Background(), n, registry.Msg{})
	require.NoError(t, err)
	assert.Equal(t, []any{1.0, 2.0}, out["payload"])
}

func TestPaging_Config(t *testing.T) {
	for _, bad := range []map[string]any{{"paging": "url"}, {"paging": "token", "pageNext": "x"}, {"paging": "number"}, {"paging": "x"}, {"paging": "url", "pageNext": "a..b"}} {
		bad["url"] = "http://x"
		assert.Error(t, (&Node{}).SetConfig(bad), bad)
	}
}

func TestNextLink(t *testing.T) {
	for header, want := range map[string]string{
		`</a>; rel="next"`: "/a",
		`</a,b;c>; rel="prev", </c>; REL="last Next"`: "/c",
		`</a>; title="x; rel=next"`:                   "",
		`</a>`:                                        "",
		`</a`:                                         "",
	} {
		assert.Equal(t, want, nextLink([]string{header}), header)
	}
	_, err := url.Parse(nextLink(nil))
	assert.NoError(t, err)
}
