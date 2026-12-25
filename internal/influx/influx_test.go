package influx

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var noon = time.Date(2026, 1, 31, 12, 0, 0, 5, time.UTC)

func TestLine(t *testing.T) {
	p := Point{Measurement: "air, inside", Tags: map[string]string{"b": "", "line 1": "a=b,c", "a": `x\y`}, Time: noon,
		Fields: map[string]any{"f": 1.5, "i": int64(-3), "on": true, "s": "a \"b\" \\ c\nd", "big": 1e21}}
	line, err := V2.Line(p)
	require.NoError(t, err)
	assert.Equal(t, `air\,\ inside,a=x\y,line\ 1=a\=b\,c big=1e+21,f=1.5,i=-3i,on=true,s="a \"b\" \\ c`+"\n"+`d" 1769860800000000005`, line)
	line, err = V3.Line(Point{Measurement: "m", Tags: map[string]string{"a": `x\,y`}, Fields: map[string]any{"f": 1.0}, Time: noon})
	require.NoError(t, err)
	assert.Equal(t, `m,a=x\\\,y f=1 1769860800000000005`, line, "version 3 reads a backslash as an escape")
}

func TestLine_WhatCannotBeStored(t *testing.T) {
	field := map[string]any{"f": 1.0}
	for want, p := range map[string]Point{
		"is empty":             {Fields: field},
		"start with #":         {Measurement: "#m", Fields: field},
		"no field":             {Measurement: "m"},
		"the name time":        {Measurement: "m", Fields: map[string]any{"time": 1.0}},
		"is a tag and a field": {Measurement: "m", Tags: map[string]string{"f": "x"}, Fields: field},
		"a line break":         {Measurement: "m", Tags: map[string]string{"t": "a\nb f=2"}, Fields: field},
		"with a backslash":     {Measurement: "m", Tags: map[string]string{"t": `a\`}, Fields: field},
		"NaN cannot":           {Measurement: "m", Fields: map[string]any{"f": math.NaN()}},
		"a []uint8 cannot":     {Measurement: "m", Fields: map[string]any{"f": []byte{1}}},
		"the time 9999":        {Measurement: "m", Fields: field, Time: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if p.Time.IsZero() {
			p.Time = noon
		}
		for _, v := range []Version{V1, V2, V3} {
			_, err := v.Line(p)
			assert.ErrorContains(t, err, want)
		}
	}
}

type request struct {
	path, body, login string
	query             url.Values
}

// server answers every request with status and body.
func server(t *testing.T, v Version, status int, body string) (*Client, *request) {
	got := &request{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var from io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			from, _ = gzip.NewReader(r.Body)
		}
		data, _ := io.ReadAll(from)
		*got = request{r.URL.Path, string(data), r.Header.Get("Authorization"), r.URL.Query()}
		if status/100 == 3 {
			w.Header().Set("Location", "https://elsewhere.example.com/")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	u, err := url.Parse(s.URL + "/influx/")
	require.NoError(t, err)
	return &Client{Version: v, URL: u, Org: "acme", Database: "plant", User: "u", Password: "p", Token: "topsecret"}, got
}

func TestWrite(t *testing.T) {
	for v, want := range map[Version]request{
		V1: {path: "/influx/write", login: "Basic dTpw", query: url.Values{"db": {"plant"}, "rp": {"year"}, "precision": {"ns"}}},
		V2: {path: "/influx/api/v2/write", login: "Token topsecret", query: url.Values{"org": {"acme"}, "bucket": {"plant"}, "precision": {"ns"}}},
		V3: {path: "/influx/api/v3/write_lp", login: "Bearer topsecret", query: url.Values{"db": {"plant"}, "precision": {"nanosecond"}, "accept_partial": {"false"}}},
	} {
		c, got := server(t, v, 204, "")
		c.Retention = "year"
		for _, lines := range []string{"m f=1 1", strings.Repeat("m f=1 1\n", 1000)} {
			want.body = lines
			require.NoError(t, c.Write(context.Background(), http.DefaultClient, lines))
			assert.Equal(t, want, *got)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, test := range []struct {
		status          int
		body, want      string
		refused, denied bool
	}{
		{400, `{"error":"partial write: field type conflict"}`, "InfluxDB: partial write: field type conflict (status 400)", true, false},
		{422, `{"code":"unprocessable entity","message":"conflict"}`, "InfluxDB: conflict (status 422)", true, false},
		{400, `{"error":"partial write","data":[{"error_message":"bad","line_number":1}]}`, "InfluxDB: partial write: bad (status 400)", true, false},
		{400, `{"error":"parsing","data":{"error_message":"bad"}}`, "InfluxDB: parsing: bad (status 400)", true, false},
		{413, "", "InfluxDB answered with status 413", true, false},
		{401, `{"code":"unauthorized","message":"unauthorized access"}`, "InfluxDB: unauthorized access (status 401)", false, true},
		{404, "404 page not found\n", "InfluxDB: 404 page not found (status 404)", false, false},
		{502, "<html>Bad gateway</html>", "InfluxDB answered with status 502", false, false},
		{301, "", "InfluxDB: the address redirects to https://elsewhere.example.com/ (status 301)", false, false},
	} {
		c, _ := server(t, V2, test.status, test.body)
		err := c.Write(context.Background(), http.DefaultClient, "m f=1 1")
		assert.EqualError(t, err, test.want)
		assert.Equal(t, test.refused, Refused(err), test.want)
		assert.Equal(t, test.denied, Denied(err), test.want)
	}
	assert.False(t, Refused(errors.New("x")))
}

func TestQuery_InfluxQL(t *testing.T) {
	c, got := server(t, V1, 200, `{"results":[{"series":[{"name":"temp","tags":{"machine":"m1"},"columns":["time","mean","n"],"values":[["2026-01-31T12:00:00Z",5.5,9007199254740993],["2026-01-31T13:00:00Z",null,2]]}]},{}]}`)
	rows, err := c.Query(context.Background(), http.DefaultClient, Query{Language: InfluxQL, Text: "SELECT 1", Parameters: map[string]any{"since": noon, "m": "x'y"}})
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"_measurement": "temp", "machine": "m1", "time": "2026-01-31T12:00:00Z", "mean": 5.5, "n": int64(9007199254740993)},
		map[string]any{"_measurement": "temp", "machine": "m1", "time": "2026-01-31T13:00:00Z", "mean": nil, "n": 2.0},
	}, rows)
	form, err := url.ParseQuery(got.body)
	require.NoError(t, err)
	assert.Equal(t, "plant", form.Get("db"))
	assert.JSONEq(t, `{"since":"2026-01-31T12:00:00.000000005Z","m":"x'y"}`, form.Get("params"))

	_, err = c.Query(context.Background(), http.DefaultClient, Query{Language: InfluxQL, Text: "SELECT 1", Most: 1})
	assert.ErrorIs(t, err, ErrTooMany)
	for body, want := range map[string]string{
		`{"results":[{"error":"no such thing"}]}`:                                    "no such thing",
		`{"results":[{"series":[{"columns":["a"],"values":[[1]],"partial":true}]}]}`: "too many rows",
		`{"results":`: "cannot be read",
	} {
		c, _ := server(t, V1, 200, body)
		_, err := c.Query(context.Background(), http.DefaultClient, Query{Language: InfluxQL, Text: "SELECT 1"})
		assert.ErrorContains(t, err, want)
	}
}

func TestQuery_SQL(t *testing.T) {
	c, got := server(t, V3, 200, `[{"iox::measurement":"temp","time":"2026-01-31T12:00:00.5","at":"2026-01-31T12:00:00","v":1},{"time":5}]`)
	rows, err := c.Query(context.Background(), http.DefaultClient, Query{Language: SQL, Text: "SELECT 1", Parameters: map[string]any{"n": int64(1)}})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"_measurement": "temp", "time": "2026-01-31T12:00:00.5Z", "at": "2026-01-31T12:00:00", "v": 1.0}, map[string]any{"time": 5.0}}, rows)
	assert.Equal(t, "/influx/api/v3/query_sql", got.path)
	assert.JSONEq(t, `{"db":"plant","q":"SELECT 1","format":"json","params":{"n":1}}`, got.body)
}

func TestQuery_Flux(t *testing.T) {
	c, got := server(t, V2, 200, "#datatype,string,long,dateTime:RFC3339,double,string,boolean,base64Binary,long\r\n#default,_result,,,,none,,,\r\n,result,table,_time,_value,s,on,raw,n\r\n"+
		",,0,2026-01-31T12:00:00Z,1.5,\"a,\"\"b\"\"\",true,AQI=,9007199254740993\r\n,,0,2026-01-31T12:00:01Z,NaN,,false,,\r\n\r\n"+
		"#datatype,string,long,string\r\n#default,,,\r\n,result,table,x\r\n,other,1,y\r\n\r\n")
	q := Query{Language: Flux, Text: "from()", Parameters: map[string]any{"m": `a"b`, "f": -1.5, "i": int64(5), "on": true, "t": noon, "l": []any{"a", 1.0}, "o": map[string]any{"x": "y"}}}
	rows, err := c.Query(context.Background(), http.DefaultClient, q)
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"_time": "2026-01-31T12:00:00Z", "_value": 1.5, "s": `a,"b"`, "on": true, "raw": []byte{1, 2}, "n": int64(9007199254740993)},
		map[string]any{"_time": "2026-01-31T12:00:01Z", "_value": nil, "s": "none", "on": false, "raw": nil, "n": nil},
		map[string]any{"result": "other", "x": "y"},
	}, rows)
	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte(got.body), &sent))
	assert.Equal(t, "from()", sent["query"], "parameters stay out of the text")

	c, _ = server(t, V2, 200, "#datatype,string,long,long\n#default,_result,,\n,result,table,a\n,,0,1\n\n#datatype,string,string\n#default,,\n,error,reference\n,it broke,897\n")
	_, err = c.Query(context.Background(), http.DefaultClient, Query{Language: Flux, Text: "from()"})
	assert.ErrorContains(t, err, "it broke", "an error after the first rows")
	_, err = c.Query(context.Background(), http.DefaultClient, Query{Language: Flux, Text: "from()", Parameters: map[string]any{"x": nil}})
	assert.ErrorContains(t, err, "x: Flux has no way")
}

func TestSpeaks(t *testing.T) {
	assert.True(t, V1.Speaks(InfluxQL) && V2.Speaks(InfluxQL) && V3.Speaks(InfluxQL) && V2.Speaks(Flux) && V3.Speaks(SQL))
	assert.False(t, V1.Speaks(Flux) || V3.Speaks(Flux) || V1.Speaks(SQL) || V2.Speaks(SQL) || V2.Speaks("x"))
}
