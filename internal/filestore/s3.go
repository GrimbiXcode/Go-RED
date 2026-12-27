package filestore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxAnswer = 32 << 20 // of a list
	maxError  = 64 << 10
	// MaxLink is how long a link can be valid.
	MaxLink = 7 * 24 * time.Hour

	stampForm = "20060102T150405Z"
	noHash    = "UNSIGNED-PAYLOAD"
)

// S3Error is an answer that says no.
type S3Error struct {
	Status  int
	Code    string
	Message string
}

func (e *S3Error) Error() string {
	text := strings.TrimSuffix(e.Message, ".")
	if text == "" {
		text = "the server refused the request"
	}
	if e.Code != "" {
		text += ", " + e.Code
	}
	return fmt.Sprintf("%s (status %d)", text, e.Status)
}

// Is makes the errors of a Store of the answers.
func (e *S3Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Code == "NoSuchKey" || e.Code == "" && e.Status == http.StatusNotFound
	case ErrLogin:
		return slices.Contains([]string{"InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken", "InvalidToken"}, e.Code)
	case ErrDenied:
		return e.Code == "AccessDenied" || e.Code == "" && e.Status == http.StatusForbidden
	}
	return false
}

// S3 is a bucket of Amazon S3 or of a server that speaks its protocol.
type S3 struct {
	URL       *url.URL // of the server, without the bucket
	Region    string
	Bucket    string
	Folder    string // where all paths begin
	AccessKey string
	SecretKey string
	// BucketInHost puts the bucket in front of the name of the server instead
	// of in the path.
	BucketInHost bool
	// Client gives what to send requests with.
	Client func() (*http.Client, error)
	// Failed is told why a request got no answer.
	Failed func(error)
}

func (s *S3) key(name string) string {
	return strings.TrimPrefix(path.Join("/", s.Folder, path.Clean("/"+name)), "/")
}

// name is the way back from key.
func (s *S3) name(key string) string {
	return strings.TrimPrefix(strings.TrimPrefix(key, s.key("")), "/")
}

// escape encodes as the signature wants it.
func escape(text string, slashes bool) string {
	var b strings.Builder
	for _, c := range []byte(text) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-_.~", c) >= 0, c == '/' && slashes:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func queryOf(query map[string]string) string {
	parts := make([]string, 0, len(query))
	for k, v := range query {
		parts = append(parts, escape(k, false)+"="+escape(v, false))
	}
	slices.Sort(parts)
	return strings.Join(parts, "&")
}

func (s *S3) address(key string, query map[string]string) *url.URL {
	u := *s.URL
	whole := strings.TrimSuffix(u.Path, "/")
	if s.BucketInHost {
		u.Host = s.Bucket + "." + u.Host
	} else {
		whole += "/" + s.Bucket
	}
	whole += "/" + key
	u.Path, u.RawPath, u.RawQuery = whole, escape(whole, true), queryOf(query)
	return &u
}

func keyed(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *S3) scope(at time.Time) string {
	return at.Format("20060102") + "/" + s.Region + "/s3/aws4_request"
}

// signature signs a request (AWS signature, version 4). names are the signed
// headers in order, values theirs.
func (s *S3) signature(method string, u *url.URL, names, values []string, payload string, at time.Time) string {
	request := method + "\n" + u.EscapedPath() + "\n" + u.RawQuery + "\n"
	for i, name := range names {
		request += name + ":" + strings.TrimSpace(values[i]) + "\n"
	}
	request += "\n" + strings.Join(names, ";") + "\n" + payload
	text := "AWS4-HMAC-SHA256\n" + at.Format(stampForm) + "\n" + s.scope(at) + "\n" + hashOf([]byte(request))
	key := []byte("AWS4" + s.SecretKey)
	for _, part := range strings.Split(s.scope(at), "/") {
		key = keyed(key, part)
	}
	return hex.EncodeToString(keyed(key, text))
}

// Link returns an address where everybody can fetch a file until it ends.
func (s *S3) Link(name string, valid time.Duration, now time.Time) (string, error) {
	if err := checkFile(name); err != nil {
		return "", err
	}
	if valid < time.Second || valid > MaxLink {
		return "", errors.New("a link can be valid between a second and seven days")
	}
	now = now.UTC()
	u := s.address(s.key(name), map[string]string{
		"X-Amz-Algorithm": "AWS4-HMAC-SHA256", "X-Amz-Credential": s.AccessKey + "/" + s.scope(now), "X-Amz-Date": now.Format(stampForm),
		"X-Amz-Expires": strconv.Itoa(int(valid / time.Second)), "X-Amz-SignedHeaders": "host",
	})
	u.RawQuery += "&X-Amz-Signature=" + s.signature(http.MethodGet, u, []string{"host"}, []string{u.Host}, noHash, now)
	return u.String(), nil
}

// send sends a request; the caller closes the body of the answer, which has
// a status of 2xx.
func (s *S3) send(ctx context.Context, method, key string, query, header map[string]string, body []byte) (*http.Response, error) {
	client, err := s.Client()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	u := s.address(key, query)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.URL = u // as it was signed
	hash := hashOf(body)
	signed := map[string]string{"host": u.Host, "x-amz-content-sha256": hash, "x-amz-date": now.Format(stampForm)}
	for name, value := range header {
		signed[strings.ToLower(name)] = value
	}
	var names, values []string
	for name := range signed {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		values = append(values, signed[name])
		if name != "host" {
			req.Header.Set(name, signed[name])
		}
	}
	req.Header.Set("User-Agent", "go-red")
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.AccessKey, s.scope(now), strings.Join(names, ";"), s.signature(method, u, names, values, hash, now)))
	direct := *client
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := direct.Do(req)
	if err != nil {
		if s.Failed != nil {
			s.Failed(err)
		}
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
	refusal := refusalOf(data)
	refusal.Status = resp.StatusCode
	if region := resp.Header.Get("X-Amz-Bucket-Region"); region != "" && region != s.Region {
		refusal.Message = "the bucket is in the region " + region
	}
	return nil, refusal
}

func refusalOf(data []byte) *S3Error {
	var body struct {
		XMLName       xml.Name `xml:"Error"`
		Code, Message string
	}
	_ = xml.Unmarshal(data, &body)
	return &S3Error{Code: body.Code, Message: body.Message}
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxError))
	_ = resp.Body.Close()
}

// List implements Store.
func (s *S3) List(ctx context.Context, folder string, deep bool) ([]File, error) {
	if err := checkName(folder); err != nil {
		return nil, err
	}
	prefix := s.key(folder)
	if prefix != "" {
		prefix += "/"
	}
	var files []File
	query := map[string]string{"list-type": "2", "prefix": prefix, "encoding-type": "url"}
	if !deep {
		query["delimiter"] = "/"
	}
	for {
		resp, err := s.send(ctx, http.MethodGet, "", query, nil, nil)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var page struct {
			XMLName               xml.Name `xml:"ListBucketResult"`
			IsTruncated           bool
			EncodingType          string
			NextContinuationToken string
			Contents              []struct {
				Key          string
				Size         int64
				LastModified time.Time
			}
			CommonPrefixes []struct{ Prefix string }
		}
		if err := xml.Unmarshal(data, &page); err != nil {
			return nil, fmt.Errorf("the answer is not a list of a bucket: %w", err)
		}
		plain := func(key string) string {
			if page.EncodingType == "url" {
				if decoded, err := url.QueryUnescape(key); err == nil {
					return decoded
				}
			}
			return key
		}
		for _, c := range page.Contents {
			key := plain(c.Key)
			// Some programs make an empty object for a folder; and a name with
			// "//" or ".." could not be used again.
			if strings.HasSuffix(key, "/") || s.key(s.name(key)) != key {
				continue
			}
			files = append(files, File{Path: s.name(key), Size: c.Size, Modified: c.LastModified})
		}
		for _, c := range page.CommonPrefixes {
			key := strings.TrimSuffix(plain(c.Prefix), "/")
			if key != "" && s.key(s.name(key)) == key {
				files = append(files, File{Path: s.name(key), Folder: true})
			}
		}
		if len(files) > maxEntries {
			return nil, fmt.Errorf("the folder has more than %d files", maxEntries)
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			return sorted(files), nil
		}
		query["continuation-token"] = page.NextContinuationToken
	}
}

// Read implements Store.
func (s *S3) Read(ctx context.Context, name string, most int64) ([]byte, error) {
	if err := checkFile(name); err != nil {
		return nil, err
	}
	resp, err := s.send(ctx, http.MethodGet, s.key(name), nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > most {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err == nil && int64(len(data)) > most {
		return nil, ErrTooLarge
	}
	return data, err
}

// Stat implements Store. A folder is not found.
func (s *S3) Stat(ctx context.Context, name string) (File, error) {
	f := File{Path: name}
	if err := checkFile(name); err != nil {
		return f, err
	}
	resp, err := s.send(ctx, http.MethodHead, s.key(name), nil, nil, nil)
	if err != nil {
		return f, err
	}
	drain(resp)
	f.Size = resp.ContentLength
	f.Modified, _ = http.ParseTime(resp.Header.Get("Last-Modified"))
	return f, nil
}

func (s *S3) missing(ctx context.Context, name string) error {
	_, err := s.Stat(ctx, name)
	if err == nil {
		return ErrExists
	}
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Write implements Store.
func (s *S3) Write(ctx context.Context, name string, data []byte, o WriteOptions) error {
	if err := checkFile(name); err != nil {
		return err
	}
	header := map[string]string{"content-type": o.ContentType}
	if o.ContentType == "" {
		header["content-type"] = "application/octet-stream"
	}
	if o.Keep {
		// The header decides between two writers at the same time; servers that
		// do not know it ignore it.
		if err := s.missing(ctx, name); err != nil {
			return err
		}
		header["if-none-match"] = "*"
	}
	resp, err := s.send(ctx, http.MethodPut, s.key(name), nil, header, data)
	if err != nil {
		var refusal *S3Error
		if o.Keep && errors.As(err, &refusal) && refusal.Status == http.StatusPreconditionFailed {
			return ErrExists
		}
		return err
	}
	drain(resp)
	return nil
}

// Remove implements Store.
func (s *S3) Remove(ctx context.Context, name string) error {
	if err := checkFile(name); err != nil {
		return err
	}
	// S3 does not say whether there was something.
	switch err := s.missing(ctx, name); {
	case err == nil:
		return ErrNotFound
	case !errors.Is(err, ErrExists) && !errors.Is(err, ErrDenied): // who may delete may not always look
		return err
	}
	return s.remove(ctx, name)
}

func (s *S3) remove(ctx context.Context, name string) error {
	resp, err := s.send(ctx, http.MethodDelete, s.key(name), nil, nil, nil)
	if err == nil {
		drain(resp)
	}
	return err
}

// Move implements Store: S3 can only copy and remove.
func (s *S3) Move(ctx context.Context, from, to string, keep bool) error {
	for _, name := range []string{from, to} {
		if err := checkFile(name); err != nil {
			return err
		}
	}
	if s.key(from) == s.key(to) {
		if err := s.missing(ctx, from); !errors.Is(err, ErrExists) {
			if err == nil {
				return ErrNotFound
			}
			return err
		}
		return nil
	}
	if keep {
		if err := s.missing(ctx, to); err != nil {
			return err
		}
	}
	resp, err := s.send(ctx, http.MethodPut, s.key(to), nil, map[string]string{"x-amz-copy-source": escape("/"+s.Bucket+"/"+s.key(from), true)}, nil)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxError))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	// An error can come after the status.
	if refusal := refusalOf(data); refusal.Code != "" {
		refusal.Status = resp.StatusCode
		return refusal
	}
	return s.remove(ctx, from)
}
