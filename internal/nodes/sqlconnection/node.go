// Package sqlconnection provides the "sql-connection" config node: a
// PostgreSQL, MySQL, MariaDB or SQL Server database. "sql query" and "sql
// insert" use it. The connections are made when they are needed and shared by
// all nodes that name the config node.
package sqlconnection

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
)

const (
	appName = "go-red"
	// connectWait is how long a server may take to accept a connection.
	connectWait = 10 * time.Second
	// A connection that is not used is closed after idleTime, and none is
	// kept longer than lifetime, so that a changed address is noticed.
	idleTime = 5 * time.Minute
	lifetime = 30 * time.Minute
)

var ports = map[sqldb.Dialect]int{sqldb.Postgres: 5432, sqldb.MySQL: 3306, sqldb.SQLServer: 1433}

// Node holds the configuration and the connections.
type Node struct {
	kind                 sqldb.Dialect
	host                 string
	port                 int
	database, user, pass string
	tls                  string
	most                 int
	db                   *sql.DB
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.kind = sqldb.Dialect(c.String("kind", string(sqldb.Postgres)))
	n.host, n.port = strings.TrimSpace(c.String("host", "")), c.Int("port", 0)
	n.database, n.user, n.pass = strings.TrimSpace(c.String("database", "")), c.String("user", ""), c.String("password", "")
	n.tls, n.most = c.String("tls", ""), c.Int("connections", 5)
	if n.port == 0 {
		n.port = ports[n.kind]
	}
	switch {
	case ports[n.kind] == 0:
		return fmt.Errorf("sql-connection: unknown database %q", n.kind)
	case n.host == "":
		return fmt.Errorf("sql-connection: a host is required")
	case strings.ContainsAny(n.host, `/\`):
		return fmt.Errorf("sql-connection: the host must be a name or an address; name the port of an instance")
	case n.port < 1 || n.port > 65535:
		return fmt.Errorf("sql-connection: port %d is not valid", n.port)
	case n.database == "":
		return fmt.Errorf("sql-connection: a database is required")
	case n.most < 1:
		return fmt.Errorf("sql-connection: at least one connection is needed")
	}
	return nil
}

// Open implements registry.Opener. It does not connect yet; the first
// statement does.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	connector, err := n.connector(rt)
	if err != nil {
		return fmt.Errorf("sql-connection: %w", err)
	}
	n.db = sql.OpenDB(connector)
	n.db.SetMaxOpenConns(n.most)
	n.db.SetMaxIdleConns(n.most)
	n.db.SetConnMaxIdleTime(idleTime)
	n.db.SetConnMaxLifetime(lifetime)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.db == nil {
		return nil
	}
	return n.db.Close()
}

// Target is the host:port of the database.
func (n *Node) Target() string { return base.Address(n.host, n.port) }

// Dialect implements sqldb.Database.
func (n *Node) Dialect() sqldb.Dialect { return n.kind }

// Conn implements sqldb.Database.
func (n *Node) Conn(ctx context.Context, _ string) (*sql.Conn, error) {
	if n.db == nil {
		return nil, errors.New("the database could not be set up")
	}
	return n.db.Conn(ctx)
}

// encryption returns the TLS configuration for one connection, nil for none.
func (n *Node) encryption(rt *registry.NodeRuntime) (*tls.Config, error) {
	if n.tls == "" {
		return nil, nil
	}
	config, err := tlsconfig.Load(rt, n.tls)
	if err == nil && config.ServerName == "" {
		config.ServerName = n.host
	}
	return config, err
}

// dial connects to the database, whatever address the driver found: the
// server's rules may be about its name.
func (n *Node) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return hostguard.Dial(ctx, net.Dialer{Timeout: connectWait}, "tcp", n.Target())
}

func (n *Node) connector(rt *registry.NodeRuntime) (driver.Connector, error) {
	switch n.kind {
	case sqldb.MySQL:
		return n.mysql(rt)
	case sqldb.SQLServer:
		return n.sqlServer(rt)
	}
	return n.postgres(rt)
}

func (n *Node) postgres(rt *registry.NodeRuntime) (driver.Connector, error) {
	// The driver looks into the variables and files of the server's user;
	// everything they can set is replaced.
	config, err := pgx.ParseConfig("sslmode=disable")
	if err != nil {
		return nil, err
	}
	config.Host, config.Port, config.Database, config.User, config.Password = n.host, uint16(n.port), n.database, n.user, n.pass
	config.Fallbacks, config.ValidateConnect, config.AfterConnect = nil, nil, nil
	config.RuntimeParams = map[string]string{"application_name": appName, "timezone": "UTC"}
	config.ConnectTimeout = connectWait
	config.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	config.DialFunc = n.dial
	return stdlib.GetConnector(*config, stdlib.OptionBeforeConnect(func(_ context.Context, c *pgx.ConnConfig) error {
		var err error
		c.TLSConfig, err = n.encryption(rt)
		return err
	})), nil
}

func (n *Node) mysql(rt *registry.NodeRuntime) (driver.Connector, error) {
	config := mysql.NewConfig()
	config.Net, config.Addr, config.DBName, config.User, config.Passwd = "tcp", n.Target(), n.database, n.user, n.pass
	config.ParseTime, config.Loc, config.Params = true, time.UTC, map[string]string{"time_zone": "'+00:00'"}
	config.ClientFoundRows = true // as other databases count: rows found, not only rows with new values
	config.Timeout, config.DialFunc, config.Logger = connectWait, n.dial, quiet{}
	err := config.Apply(mysql.BeforeConnect(func(_ context.Context, c *mysql.Config) error {
		var err error
		c.TLS, err = n.encryption(rt)
		return err
	}))
	if err != nil {
		return nil, err
	}
	return mysql.NewConnector(config)
}

// quiet drops the driver's log lines; what matters is in the errors.
type quiet struct{}

func (quiet) Print(...any) {}

func (n *Node) sqlServer(rt *registry.NodeRuntime) (driver.Connector, error) {
	// Without a TLS configuration only the login is encrypted, with
	// whatever certificate the server has.
	query := url.Values{"database": {n.database}, "app name": {appName}, "encrypt": {"false"}, "TrustServerCertificate": {"true"}, "dial timeout": {"10"}, "protocol": {"tcp"}}
	address := url.URL{Scheme: "sqlserver", Host: n.Target(), RawQuery: query.Encode()}
	config, err := msdsn.Parse(address.String())
	if err != nil {
		return nil, err
	}
	config.User, config.Password = n.user, n.pass
	return &sqlServer{n: n, rt: rt, config: config}, nil
}

// sqlServer makes a connector for every connection, so that renewed
// certificates are used.
type sqlServer struct {
	n      *Node
	rt     *registry.NodeRuntime
	config msdsn.Config
}

// Driver implements driver.Connector.
func (s *sqlServer) Driver() driver.Driver { return &mssql.Driver{} }

// Connect implements driver.Connector.
func (s *sqlServer) Connect(ctx context.Context) (driver.Conn, error) {
	config := s.config
	secure, err := s.n.encryption(s.rt)
	if err != nil {
		return nil, err
	}
	if secure != nil {
		config.Encryption, config.TLSConfig, config.TrustServerCertificate = msdsn.EncryptionRequired, secure, false
	} else if config.TLSConfig != nil {
		config.TLSConfig = config.TLSConfig.Clone()
	}
	connector := mssql.NewConnectorConfig(config)
	connector.Dialer = byName{s.n.host}
	return connector.Connect(ctx)
}

// byName is an mssql.HostDialer: it gets names, not looked up addresses. A
// server may send the driver to another address, which has to be released too.
type byName struct{ host string }

func (d byName) HostName() string { return d.host }

func (d byName) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return hostguard.Dial(ctx, net.Dialer{Timeout: connectWait}, network, address)
}
