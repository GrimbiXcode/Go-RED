package filestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/GrimbiXcode/Go-RED/internal/filestore/storetest"
)

const most = 1 << 20

func paths(files []File) []string {
	all := []string{}
	for _, f := range files {
		name := f.Path
		if f.Folder {
			name += "/"
		}
		all = append(all, name)
	}
	return all
}

// testStore is what every store has to do.
func testStore(t *testing.T, s Store) {
	ctx := t.Context()
	odd := "orders/ä b+c%20&=#?.csv"
	require.NoError(t, s.Write(ctx, "orders/1.csv", []byte("one"), WriteOptions{}))
	require.NoError(t, s.Write(ctx, odd, []byte("odd"), WriteOptions{Keep: true}))
	require.NoError(t, s.Write(ctx, "orders/new/er/2.csv", nil, WriteOptions{Direct: true}))

	files, err := s.List(ctx, "orders", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"orders/1.csv", "orders/new/", odd}, paths(files))
	assert.EqualValues(t, 3, files[0].Size)
	assert.WithinDuration(t, time.Now(), files[0].Modified, time.Minute)
	assert.Equal(t, "1.csv", files[0].Name())
	files, err = s.List(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, []string{"orders/1.csv", "orders/new/er/2.csv", odd}, paths(files))
	info, err := s.Stat(ctx, odd)
	require.NoError(t, err)
	assert.Equal(t, File{Path: odd, Size: 3, Modified: info.Modified}, info)
	assert.Equal(t, files[2].Modified.Unix(), info.Modified.Unix())
	_, err = s.Stat(ctx, "orders/none")
	assert.ErrorIs(t, err, ErrNotFound)

	data, err := s.Read(ctx, odd, most)
	require.NoError(t, err)
	assert.Equal(t, "odd", string(data))
	data, err = s.Read(ctx, "orders/new/er/2.csv", most)
	require.NoError(t, err)
	assert.Empty(t, data)
	_, err = s.Read(ctx, "orders/1.csv", 2)
	assert.ErrorIs(t, err, ErrTooLarge)
	_, err = s.Read(ctx, "orders/none", most)
	assert.ErrorIs(t, err, ErrNotFound)

	large := bytes.Repeat([]byte("0123456789abcdef"), 50000)
	require.NoError(t, s.Write(ctx, "orders/1.csv", large, WriteOptions{}))
	data, err = s.Read(ctx, "orders/1.csv", most)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(large, data))
	assert.ErrorIs(t, s.Write(ctx, "orders/1.csv", nil, WriteOptions{Keep: true}), ErrExists)
	assert.ErrorIs(t, s.Write(ctx, "orders/1.csv", nil, WriteOptions{Keep: true, Direct: true}), ErrExists)

	require.NoError(t, s.Move(ctx, odd, "done/x.csv", true))
	assert.ErrorIs(t, s.Move(ctx, "orders/1.csv", "done/x.csv", true), ErrExists)
	require.NoError(t, s.Move(ctx, "orders/1.csv", "done/x.csv", false))
	require.NoError(t, s.Move(ctx, "done/x.csv", "done/x.csv", true))
	assert.ErrorIs(t, s.Move(ctx, "orders/1.csv", "done/y.csv", false), ErrNotFound)
	files, err = s.List(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, []string{"done/x.csv", "orders/new/er/2.csv"}, paths(files))

	require.NoError(t, s.Remove(ctx, "done/x.csv"))
	assert.ErrorIs(t, s.Remove(ctx, "done/x.csv"), ErrNotFound)
	for _, name := range []string{"", "/", "../x", "a/../../x", "a/", "a\nb"} {
		assert.ErrorIs(t, s.Write(ctx, name, nil, WriteOptions{}), ErrName, name)
	}
}

func dialer(address string) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
}

func sftpTo(t *testing.T, server *storetest.SFTP, change func(*SFTPConfig)) *SFTP {
	t.Helper()
	c := SFTPConfig{Address: server.Address, User: storetest.User, Password: storetest.Password, HostKeys: []string{server.Fingerprint}, Dial: dialer(server.Address)}
	if change != nil {
		change(&c)
	}
	s, err := NewSFTP(c)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	return s
}

func TestSFTP(t *testing.T) {
	server := storetest.NewSFTP(t)
	testStore(t, sftpTo(t, server, func(c *SFTPConfig) { c.Folder = server.Dir }))
	left, err := filepath.Glob(filepath.Join(server.Dir, "*", ".*"))
	require.NoError(t, err)
	assert.Empty(t, left, "no parts are left")
	assert.EqualValues(t, 1, server.Logins.Load())
}

// Without a folder paths are as the server has them, and a link counts as
// what it points to.
func TestSFTPPaths(t *testing.T) {
	server := storetest.NewSFTP(t)
	s := sftpTo(t, server, nil)
	require.NoError(t, s.Write(t.Context(), server.Dir+"/a", []byte("a"), WriteOptions{}))
	require.NoError(t, os.Symlink(server.Dir, filepath.Join(server.Dir, "round")))
	require.NoError(t, os.Symlink(server.Dir+"/a", filepath.Join(server.Dir, "b")))
	require.NoError(t, os.Symlink("/nowhere", filepath.Join(server.Dir, "c")))
	files, err := s.List(t.Context(), server.Dir, true)
	require.NoError(t, err)
	assert.Equal(t, []string{server.Dir + "/a", server.Dir + "/b"}, paths(files))
	assert.EqualValues(t, 1, files[1].Size)
	files, err = s.List(t.Context(), server.Dir, false)
	require.NoError(t, err)
	assert.Equal(t, []string{server.Dir + "/a", server.Dir + "/b", server.Dir + "/round/"}, paths(files))
	assert.ErrorIs(t, s.Remove(t.Context(), server.Dir+"/round/"), ErrName)
	_, err = s.Read(t.Context(), server.Dir, most)
	assert.ErrorIs(t, err, ErrName)
}

func TestSFTPLogin(t *testing.T) {
	server := storetest.NewSFTP(t)
	try := func(change func(*SFTPConfig)) error {
		_, err := sftpTo(t, server, change).List(t.Context(), server.Dir, false)
		return err
	}
	assert.NoError(t, try(func(c *SFTPConfig) {
		c.HostKeys = []string{"SHA256:" + strings.Repeat("a", 43), "[host]:22 " + server.PublicKey}
	}))
	assert.ErrorIs(t, try(func(c *SFTPConfig) { c.Password = "wrong" }), ErrLogin)
	var unknown *HostKeyError
	require.ErrorAs(t, try(func(c *SFTPConfig) { c.HostKeys = nil }), &unknown)
	assert.Equal(t, HostKeyError{server.Fingerprint, "ssh-ed25519", true}, *unknown)
	require.ErrorAs(t, try(func(c *SFTPConfig) { c.HostKeys = []string{"SHA256:" + strings.Repeat("a", 43)} }), &unknown)
	assert.False(t, unknown.None)
	assert.Contains(t, unknown.Error(), server.Fingerprint)

	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	server.Allow(signer.PublicKey())
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("phrase"))
	require.NoError(t, err)
	locked := pem.EncodeToMemory(block)
	assert.NoError(t, try(func(c *SFTPConfig) { c.Password, c.Key, c.Phrase = "", locked, "phrase" }))
	for name, c := range map[string]SFTPConfig{
		"needs its passphrase":   {Key: locked},
		"cannot be read":         {Key: locked, Phrase: "wrong"},
		"a password or":          {},
		"not the key of a":       {Password: "x", HostKeys: []string{"MD5:aa"}},
		"this name cannot be":    {Password: "x", Folder: "/a/../b"},
		"\"ssh-rsa AAAA\" is no": {Password: "x", HostKeys: []string{"ssh-rsa AAAA"}},
	} {
		_, err := NewSFTP(c)
		assert.ErrorContains(t, err, name)
	}
}

func TestSFTPConnection(t *testing.T) {
	server := storetest.NewSFTP(t)
	s := sftpTo(t, server, func(c *SFTPConfig) { c.Folder = server.Dir })
	require.NoError(t, s.Write(t.Context(), "a", []byte("a"), WriteOptions{}))

	// The server ends it; the next operation makes a new one.
	server.Drop()
	require.Eventually(t, func() bool { _, err := s.Read(t.Context(), "a", most); return err == nil }, 3*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 2, server.Logins.Load())

	// The server stops answering: the operation ends with its context.
	server.Freeze(true)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := s.Read(ctx, "a", most)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	server.Freeze(false)
	require.Eventually(t, func() bool { _, err := s.Read(t.Context(), "a", most); return err == nil }, 3*time.Second, 10*time.Millisecond)

	// Nobody uses it for a while.
	s.expire(s.current)
	assert.Nil(t, s.current)
	_, err = s.Read(t.Context(), "a", most)
	require.NoError(t, err)

	s.Close()
	_, err = s.Read(t.Context(), "a", most)
	assert.ErrorIs(t, err, net.ErrClosed)
}

// A server that takes the connection and says nothing.
func TestSFTPSilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	s, err := NewSFTP(SFTPConfig{Address: l.Addr().String(), Password: "x", Dial: dialer(l.Addr().String())})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err = s.List(ctx, ".", false)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begin), 2*time.Second)
}

func bucket(address, key, secret string) *S3 {
	u, _ := url.Parse(address)
	return &S3{URL: u, Region: "us-east-1", Bucket: "plant", AccessKey: key, SecretKey: secret, Client: func() (*http.Client, error) { return http.DefaultClient, nil }}
}

func TestS3(t *testing.T) {
	server := storetest.NewS3(t, "plant")
	s := bucket(server.URL, storetest.User, storetest.Password)
	testStore(t, s)
	s.Folder = "/a/b/"
	testStore(t, s)
	assert.Contains(t, server.Keys(), "a/b/orders/new/er/2.csv")
	server.PageSize = 2
	for _, name := range []string{"1", "2", "3", "4", "5"} {
		require.NoError(t, s.Write(t.Context(), "many/"+name, nil, WriteOptions{}))
	}
	files, err := s.List(t.Context(), "many", false)
	require.NoError(t, err)
	assert.Len(t, files, 5)
}

// GORED_TEST_S3 is the address of a real server, with the bucket "plant",
// the access key "gored" and the secret "secret-secret".
func TestRealS3(t *testing.T) {
	address := os.Getenv("GORED_TEST_S3")
	if address == "" {
		t.Skip("GORED_TEST_S3 is not set")
	}
	s := bucket(address, "gored", "secret-secret")
	s.Folder = rand.Text()
	testStore(t, s)
	require.NoError(t, s.Write(t.Context(), "a b.txt", []byte("x"), WriteOptions{ContentType: "text/plain"}))
	link, err := s.Link("a b.txt", time.Minute, time.Now())
	require.NoError(t, err)
	resp, err := http.Get(link)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "text/plain", resp.Header.Get("Content-Type"))
	s.SecretKey = "wrong"
	_, err = s.List(t.Context(), "", false)
	assert.ErrorIs(t, err, ErrLogin)
}

// GORED_TEST_SFTP is host:port of a real server where the user in
// GORED_TEST_SFTP_USER logs in with the key file GORED_TEST_SFTP_KEY.
func TestRealSFTP(t *testing.T) {
	address := os.Getenv("GORED_TEST_SFTP")
	if address == "" {
		t.Skip("GORED_TEST_SFTP is not set")
	}
	key, err := os.ReadFile(os.Getenv("GORED_TEST_SFTP_KEY"))
	require.NoError(t, err)
	c := SFTPConfig{Address: address, User: os.Getenv("GORED_TEST_SFTP_USER"), Key: key, Dial: dialer(address), Folder: "/tmp/gored-" + rand.Text()}
	s, err := NewSFTP(c)
	require.NoError(t, err)
	_, err = s.List(t.Context(), "", false)
	var unknown *HostKeyError
	require.True(t, errors.As(err, &unknown), "%v", err)
	c.HostKeys = []string{unknown.Fingerprint}
	s, err = NewSFTP(c)
	require.NoError(t, err)
	defer s.Close()
	testStore(t, s)
	require.NoError(t, s.Remove(t.Context(), "orders/new/er/2.csv"))
}

// The example of the documentation of Amazon S3.
func TestS3Link(t *testing.T) {
	s := bucket("https://s3.amazonaws.com", "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	s.Bucket, s.BucketInHost = "examplebucket", true
	link, err := s.Link("test.txt", 24*time.Hour, time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(link, "https://examplebucket.s3.amazonaws.com/test.txt?"), link)
	assert.True(t, strings.HasSuffix(link, "&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"), link)
	_, err = s.Link("x", 8*24*time.Hour, time.Now())
	assert.Error(t, err)
}

func TestS3Refusals(t *testing.T) {
	for _, c := range []struct {
		err  S3Error
		is   error
		text string
	}{
		{S3Error{404, "NoSuchKey", "It is not there."}, ErrNotFound, "It is not there, NoSuchKey (status 404)"},
		{S3Error{404, "", ""}, ErrNotFound, "the server refused the request (status 404)"},
		{S3Error{403, "SignatureDoesNotMatch", "No"}, ErrLogin, "No, SignatureDoesNotMatch (status 403)"},
		{S3Error{403, "AccessDenied", "No"}, ErrDenied, "No, AccessDenied (status 403)"},
	} {
		assert.ErrorIs(t, &c.err, c.is)
		assert.Equal(t, c.text, c.err.Error())
	}
	assert.NotErrorIs(t, &S3Error{404, "NoSuchBucket", ""}, ErrNotFound)
}
