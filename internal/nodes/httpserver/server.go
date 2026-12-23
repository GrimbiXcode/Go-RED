package httpserver

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"
)

// portEnvVar sets the port of endpoints that choose no listener. "0" picks
// a free one (tests), see DefaultAddr.
const (
	portEnvVar  = "GORED_HTTP_NODE_PORT"
	defaultPort = 1880
)

const (
	// readHeaderTimeout ends connections that never finish their headers.
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	// DefaultReadTimeout is how long a client may take to send its body.
	DefaultReadTimeout = 60 * time.Second
	// unreadTimeout is how long a connection waits for a body nobody reads,
	// that of a refused request.
	unreadTimeout = 5 * time.Second
	// lingerTime keeps a port open after its last endpoint went, so that a
	// redeploy does not cut the connections of every client.
	lingerTime = 2 * time.Second
	// tlsReload is how old loaded certificates get before the next
	// connection reads them again, so a renewed one needs no redeploy.
	tlsReload = time.Minute
)

// Client certificate modes of TLS.
const (
	ClientCertsOff      = ""
	ClientCertsOptional = "optional"
	ClientCertsRequired = "required"
)

// TLS is the transport of a listener with TLS.
type TLS struct {
	// Load reads the certificate and, as RootCAs, the CA of the clients. It
	// is called again while the server runs.
	Load func() (*tls.Config, error)
	// Identity is equal for settings that load the same material; listeners
	// with the same port share it only then.
	Identity string
	// ClientCerts is one of the ClientCerts* modes.
	ClientCerts string
}

// ServerConfig is the configuration of a port that speaks protocols (ALPN),
// or anything if there are none. It reads the certificates now and again
// every minute, and follows the policy's lowest TLS version.
func (t TLS) ServerConfig(protocols ...string) (*tls.Config, error) {
	material := &tlsMaterial{settings: t, protocols: protocols}
	if _, err := material.config(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:         policy().minTLS(),
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return material.config() },
	}, nil
}

// Listener says where endpoints listen and what applies to all requests
// there. Listeners of several flows can name the same address and port:
// they share the port if their TLS settings are the same, everything else
// applies to the endpoints of each listener alone.
type Listener struct {
	Address string // empty: every address of the host
	Port    int
	TLS     *TLS // nil: plain HTTP

	BasePath string
	// AllowedOrigins are the web pages of other sites that may use the
	// endpoints ("scheme://host[:port]", or "*").
	AllowedOrigins []string
	// TrustedProxies may say in X-Forwarded-For who the client is.
	TrustedProxies []netip.Prefix
	MaxBodyBytes   int64         // 0: what the policy allows
	ReadTimeout    time.Duration // 0: DefaultReadTimeout
}

func defaultListener() (*Listener, error) {
	port := defaultPort
	if v := os.Getenv(portEnvVar); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil || port < 0 || port > 65535 {
			return nil, fmt.Errorf("%s must be a port number, got %q", portEnvVar, v)
		}
	}
	return &Listener{Port: port}, nil
}

func (l *Listener) key() string {
	host := l.Address
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.String()
		if addr.IsUnspecified() {
			host = ""
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(l.Port))
}

// server is one open port.
type server struct {
	key       string
	addr      string
	transport string // what listeners must agree on, see transportOf
	routes    routes
	http      *http.Server
	// users counts mounted endpoints, guarded by serversMu, as is linger.
	users  int
	linger *time.Timer
	// permanent is set for the default port, which stays open once used.
	permanent bool
}

var (
	serversMu   sync.Mutex
	servers     = map[string]*server{}
	defaultAddr string
)

// DefaultAddr returns the address of the default port, empty until the
// first endpoint used it.
func DefaultAddr() string {
	serversMu.Lock()
	defer serversMu.Unlock()
	return defaultAddr
}

func transportOf(l *Listener) string {
	if l.TLS == nil {
		return "plain"
	}
	return "tls/" + l.TLS.ClientCerts + "/" + l.TLS.Identity
}

// acquire returns the server of l, opening the port if needed.
func acquire(l *Listener, isDefault bool) (*server, error) {
	serversMu.Lock()
	defer serversMu.Unlock()
	key := l.key()
	s := servers[key]
	if s != nil && s.transport != transportOf(l) {
		if s.users > 0 {
			return nil, fmt.Errorf("port %d is already in use with other TLS settings", l.Port)
		}
		s.closeLocked()
		s = nil
	}
	if s == nil {
		var err error
		if s, err = open(l, key); err != nil {
			return nil, err
		}
		servers[key] = s
	}
	if s.linger != nil {
		s.linger.Stop()
		s.linger = nil
	}
	if isDefault {
		s.permanent = true
		defaultAddr = s.addr
	}
	s.users++
	return s, nil
}

func (s *server) release() {
	serversMu.Lock()
	defer serversMu.Unlock()
	s.users--
	if s.users > 0 || s.permanent {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(lingerTime, func() {
		serversMu.Lock()
		defer serversMu.Unlock()
		if s.linger == timer { // nobody came back
			s.closeLocked()
		}
	})
	s.linger = timer
}

func (s *server) closeLocked() {
	s.linger = nil
	delete(servers, s.key)
	_ = s.http.Close()
	slog.Info("http endpoints: port closed", "addr", s.addr)
}

func open(l *Listener, key string) (*server, error) {
	s := &server{key: key, transport: transportOf(l)}
	var tlsConfig *tls.Config
	if l.TLS != nil {
		var err error
		if tlsConfig, err = l.TLS.ServerConfig("http/1.1"); err != nil { // WebSocket upgrades need it
			return nil, err
		}
	}
	ln, err := net.Listen("tcp", key)
	if err != nil {
		return nil, err
	}
	s.addr = ln.Addr().String()
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
	}
	s.http = &http.Server{
		Handler:           &s.routes,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		// Failed handshakes and the like; anyone can cause them.
		ErrorLog: log.New(debugLog{}, "", 0),
	}
	go func() {
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http endpoints: port stopped", "addr", s.addr, "err", err)
		}
	}()
	slog.Info("http endpoints: port open", "addr", s.addr, "tls", l.TLS != nil)
	return s, nil
}

type debugLog struct{}

func (debugLog) Write(p []byte) (int, error) {
	slog.Debug("http endpoints", "message", string(p))
	return len(p), nil
}

// tlsMaterial keeps the loaded certificates and reads them again when they
// get old. A failed reload keeps the ones that work.
type tlsMaterial struct {
	settings  TLS
	protocols []string

	mu     sync.Mutex
	loaded *tls.Config
	at     time.Time
}

func (m *tlsMaterial) config() (*tls.Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loaded != nil && time.Since(m.at) < tlsReload {
		return m.loaded, nil
	}
	fresh, err := m.load()
	if err != nil {
		if m.loaded == nil {
			return nil, err
		}
		slog.Warn("certificates of a port could not be read again, the old ones stay in use", "err", err)
		fresh = m.loaded
	}
	m.loaded, m.at = fresh, time.Now()
	return m.loaded, nil
}

func (m *tlsMaterial) load() (*tls.Config, error) {
	from, err := m.settings.Load()
	if err != nil {
		return nil, err
	}
	if len(from.Certificates) == 0 {
		return nil, errors.New("TLS needs a certificate and its private key")
	}
	cfg := &tls.Config{
		Certificates: from.Certificates,
		MinVersion:   policy().minTLS(),
		NextProtos:   m.protocols,
	}
	if m.settings.ClientCerts == ClientCertsOff {
		return cfg, nil
	}
	if from.RootCAs == nil {
		return nil, errors.New("client certificates need a CA certificate to check them with")
	}
	cfg.ClientCAs = from.RootCAs
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	if m.settings.ClientCerts == ClientCertsOptional {
		cfg.ClientAuth = tls.VerifyClientCertIfGiven
	}
	// A resumed session would skip the check against the current CA.
	cfg.SessionTicketsDisabled = true
	return cfg, nil
}
