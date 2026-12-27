package filestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	connectWait = 15 * time.Second
	// redialPause is how long a failed attempt answers for those after it.
	redialPause = time.Second
	// idleTime is how long a connection nobody uses stays open.
	idleTime = time.Minute
	// grace is how long an operation that is cancelled may take to end by
	// itself before the connection is closed.
	grace = time.Second
	// partSuffix ends the name of a file that is not complete.
	partSuffix = ".part"
)

// HostKeyError says that the key of an SFTP server is not one of those that
// are entered.
type HostKeyError struct {
	Fingerprint, Type string
	None              bool // none is entered
}

func (e *HostKeyError) Error() string {
	if e.None {
		return fmt.Sprintf("the key of the server is not known yet: %s (%s). Compare it with what the operator of the server says and enter it in the connection", e.Fingerprint, e.Type)
	}
	return fmt.Sprintf("the server has another key than the one in the connection: %s (%s). Somebody has changed it, or this is not the server", e.Fingerprint, e.Type)
}

// SFTPConfig is how to reach an SFTP server.
type SFTPConfig struct {
	Address  string // host:port
	User     string
	Password string
	Key      []byte // PEM or OpenSSH
	Phrase   string // of the key
	// HostKeys are the keys the server may have: "SHA256:…", or a line as in
	// known_hosts or a .pub file.
	HostKeys []string
	// Outdated allows algorithms that are not safe any more.
	Outdated bool
	Folder   string // where all paths begin
	Dial     func(ctx context.Context) (net.Conn, error)
}

// SFTP is a server with SFTP. The connection is made when it is needed and
// shared by all operations.
type SFTP struct {
	address, folder string
	config          *ssh.ClientConfig
	dial            func(ctx context.Context) (net.Conn, error)

	gate chan struct{} // held while connecting

	mu       sync.Mutex
	current  *session
	failed   error
	failedAt time.Time
	closed   bool
}

type session struct {
	conn  *ssh.Client
	files *sftp.Client
	gone  chan struct{} // closed when the connection is

	users int // guarded by SFTP.mu
	idle  *time.Timer
}

func (s *session) alive() bool {
	select {
	case <-s.gone:
		return false
	default:
		return true
	}
}

func (s *session) close() { _ = s.conn.Close() }

// NewSFTP checks c. It does not connect.
func NewSFTP(c SFTPConfig) (*SFTP, error) {
	config := &ssh.ClientConfig{User: c.User, Timeout: connectWait, ClientVersion: "SSH-2.0-Go-RED"}
	supported := ssh.SupportedAlgorithms()
	if c.Outdated {
		old := ssh.InsecureAlgorithms()
		config.KeyExchanges = append(supported.KeyExchanges, old.KeyExchanges...)
		config.Ciphers = append(supported.Ciphers, old.Ciphers...)
		config.MACs = append(supported.MACs, old.MACs...)
		config.HostKeyAlgorithms = append(supported.HostKeys, old.HostKeys...)
	}
	if len(c.Key) > 0 {
		signer, err := parseKey(c.Key, c.Phrase)
		if err != nil {
			return nil, err
		}
		config.Auth = append(config.Auth, ssh.PublicKeys(signer))
	}
	if c.Password != "" {
		config.Auth = append(config.Auth, ssh.Password(c.Password), ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if !echos[i] { // the password; anything else nobody can answer here
					answers[i] = c.Password
				}
			}
			return answers, nil
		}))
	}
	if len(config.Auth) == 0 {
		return nil, errors.New("a password or a private key is required")
	}
	known := map[string]bool{}
	for _, entry := range c.HostKeys {
		fingerprint, err := hostKey(entry)
		if err != nil {
			return nil, err
		}
		known[fingerprint] = true
	}
	config.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if fingerprint := ssh.FingerprintSHA256(key); !known[fingerprint] {
			return &HostKeyError{Fingerprint: fingerprint, Type: key.Type(), None: len(known) == 0}
		}
		return nil
	}
	if err := checkName(c.Folder); err != nil {
		return nil, err
	}
	return &SFTP{address: c.Address, folder: c.Folder, config: config, dial: c.Dial, gate: make(chan struct{}, 1)}, nil
}

func parseKey(key []byte, phrase string) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(key)
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		if phrase == "" {
			return nil, errors.New("the private key needs its passphrase")
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(phrase))
	}
	if err != nil {
		return nil, errors.New("the private key cannot be read; it must be in the PEM or OpenSSH format, and the passphrase must fit")
	}
	return signer, nil
}

// hostKey returns the fingerprint an entry stands for.
func hostKey(entry string) (string, error) {
	fields := strings.Fields(entry)
	for i, f := range fields {
		if strings.HasPrefix(f, "SHA256:") && len(f) == len("SHA256:")+43 {
			return f, nil
		}
		// A type, then the key: a .pub file, or known_hosts with the name first.
		if strings.HasPrefix(f, "ssh-") || strings.HasPrefix(f, "ecdsa-") {
			if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.Join(fields[i:], " "))); err == nil {
				return ssh.FingerprintSHA256(key), nil
			}
		}
	}
	return "", fmt.Errorf("%q is not the key of a server: SHA256:… or a line of known_hosts is wanted", entry)
}

// Close ends the connection.
func (s *SFTP) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.current != nil {
		s.current.close()
		s.current = nil
	}
}

// acquire returns the connection, a new one if there is none.
func (s *SFTP) acquire(ctx context.Context) (*session, error) {
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	if c := s.current; c != nil && c.alive() {
		c.users++
		c.idle.Stop()
		s.mu.Unlock()
		return c, nil
	}
	closed, failed, at := s.closed, s.failed, s.failedAt
	s.mu.Unlock()
	if closed {
		return nil, net.ErrClosed
	}
	if failed != nil && time.Since(at) < redialPause {
		return nil, failed
	}
	c, err := s.connect(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			s.failed, s.failedAt = err, time.Now()
		}
		return nil, err
	}
	if s.closed {
		c.close()
		return nil, net.ErrClosed
	}
	s.current, s.failed = c, nil
	c.users = 1
	return c, nil
}

func (s *SFTP) release(c *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.users--; c.users == 0 {
		c.idle.Reset(idleTime)
	}
}

// expire closes a connection that nobody has used for a while.
func (s *SFTP) expire(c *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.users > 0 {
		return
	}
	if s.current == c {
		s.current = nil
	}
	c.close()
}

func (s *SFTP) connect(ctx context.Context) (*session, error) {
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	raw, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() }) // the handshake knows no context
	var files *sftp.Client
	conn, channels, requests, err := ssh.NewClientConn(raw, s.address, s.config)
	if err == nil {
		client := ssh.NewClient(conn, channels, requests)
		if files, err = sftp.NewClient(client); err == nil && stop() {
			c := &session{conn: client, files: files, gone: make(chan struct{})}
			c.idle = time.AfterFunc(idleTime, func() { s.expire(c) })
			go func() {
				_ = client.Wait()
				close(c.gone)
			}()
			return c, nil
		}
		if err != nil {
			err = fmt.Errorf("the server offers no SFTP: %w", err)
		}
	}
	_ = raw.Close()
	stop()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("connecting: %w", ctx.Err())
	}
	if key, ok := errors.AsType[*HostKeyError](err); ok {
		return nil, key
	}
	if strings.Contains(err.Error(), "unable to authenticate") { // it has no type of its own
		return nil, ErrLogin
	}
	return nil, err
}

// run does something with the connection. When ctx ends and the server does
// not answer, the connection is closed: nothing else ends the wait.
func (s *SFTP) run(ctx context.Context, do func(*sftp.Client) error) error {
	c, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer s.release(c)
	done := make(chan error, 1)
	go func() { done <- do(c.files) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		select {
		case err = <-done:
		case <-time.After(grace):
			c.close()
			err = <-done
		}
		if err != nil {
			return ctx.Err()
		}
	}
	return readable(err)
}

func readable(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrPermission):
		return ErrDenied
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, sftp.ErrSSHFxConnectionLost):
		return fmt.Errorf("the connection was lost: %w", net.ErrClosed)
	}
	return err
}

func (s *SFTP) at(name string) string {
	if s.folder != "" {
		return path.Join(s.folder, path.Clean("/"+name))
	}
	return path.Clean(name)
}

// List implements Store.
func (s *SFTP) List(ctx context.Context, folder string, deep bool) ([]File, error) {
	if err := checkName(folder); err != nil {
		return nil, err
	}
	var files []File
	err := s.run(ctx, func(c *sftp.Client) error {
		folders := []string{folder}
		for len(folders) > 0 {
			next := folders[0]
			folders = folders[1:]
			entries, err := c.ReadDirContext(ctx, s.at(next))
			if err != nil {
				if next != folder && errors.Is(err, fs.ErrNotExist) {
					continue // gone meanwhile
				}
				return err
			}
			for _, e := range entries {
				f := File{Path: path.Join(next, e.Name()), Size: e.Size(), Modified: e.ModTime(), Folder: e.IsDir()}
				if e.Mode()&fs.ModeSymlink != 0 { // what it points to counts
					to, err := c.Stat(s.at(f.Path))
					if err != nil || to.IsDir() && deep {
						continue // to nowhere, or maybe in circles
					}
					f.Size, f.Modified, f.Folder = to.Size(), to.ModTime(), to.IsDir()
				}
				if f.Folder && deep {
					folders = append(folders, f.Path)
					continue
				}
				if files = append(files, f); len(files) > maxEntries {
					return fmt.Errorf("the folder has more than %d files", maxEntries)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sorted(files), nil
}

// Stat implements Store.
func (s *SFTP) Stat(ctx context.Context, name string) (File, error) {
	f := File{Path: name}
	if err := checkFile(name); err != nil {
		return f, err
	}
	err := s.run(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(s.at(name))
		if err == nil {
			f.Size, f.Modified, f.Folder = info.Size(), info.ModTime(), info.IsDir()
		}
		return err
	})
	return f, err
}

// limited takes no more than left bytes.
type limited struct {
	bytes.Buffer
	most int64
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(l.Len()+len(p)) > l.most {
		return 0, ErrTooLarge
	}
	return l.Buffer.Write(p)
}

// Read implements Store.
func (s *SFTP) Read(ctx context.Context, name string, most int64) ([]byte, error) {
	if err := checkFile(name); err != nil {
		return nil, err
	}
	to := &limited{most: most}
	err := s.run(ctx, func(c *sftp.Client) error {
		f, err := c.Open(s.at(name))
		if err != nil {
			return err
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil {
			if info.IsDir() {
				return fmt.Errorf("%w: it is a folder", ErrName)
			}
			if info.Size() > most {
				return ErrTooLarge
			}
			to.Grow(int(info.Size()))
		}
		_, err = f.WriteTo(to)
		return err
	})
	if err != nil {
		return nil, err
	}
	return to.Bytes(), nil
}

// inFolder does something that needs the folder of target, and makes the
// folder if that is why it fails.
func inFolder(c *sftp.Client, target string, do func() error) error {
	err := do()
	if err == nil {
		return nil
	}
	folder := path.Dir(target)
	if _, missing := c.Stat(folder); !errors.Is(missing, fs.ErrNotExist) {
		return err
	}
	if err := c.MkdirAll(folder); err != nil {
		return fmt.Errorf("making the folder %s: %w", folder, err)
	}
	return do()
}

func missing(c *sftp.Client, target string) error {
	switch _, err := c.Lstat(target); {
	case err == nil:
		return ErrExists
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// Write implements Store.
func (s *SFTP) Write(ctx context.Context, name string, data []byte, o WriteOptions) error {
	if err := checkFile(name); err != nil {
		return err
	}
	target := s.at(name)
	return s.run(ctx, func(c *sftp.Client) error {
		if o.Keep {
			if err := missing(c, target); err != nil {
				return err
			}
		}
		first, flags := target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC
		if !o.Direct {
			first = path.Join(path.Dir(target), "."+path.Base(target)+"."+rand.Text()[:8]+partSuffix)
		}
		if o.Keep || !o.Direct {
			flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
		}
		var f *sftp.File
		err := inFolder(c, target, func() (err error) {
			f, err = c.OpenFile(first, flags)
			return err
		})
		if err != nil {
			return err
		}
		_, err = f.ReadFrom(bytes.NewReader(data))
		if _, can := c.HasExtension("fsync@openssh.com"); can && err == nil {
			err = f.Sync()
		}
		if closing := f.Close(); err == nil {
			err = closing
		}
		if o.Direct {
			return err
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = rename(c, first, target, o.Keep)
		}
		if err != nil {
			_ = c.Remove(first)
		}
		return err
	})
}

// rename gives a file its name, in place of another one unless keep.
func rename(c *sftp.Client, from, to string, keep bool) error {
	if keep {
		if err := missing(c, to); err != nil {
			return err
		}
		return c.Rename(from, to) // which does not replace
	}
	if _, can := c.HasExtension("posix-rename@openssh.com"); can {
		return c.PosixRename(from, to)
	}
	err := c.Rename(from, to)
	if err != nil && errors.Is(missing(c, to), ErrExists) {
		if err := c.Remove(to); err != nil {
			return err
		}
		return c.Rename(from, to)
	}
	return err
}

// Remove implements Store.
func (s *SFTP) Remove(ctx context.Context, name string) error {
	if err := checkFile(name); err != nil {
		return err
	}
	return s.run(ctx, func(c *sftp.Client) error {
		info, err := c.Lstat(s.at(name))
		if err == nil && info.IsDir() {
			return fmt.Errorf("%w: it is a folder", ErrName)
		}
		if err == nil {
			err = c.Remove(s.at(name))
		}
		return err
	})
}

// Move implements Store.
func (s *SFTP) Move(ctx context.Context, from, to string, keep bool) error {
	for _, name := range []string{from, to} {
		if err := checkFile(name); err != nil {
			return err
		}
	}
	return s.run(ctx, func(c *sftp.Client) error {
		if _, err := c.Lstat(s.at(from)); err != nil {
			return err
		}
		if s.at(from) == s.at(to) {
			return nil
		}
		return inFolder(c, s.at(to), func() error { return rename(c, s.at(from), s.at(to), keep) })
	})
}
