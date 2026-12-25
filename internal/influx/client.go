// Package influx writes to and reads from InfluxDB 1, 2 and 3 over their HTTP
// interfaces. It knows nothing about flows; the "influxdb" nodes use it.
package influx

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Version is a generation of InfluxDB.
type Version string

// The versions. InfluxDB Cloud is written to like version 2.
const (
	V1 Version = "1"
	V2 Version = "2"
	V3 Version = "3"
)

const (
	maxResult = 64 << 20
	maxError  = 64 << 10
	// zipFrom is from how many bytes on compressing is worth it.
	zipFrom = 1 << 10
)

// Client is how to reach a database.
type Client struct {
	Version        Version
	URL            *url.URL
	Org            string // version 2
	Database       string // or bucket
	Retention      string // version 1: a retention policy, "" for the default
	User, Password string // version 1
	Token          string // versions 2 and 3
}

// Error is an answer that says no.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("InfluxDB answered with status %d", e.Status)
	}
	return fmt.Sprintf("InfluxDB: %s (status %d)", e.Message, e.Status)
}

// Refused reports whether InfluxDB does not take the points themselves, now
// and later: a wrong type for a field, or too much at once. A missing
// database or a wrong token is something else, somebody can repair it.
func Refused(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity || e.Status == http.StatusRequestEntityTooLarge)
}

// Denied reports whether InfluxDB does not accept the login.
func Denied(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden)
}

// Write stores lines of the line protocol. If it fails with Refused, versions
// 1 and 2 may have stored the good ones; storing them again does no harm.
func (c *Client) Write(ctx context.Context, via *http.Client, lines string) error {
	var path string
	query := url.Values{"precision": {"ns"}}
	switch c.Version {
	case V1:
		path = "write"
		query.Set("db", c.Database)
		if c.Retention != "" {
			query.Set("rp", c.Retention)
		}
	case V2:
		path = "api/v2/write"
		query.Set("org", c.Org)
		query.Set("bucket", c.Database)
	default:
		path = "api/v3/write_lp"
		query = url.Values{"precision": {"nanosecond"}, "db": {c.Database}, "accept_partial": {"false"}}
	}
	header := http.Header{"Content-Type": {"text/plain; charset=utf-8"}}
	body := []byte(lines)
	if len(body) >= zipFrom {
		var zipped bytes.Buffer
		w := gzip.NewWriter(&zipped)
		_, _ = w.Write(body)
		_ = w.Close()
		body = zipped.Bytes()
		header.Set("Content-Encoding", "gzip")
	}
	_, err := c.post(ctx, via, path, query, header, body)
	return err
}

// post sends body and returns the answer.
func (c *Client) post(ctx context.Context, via *http.Client, path string, query url.Values, header http.Header, body []byte) ([]byte, error) {
	address := c.URL.JoinPath(path)
	address.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = header
	req.Header.Set("User-Agent", "go-red")
	switch {
	case c.Version == V1 && c.User != "":
		req.SetBasicAuth(c.User, c.Password)
	case c.Version == V2 && c.Token != "":
		req.Header.Set("Authorization", "Token "+c.Token)
	case c.Version == V3 && c.Token != "":
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	// Following a redirect could turn the request into one that stores
	// nothing and still succeeds, or take the token elsewhere.
	direct := *via
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := direct.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
		message := errorText(data)
		if to := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && to != "" {
			message = "the address redirects to " + to
		}
		return nil, &Error{Status: resp.StatusCode, Message: message}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResult+1))
	if err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	if len(data) > maxResult {
		return nil, fmt.Errorf("the result is larger than %d MB", maxResult>>20)
	}
	return data, nil
}

// errorText finds the message in an answer; the versions put it in
// different places.
func errorText(data []byte) string {
	type detail struct {
		Message string `json:"error_message"`
	}
	var body struct {
		Error, Message string
		Data           json.RawMessage
	}
	if json.Unmarshal(data, &body) != nil {
		text := strings.TrimSpace(string(data))
		if strings.HasPrefix(text, "<") { // a page of a proxy
			return ""
		}
		return shorten(text)
	}
	text := body.Error
	if body.Message != "" {
		text = body.Message
	}
	var one detail
	var many []detail
	if json.Unmarshal(body.Data, &one) == nil {
		many = []detail{one}
	} else {
		_ = json.Unmarshal(body.Data, &many)
	}
	if len(many) > 0 && many[0].Message != "" {
		text += ": " + many[0].Message
	}
	return shorten(text)
}

func shorten(text string) string {
	if r := []rune(text); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return text
}
