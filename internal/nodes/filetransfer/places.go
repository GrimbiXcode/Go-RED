// Package filetransfer provides the nodes for files on other computers: "sftp"
// and "s3" read, write, list, move and remove files, "sftp in" and "s3 in"
// hand over each new file once. The config nodes "sftp-server" and
// "s3-bucket" say where the files are. What the nodes do is the same for
// both; internal/filestore knows the difference.
package filetransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/filestore"
	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The kinds of places, which are also the names of the nodes.
const (
	kindSFTP = "sftp"
	kindS3   = "s3"
)

// configTypes are the types of the config nodes of each kind.
var configTypes = map[string]string{kindSFTP: "sftp-server", kindS3: "s3-bucket"}

// place is what a config node gives the others.
type place interface {
	files() (filestore.Store, error)
	target() string // host:port
	kind() string
}

// find returns the config node id of a node's runtime.
func find(ctx context.Context, kind, id string) (place, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, errors.New("no runtime available")
	}
	node, _ := rt.GetNode(id)
	p, ok := node.(place)
	if !ok || p.kind() != kind {
		return nil, nil, fmt.Errorf("the %s %q does not exist, is disabled or could not be set up", configTypes[kind], id)
	}
	return p, rt, nil
}

// SFTPServer is the "sftp-server" config node.
type SFTPServer struct {
	config filestore.SFTPConfig
	store  *filestore.SFTP
}

// SetConfig implements registry.Node.
func (n *SFTPServer) SetConfig(config map[string]any) error {
	c := base.Config(config)
	host, port := strings.TrimSpace(c.String("host", "")), c.Int("port", 22)
	switch {
	case host == "" || strings.ContainsAny(host, "/ "):
		return errors.New("sftp-server: the name or address of the server is required, without sftp://")
	case port < 1 || port > 65535:
		return fmt.Errorf("sftp-server: port %d is not valid", port)
	}
	n.config = filestore.SFTPConfig{
		Address: base.Address(host, port), User: c.String("user", ""), Password: c.String("password", ""),
		Key: []byte(c.String("privateKey", "")), Phrase: c.String("passphrase", ""),
		HostKeys: base.TrimmedList(c.StringSlice("hostKeys")), Outdated: c.Bool("outdated", false), Folder: strings.TrimSpace(c.String("folder", "")),
	}
	n.config.Dial = func(ctx context.Context) (net.Conn, error) {
		return hostguard.Dial(ctx, net.Dialer{}, "tcp", n.config.Address)
	}
	if n.config.User == "" {
		return errors.New("sftp-server: a user is required")
	}
	return nil
}

// Open implements registry.Opener. The first operation connects.
func (n *SFTPServer) Open(*registry.NodeRuntime) (err error) {
	if n.store, err = filestore.NewSFTP(n.config); err != nil {
		return fmt.Errorf("sftp-server: %w", err)
	}
	return nil
}

// Close implements registry.Closeable.
func (n *SFTPServer) Close() error {
	if n.store != nil {
		n.store.Close()
	}
	return nil
}

func (n *SFTPServer) kind() string   { return kindSFTP }
func (n *SFTPServer) target() string { return n.config.Address }
func (n *SFTPServer) files() (filestore.Store, error) {
	if n.store == nil {
		return nil, errors.New("the connection could not be set up")
	}
	return n.store, nil
}

var bucketName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,254}$`)

// S3Bucket is the "s3-bucket" config node.
type S3Bucket struct {
	store      filestore.S3
	connection httpclient.Connection
	rt         *registry.NodeRuntime

	mu        sync.Mutex
	transport *http.Transport // nil until it is needed
}

// SetConfig implements registry.Node.
func (n *S3Bucket) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.connection = httpclient.Connection{TLS: c.String("tls", ""), Proxy: c.String("proxy", "")}
	n.store = filestore.S3{
		Region: strings.TrimSpace(c.String("region", "")), Bucket: strings.TrimSpace(c.String("bucket", "")), Folder: strings.TrimSpace(c.String("folder", "")),
		AccessKey: strings.TrimSpace(c.String("accessKey", "")), SecretKey: strings.TrimSpace(c.String("secretKey", "")), BucketInHost: c.Bool("bucketInHost", false),
		Client: n.client, Failed: n.failed,
	}
	if n.store.Region == "" {
		n.store.Region = "us-east-1"
	}
	address := strings.TrimSpace(c.String("url", ""))
	if address == "" {
		address = "https://s3." + n.store.Region + ".amazonaws.com"
	}
	var err error
	n.store.URL, err = url.Parse(address)
	switch {
	case err != nil || n.store.URL.Scheme != "http" && n.store.URL.Scheme != "https" || n.store.URL.Hostname() == "":
		return errors.New("s3-bucket: the address needs http:// or https://")
	case n.store.URL.User != nil || n.store.URL.RawQuery != "" || n.store.URL.Fragment != "":
		return errors.New("s3-bucket: the address must be without a login and without parameters")
	case !bucketName.MatchString(n.store.Bucket):
		return errors.New("s3-bucket: the name of a bucket is required")
	case n.store.AccessKey == "" || n.store.SecretKey == "":
		return errors.New("s3-bucket: an access key and its secret are required")
	case strings.Contains("/"+n.store.Folder+"/", "/../"):
		return errors.New("s3-bucket: the folder cannot have ..")
	}
	return nil
}

// Open implements registry.Opener.
func (n *S3Bucket) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	return nil
}

// Close implements registry.Closeable.
func (n *S3Bucket) Close() error {
	n.forget()
	return nil
}

func (n *S3Bucket) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.transport != nil {
		n.transport.CloseIdleConnections()
		n.transport = nil
	}
}

// failed reads the certificates again after an error about them: somebody
// may have renewed them.
func (n *S3Bucket) failed(err error) {
	if tlsconfig.Failed(err) {
		n.forget()
	}
}

func (n *S3Bucket) client() (*http.Client, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.transport == nil {
		transport, err := n.connection.Transport(n.rt)
		if err != nil {
			return nil, err
		}
		n.transport = transport
	}
	return &http.Client{Transport: n.transport}, nil
}

func (n *S3Bucket) kind() string { return kindS3 }
func (n *S3Bucket) target() string {
	u := *n.store.URL
	if n.store.BucketInHost {
		u.Host = n.store.Bucket + "." + u.Host
	}
	return base.URLAddress(u.String())
}
func (n *S3Bucket) files() (filestore.Store, error) { return &n.store, nil }

// short is what a node's status says about err.
func short(err error) string {
	var key *filestore.HostKeyError
	var network *net.OpError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &key) && key.None:
		return "enter the key of the server"
	case errors.As(err, &key):
		return "wrong key of the server"
	case errors.Is(err, filestore.ErrLogin):
		return "login refused"
	case errors.Is(err, filestore.ErrDenied):
		return "not allowed"
	case errors.Is(err, filestore.ErrNotFound):
		return "not found"
	case errors.Is(err, filestore.ErrExists):
		return "exists already"
	case errors.Is(err, filestore.ErrTooLarge):
		return "too large"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case tlsconfig.Failed(err):
		return "TLS failed"
	case errors.As(err, &network), errors.Is(err, net.ErrClosed), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "not connected"
	}
	return "error"
}
