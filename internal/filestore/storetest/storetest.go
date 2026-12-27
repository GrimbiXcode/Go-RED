// Package storetest has an SFTP server and an S3 server for tests.
package storetest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// The login of both servers.
const (
	User     = "plant"
	Password = "secret"
)

// SFTP is a server for the files of this computer. Dir is a folder for the
// test.
type SFTP struct {
	Address, Dir           string
	Fingerprint, PublicKey string
	Logins                 atomic.Int64

	mu     sync.Mutex
	conns  []net.Conn
	keys   []string
	frozen chan struct{}
}

// NewSFTP starts a server.
func NewSFTP(t *testing.T) *SFTP {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &SFTP{Address: l.Addr().String(), Dir: t.TempDir(), Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()), PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))}
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if c.User() != User || string(password) != Password {
				return nil, errors.New("no")
			}
			return nil, nil
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !slices.Contains(s.keys, ssh.FingerprintSHA256(key)) {
				return nil, errors.New("no")
			}
			return nil, nil
		},
	}
	config.AddHostKey(signer)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			go s.serve(conn, config)
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		s.Freeze(false)
		s.Drop()
	})
	return s
}

// Allow lets a key in.
func (s *SFTP) Allow(key ssh.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, ssh.FingerprintSHA256(key))
}

// Drop ends all connections.
func (s *SFTP) Drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.conns = nil
}

// Freeze stops answering, or goes on.
func (s *SFTP) Freeze(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on && s.frozen == nil {
		s.frozen = make(chan struct{})
	} else if !on && s.frozen != nil {
		close(s.frozen)
		s.frozen = nil
	}
}

type channel struct {
	ssh.Channel
	server *SFTP
}

func (c channel) Read(p []byte) (int, error) {
	n, err := c.Channel.Read(p)
	c.server.mu.Lock()
	frozen := c.server.frozen
	c.server.mu.Unlock()
	if frozen != nil {
		<-frozen
	}
	return n, err
}

func (s *SFTP) serve(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	s.Logins.Add(1)
	go ssh.DiscardRequests(requests)
	for offered := range channels {
		ch, requests, err := offered.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range requests {
				_ = r.Reply(r.Type == "subsystem", nil)
			}
		}()
		go func() {
			server, err := sftp.NewServer(channel{ch, s})
			if err == nil {
				_ = server.Serve()
			}
			_ = ch.Close()
		}()
	}
}

// S3 is a server with one bucket. It does not check signatures.
type S3 struct {
	*httptest.Server
	PageSize int
	Down     atomic.Bool

	mu      sync.Mutex
	objects map[string]object
}

type object struct {
	data        []byte
	contentType string
	at          time.Time
}

// NewS3 starts a server.
func NewS3(t *testing.T, bucket string) *S3 {
	t.Helper()
	s := &S3{PageSize: 1000, objects: map[string]object{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.answer(w, r, bucket) }))
	t.Cleanup(s.Close)
	return s
}

// Put stores an object.
func (s *S3) Put(key, data string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = object{[]byte(data), "", time.Now()}
}

// Keys returns the keys of all objects.
func (s *S3) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []string{}
	for k := range s.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = xml.NewEncoder(w).Encode(struct {
		XMLName       xml.Name `xml:"Error"`
		Code, Message string
	}{Code: code, Message: "Refused."})
}

func (s *S3) answer(w http.ResponseWriter, r *http.Request, bucket string) {
	if s.Down.Load() {
		refuse(w, http.StatusServiceUnavailable, "SlowDown")
		return
	}
	body, _ := io.ReadAll(r.Body)
	key, ok := strings.CutPrefix(r.URL.Path, "/"+bucket+"/")
	if !ok {
		refuse(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	if !strings.Contains(r.Header.Get("Authorization"), "Credential="+User+"/") {
		refuse(w, http.StatusForbidden, "InvalidAccessKeyId")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, there := s.objects[key]
	switch {
	case r.Method == http.MethodGet && key == "":
		s.list(w, r.URL.Query())
	case r.Method == http.MethodPut:
		if there && r.Header.Get("If-None-Match") == "*" {
			refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		new := object{body, r.Header.Get("Content-Type"), time.Now()}
		if from := r.Header.Get("X-Amz-Copy-Source"); from != "" {
			from, _ = url.PathUnescape(from)
			if new, there = s.objects[strings.TrimPrefix(from, "/"+bucket+"/")]; !there {
				refuse(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			_, _ = io.WriteString(w, "<CopyObjectResult></CopyObjectResult>")
		}
		s.objects[key] = new
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case !there:
		refuse(w, http.StatusNotFound, "NoSuchKey")
	default:
		w.Header().Set("Content-Type", found.contentType)
		w.Header().Set("Last-Modified", found.at.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Length", strconv.Itoa(len(found.data)))
		_, _ = w.Write(found.data)
	}
}

func (s *S3) list(w http.ResponseWriter, query url.Values) {
	type content struct {
		Key, LastModified string
		Size              int
	}
	type prefix struct{ Prefix string }
	result := struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		IsTruncated           bool
		EncodingType          string
		NextContinuationToken string
		Contents              []content
		CommonPrefixes        []prefix
	}{EncodingType: "url"}
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, query.Get("prefix")) && k > query.Get("continuation-token") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if len(keys) > s.PageSize {
		keys = keys[:s.PageSize]
		result.IsTruncated, result.NextContinuationToken = true, keys[len(keys)-1]
	}
	for _, k := range keys {
		if rest := strings.TrimPrefix(k, query.Get("prefix")); query.Get("delimiter") != "" && strings.Contains(rest, "/") {
			p := prefix{url.QueryEscape(query.Get("prefix") + rest[:strings.Index(rest, "/")+1])}
			if !slices.Contains(result.CommonPrefixes, p) {
				result.CommonPrefixes = append(result.CommonPrefixes, p)
			}
			continue
		}
		o := s.objects[k]
		result.Contents = append(result.Contents, content{url.QueryEscape(k), o.at.UTC().Format(time.RFC3339), len(o.data)})
	}
	_ = xml.NewEncoder(w).Encode(result)
}
